package interactor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
)

type OpenIDConfiguration struct {
	UserinfoEndpoint string `json:"userinfo_endpoint"`
}

type UserInfo struct {
	Sub      string `json:"sub"`
	Name     string `json:"name"`
	Nickname string `json:"nickname"`
	Email    string `json:"email"`
	Error    string `json:"error"`
}

var oidcHTTPClient = &http.Client{Timeout: 10 * time.Second}

func (i *User) Signup(ctx context.Context, param interfaces.SignupParam) (*user.User, error) {
	if err := i.verifySignupSecret(param.Secret); err != nil {
		return nil, err
	}
	plan, err := i.policy.planSignup(ctx, param.Policies)
	if err != nil {
		return nil, err
	}

	u, err := Run1(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) (*user.User, error) {
		applog.Debug(ctx, "[Signup] Inside transaction")
		// Check for duplicate email
		eu, err := i.repos.User.FindByEmail(ctx, param.Email)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			applog.Error(ctx, "[Signup] Error finding user by email", applog.Err(err))
			return nil, err
		}
		if eu != nil {
			applog.Warn(ctx, "[Signup] User already exists with email")
			return nil, interfaces.ErrUserAlreadyExists
		}
		if err := i.ensureUserIDFree(ctx, param.UserID); err != nil {
			return nil, err
		}
		if err := i.ensureWorkspaceIDFree(ctx, param.WorkspaceID); err != nil {
			return nil, err
		}

		u, ws, err := workspace.Init(workspace.InitParams{
			Email:       param.Email,
			Name:        param.Name,
			Password:    lo.ToPtr(param.Password),
			Lang:        param.Lang,
			Theme:       param.Theme,
			UserID:      param.UserID,
			WorkspaceID: param.WorkspaceID,
		})
		if err != nil {
			return nil, err
		}

		vr := user.NewVerification()
		u.SetVerification(vr)

		// Find or create required roles (auto-create when MockAuth is enabled)
		roleSelf, err := i.findOrCreateRole(ctx, interfaces.RoleSelf, param.MockAuth)
		if err != nil {
			return nil, err
		}

		roleOwner, err := i.findOrCreateRole(ctx, role.RoleOwner.String(), param.MockAuth)
		if err != nil {
			return nil, err
		}

		if err = i.repos.User.Create(ctx, u); err != nil {
			if errors.Is(err, user.ErrDuplicatedUser) {
				return nil, interfaces.ErrUserAlreadyExists
			}
			return nil, err
		}
		if err = i.repos.Workspace.Save(ctx, ws); err != nil {
			if errors.Is(err, user.ErrDuplicatedUser) {
				return nil, interfaces.ErrUserAliasAlreadyExists
			}
			if errors.Is(err, workspace.ErrDuplicateWorkspaceAlias) {
				return nil, interfaces.ErrWorkspaceAliasAlreadyExists
			}
			return nil, err
		}

		wsRole := permittable.NewWorkspaceRole(ws.ID(), roleOwner.ID())
		perm := permittable.New().NewID().RoleIDs([]id.RoleID{roleSelf.ID()}).UserID(u.ID()).WorkspaceRoles([]permittable.WorkspaceRole{wsRole}).MustBuild()
		if err = i.repos.Permittable.Save(ctx, lo.FromPtr(perm)); err != nil {
			return nil, err
		}

		if !param.MockAuth {
			if err = i.sendVerificationMail(ctx, u, vr); err != nil {
				return nil, err
			}
		}

		return u, nil
	})
	if err != nil {
		return nil, err
	}
	i.policy.tryAcceptAtSignup(ctx, u.ID(), plan, param.Client)
	return u, nil
}

func (i *User) SignupOIDC(ctx context.Context, param interfaces.SignupOIDCParam) (*user.User, error) {
	if err := i.verifySignupSecret(param.Secret); err != nil {
		return nil, err
	}
	plan, err := i.policy.planSignup(ctx, param.Policies)
	if err != nil {
		return nil, err
	}

	sub := param.Sub
	name := param.Name
	email := param.Email
	fromIssuer := false
	if sub == "" || email == "" {
		ui, err := i.getUserInfoFromISS(ctx, param.Issuer, param.AccessToken)
		if err != nil {
			return nil, err
		}
		sub = ui.Sub
		email = ui.Email
		fromIssuer = true
	}

	u, err := Run1(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) (*user.User, error) {
		eu, err := i.repos.User.FindByEmail(ctx, email)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return nil, err
		}
		if eu != nil {
			return nil, user.ErrDuplicatedUser
		}

		eu, err = i.repos.User.FindBySub(ctx, sub)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return nil, err
		}
		if eu != nil {
			return nil, user.ErrDuplicatedUser
		}
		if err := i.ensureUserIDFree(ctx, param.User.UserID); err != nil {
			return nil, err
		}
		if err := i.ensureWorkspaceIDFree(ctx, param.User.WorkspaceID); err != nil {
			return nil, err
		}

		// Initialize user and ws
		u, ws, err := workspace.Init(workspace.InitParams{
			Email:       email,
			Name:        name,
			Sub:         user.AuthFrom(sub).Ref(),
			Lang:        param.User.Lang,
			Theme:       param.User.Theme,
			UserID:      param.User.UserID,
			WorkspaceID: param.User.WorkspaceID,
		})
		if err != nil {
			return nil, err
		}

		// Roles must already exist: unlike Signup, this path has no MockAuth to create them.
		roleSelf, err := i.repos.Role.FindByName(ctx, interfaces.RoleSelf)
		if err != nil {
			return nil, err
		}

		roleOwner, err := i.repos.Role.FindByName(ctx, role.RoleOwner.String())
		if err != nil {
			return nil, err
		}

		if err = i.repos.User.Create(ctx, u); err != nil {
			return nil, err
		}

		if err = i.repos.Workspace.Save(ctx, ws); err != nil {
			return nil, err
		}

		wsRole := permittable.NewWorkspaceRole(ws.ID(), roleOwner.ID())
		perm := permittable.New().NewID().RoleIDs([]id.RoleID{roleSelf.ID()}).UserID(u.ID()).WorkspaceRoles([]permittable.WorkspaceRole{wsRole}).MustBuild()
		if err = i.repos.Permittable.Save(ctx, lo.FromPtr(perm)); err != nil {
			return nil, err
		}

		return u, nil
	})
	if err != nil {
		return nil, err
	}
	if fromIssuer {
		i.policy.tryAcceptAtSignup(ctx, u.ID(), plan, param.Client)
	}
	return u, nil
}

func (i *User) SyncSSOUser(ctx context.Context, param interfaces.SyncSSOUserParam) (*user.User, error) {
	u, err := Run1(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) (*user.User, error) {
		eu, err := i.repos.User.FindBySub(ctx, param.Sub)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return nil, err
		}
		if eu != nil {
			return eu, nil
		}

		eu, err = i.repos.User.FindByEmail(ctx, param.Email)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return nil, err
		}
		if eu != nil {
			return nil, interfaces.ErrUserAlreadyExists
		}

		if err := i.ensureWorkspaceIDFree(ctx, param.WorkspaceID); err != nil {
			return nil, err
		}

		u, ws, err := workspace.Init(workspace.InitParams{
			Email:       param.Email,
			Lang:        param.Lang,
			Name:        param.Name,
			Sub:         user.AuthFrom(param.Sub).Ref(),
			Theme:       param.Theme,
			UserID:      param.UserID,
			WorkspaceID: param.WorkspaceID,
		})
		if err != nil {
			return nil, err
		}

		roleSelf, err := i.repos.Role.FindByName(ctx, interfaces.RoleSelf)
		if err != nil {
			return nil, err
		}

		roleOwner, err := i.repos.Role.FindByName(ctx, role.RoleOwner.String())
		if err != nil {
			return nil, err
		}

		if err = i.repos.User.Create(ctx, u); err != nil {
			if errors.Is(err, user.ErrDuplicatedUser) {
				return nil, interfaces.ErrUserAlreadyExists
			}
			return nil, err
		}
		if err = i.repos.Workspace.Save(ctx, ws); err != nil {
			if errors.Is(err, workspace.ErrDuplicateWorkspaceAlias) {
				return nil, interfaces.ErrWorkspaceAliasAlreadyExists
			}
			return nil, err
		}

		wsRole := permittable.NewWorkspaceRole(ws.ID(), roleOwner.ID())
		perm := permittable.New().NewID().RoleIDs([]id.RoleID{roleSelf.ID()}).UserID(u.ID()).WorkspaceRoles([]permittable.WorkspaceRole{wsRole}).MustBuild()
		if err = i.repos.Permittable.Save(ctx, lo.FromPtr(perm)); err != nil {
			return nil, err
		}

		return u, nil
	})
	if err != nil {
		return nil, err
	}

	authenticator := i.gateways.AuthenticatorFor(string(gateway.ProviderAuth0))
	if authenticator == nil {
		return u, nil
	}

	// Already verified locally — nothing left to do.
	if u.Verification() != nil && u.Verification().IsVerified() {
		return u, nil
	}

	// Always check Auth0's current state: the user may have clicked the link
	// since our last sync, and we need to pick that up even within the 24-h window.
	authUser, err := authenticator.GetUser(ctx, param.Sub)
	if err != nil {
		applog.Warn(ctx, "SyncSSOUser: could not fetch Auth0 user, skipping verification email", applog.Err(err))
		return u, nil
	}

	if authUser.EmailVerified {
		if !sameEmail(authUser.Email, u.Email()) {
			applog.Warn(ctx, "SyncSSOUser: the verified Auth0 email is not the account email", applog.UserID(u.ID()))
			return u, nil
		}
		saved, err := i.saveVerification(ctx, u, func(u *user.User) {
			if u.Verification() == nil {
				u.SetVerification(user.NewVerification())
			}
			u.Verification().SetVerified(true)
		})
		if err != nil {
			applog.Warn(ctx, "SyncSSOUser: failed to persist verified state", applog.Err(err))
			return u, nil
		}
		return saved, nil
	}

	// Auth0 still reports unverified. Only resend if no recent send is recorded
	// or the previous 24-h window has expired — to avoid spamming the user and
	// exhausting Auth0 Management API rate-limits on every login.
	if u.Verification() != nil && !u.Verification().IsExpired() {
		return u, nil
	}

	if err = authenticator.ResendVerificationEmail(ctx, gateway.VerificationTarget{Lang: u.Metadata().Lang(), Sub: param.Sub, UserID: u.ID()}); err != nil {
		applog.Warn(ctx, "SyncSSOUser: verification email failed, will retry on next login", applog.Err(err))
		return u, nil
	}

	// Stamp a fresh 24-h window so we don't resend on every subsequent login
	// while the user still hasn't clicked the verification link.
	saved, err := i.saveVerification(ctx, u, func(u *user.User) { u.SetVerification(user.NewVerification()) })
	if err != nil {
		applog.Warn(ctx, "SyncSSOUser: failed to save verification send state", applog.Err(err))
		return u, nil
	}
	return saved, nil
}

// saveVerification applies set to the stored user, unless that user was verified
// or got another email after u was read.
func (i *User) saveVerification(ctx context.Context, u *user.User, set func(*user.User)) (*user.User, error) {
	return Run1(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) (*user.User, error) {
		current, _, err := i.lockUser(ctx, u.ID())
		if err != nil {
			return nil, err
		}
		if current.Verification().IsVerified() || current.Email() != u.Email() {
			return current, nil
		}
		set(current)
		return current, i.repos.User.Save(ctx, current)
	})
}

// sameEmail ignores the case of A-Z only, because Unicode folding also treats
// letters of different mailboxes as equal.
func sameEmail(a, b string) bool {
	return a != "" && lowerASCII(a) == lowerASCII(b)
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

func (i *User) FindOrCreate(ctx context.Context, param interfaces.UserFindOrCreateParam) (u *user.User, err error) {
	return Run1(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) (*user.User, error) {
		if param.Sub == "" {
			return nil, rerror.ErrNotFound
		}

		// Check if user already exists
		existedUser, err := i.repos.User.FindBySub(ctx, param.Sub)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return nil, err
		} else if existedUser != nil {
			return existedUser, nil
		}

		ui, err := i.getUserInfoFromISS(ctx, param.ISS, param.Token)
		if err != nil {
			return nil, err
		}

		u, workspace, err := workspace.Init(workspace.InitParams{
			Email: ui.Email,
			Name:  ui.Name,
			Sub:   user.AuthFrom(param.Sub).Ref(),
		})
		if err != nil {
			return nil, err
		}

		u2, err := i.repos.User.FindBySubOrCreate(ctx, u, param.Sub)
		if err != nil {
			return nil, err
		}

		if err := i.repos.Workspace.Save(ctx, workspace); err != nil {
			return nil, err
		}

		return u2, nil
	})
}

func (i *User) sendVerificationMail(ctx context.Context, u *user.User, vr *user.Verification) error {
	msg, err := i.gateways.MailRenderer.Render(u.Metadata().Lang(), mail.VerificationData{
		UserName:  u.Email(),
		ActionURL: i.authSrvUIDomain + "/?user-verification-token=" + vr.Code(),
	})
	if err != nil {
		return err
	}
	return i.gateways.Mail.Send(ctx, mail.Envelope{
		Message: msg,
		To:      mail.ToUser(u.ID(), u.Email(), u.Name()),
	})
}

func (i *User) getUserInfoFromISS(ctx context.Context, iss, accessToken string) (UserInfo, error) {
	if accessToken == "" {
		return UserInfo{}, rerror.NewE(i18n.T("invalid access token"))
	}
	if iss == "" {
		return UserInfo{}, rerror.NewE(i18n.T("invalid issuer"))
	}

	if len(i.allowedISS) > 0 {
		allowed := false
		for _, a := range i.allowedISS {
			if a == iss {
				allowed = true
				break
			}
		}
		if !allowed {
			return UserInfo{}, rerror.NewE(i18n.T("invalid issuer"))
		}
	}

	var u string
	c, err := getOpenIDConfiguration(ctx, iss)
	if err != nil {
		u2 := issToURL(iss, "/userinfo")
		if u2 == nil {
			return UserInfo{}, rerror.NewE(i18n.T("invalid iss"))
		}
		u = u2.String()
	} else {
		u = c.UserinfoEndpoint
	}
	return getUserInfo(ctx, u, accessToken)
}

func getOpenIDConfiguration(ctx context.Context, iss string) (c OpenIDConfiguration, err error) {
	WKUrl := issToURL(iss, "/.well-known/openid-configuration")
	if WKUrl == nil {
		err = rerror.NewE(i18n.T("invalid iss"))
		return
	}

	if ctx == nil {
		ctx = context.Background()
	}

	req, err2 := http.NewRequestWithContext(ctx, http.MethodGet, WKUrl.String(), nil)
	if err2 != nil {
		err = err2
		return
	}

	res, err2 := oidcHTTPClient.Do(req)
	if err2 != nil {
		err = err2
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}()

	if res.StatusCode != http.StatusOK {
		err = rerror.NewE(i18n.T("could not get user info"))
		return
	}

	if err2 := json.NewDecoder(res.Body).Decode(&c); err2 != nil {
		err = fmt.Errorf("could not get user info: %w", err2)
		return
	}

	return
}

// userInfoRequestError is a userinfo request that failed. Its text
// leaves out cause's, which quotes the URL, and after a redirect the issuer
// chooses that URL.
type userInfoRequestError struct{ cause error }

func (e *userInfoRequestError) Error() string { return "could not get user info: request failed" }

func (e *userInfoRequestError) Unwrap() error { return e.cause }

func getUserInfo(ctx context.Context, url, accessToken string) (ui UserInfo, err error) {
	if ctx == nil {
		ctx = context.Background()
	}

	req, err2 := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err2 != nil {
		err = &userInfoRequestError{cause: err2}
		return
	}

	req.Header.Set("Authorization", "Bearer "+accessToken)
	res, err2 := oidcHTTPClient.Do(req)
	if err2 != nil {
		err = &userInfoRequestError{cause: err2}
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
	}()

	if res.StatusCode != http.StatusOK {
		err = rerror.NewE(i18n.T("could not get user info"))
		return
	}

	if err2 := json.NewDecoder(res.Body).Decode(&ui); err2 != nil {
		err = fmt.Errorf("could not get user info: %w", err2)
		return
	}

	if ui.Error != "" {
		err = fmt.Errorf("could not get user info: issuer returned an error")
		return
	}
	if ui.Sub == "" {
		err = fmt.Errorf("could not get user info: invalid response")
		return
	}
	if ui.Email == "" {
		err = fmt.Errorf("could not get user info: email scope missing")
		return
	}

	return
}

func issToURL(iss, p string) *url.URL {
	if iss == "" {
		return nil
	}

	if !strings.HasPrefix(iss, "https://") && !strings.HasPrefix(iss, "http://") {
		iss = "https://" + iss
	}

	u, err := url.Parse(iss)
	if err == nil {
		u.Path = path.Join(u.Path, p)
		if u.Path == "/" {
			u.Path = ""
		}
		return u
	}

	return nil
}

func (i *User) ensureUserIDFree(ctx context.Context, uid *user.ID) error {
	if uid == nil {
		return nil
	}
	_, err := i.repos.User.FindByID(ctx, *uid)
	if errors.Is(err, rerror.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return interfaces.ErrUserAlreadyExists
}

func (i *User) ensureWorkspaceIDFree(ctx context.Context, wid *workspace.ID) error {
	if wid == nil {
		return nil
	}
	_, err := i.repos.Workspace.FindByID(ctx, *wid)
	if errors.Is(err, rerror.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return interfaces.ErrWorkspaceAlreadyExists
}

func (i *User) verifySignupSecret(secret *string) error {
	if i.signupSecret != "" && (secret == nil || *secret != i.signupSecret) {
		return interfaces.ErrSignupInvalidSecret
	}
	return nil
}

// findOrCreateRole finds a role by name, or creates it if not found and mockAuth is enabled
func (i *User) findOrCreateRole(ctx context.Context, roleName string, mockAuth bool) (*role.Role, error) {
	r, err := i.repos.Role.FindByName(ctx, roleName)
	if err == nil {
		return r, nil
	}

	// If role not found and mockAuth is enabled, create it
	if errors.Is(err, rerror.ErrNotFound) && mockAuth {
		applog.Info(ctx, "[MockAuth] Auto-creating role", applog.Role(roleName))
		newRole := role.New().NewID().Name(roleName).MustBuild()
		if err := i.repos.Role.Save(ctx, *newRole); err != nil {
			return nil, fmt.Errorf("failed to auto-create role %s: %w", roleName, err)
		}
		return newRole, nil
	}

	return nil, err
}

func (i *User) CreateVerification(ctx context.Context, email string) error {
	defer i.holdAnonMailResponse(ctx, time.Now(), mail.KindVerificationResend)
	var idpAuth gateway.Authenticator
	var target gateway.VerificationTarget
	var found *user.ID

	if err := i.runAnonMailTx(ctx, func(ctx context.Context) error {
		u, err := i.repos.User.FindByEmail(ctx, email)
		if errors.Is(err, rerror.ErrNotFound) {
			applog.Info(ctx, "verification for unknown email")
			return nil
		}
		if err != nil {
			return err
		}
		found = u.ID().Ref()

		address := u.Email()
		u, _, err = i.lockUser(ctx, *found)
		if err != nil {
			return err
		}
		if u.Email() != address {
			return nil
		}

		if u.Verification().IsVerified() {
			applog.Warn(ctx, "user is already verified")
			return nil
		}

		if !u.Verification().IsExpired() {
			applog.Warn(ctx, "user verification is not expired")
			return nil
		}

		vr := user.NewVerification()
		u.SetVerification(vr)

		if err = i.repos.User.Save(ctx, u); err != nil {
			return err
		}

		for _, a := range u.Auths() {
			auth := i.gateways.AuthenticatorFor(a.Provider)
			if auth == nil {
				continue
			}
			idpAuth = auth
			target = gateway.VerificationTarget{Lang: u.Metadata().Lang(), Sub: a.Sub, UserID: u.ID()}
			break
		}

		return nil
	}); err != nil {
		if found == nil && errors.Is(err, errAnonMailTxLimit) {
			applog.Error(ctx, "verification stopped at the time limit", applog.MailKind(mail.KindVerificationResend))
			return nil
		}
		if found == nil {
			return err
		}
		applog.Error(ctx, "verification not created", applog.UserID(*found), applog.MailKind(mail.KindVerificationResend))
		return nil
	}

	if idpAuth != nil {
		if err := idpAuth.ResendVerificationEmail(ctx, target); err != nil {
			applog.Error(ctx, "verification resend failed", applog.UserID(target.UserID), applog.MailKind(mail.KindVerificationResend))
		}
	}

	return nil
}
