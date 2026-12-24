package conformance

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interactor"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	saveEmail    = "save@example.com"
	savePassword = "Passw0rd-new"
	saveSub      = "auth0|save"
)

type saveIdP struct {
	gateway.Authenticator
	verified bool
	resent   int
}

func (f *saveIdP) GetUser(context.Context, string) (gateway.AuthenticatorUser, error) {
	return gateway.AuthenticatorUser{Email: saveEmail, EmailVerified: f.verified}, nil
}

func (f *saveIdP) ResendVerificationEmail(context.Context, gateway.VerificationTarget) error {
	f.resent++
	return nil
}

func (f *saveIdP) UpdateUser(context.Context, gateway.AuthenticatorUpdateUserParam) (gateway.AuthenticatorUser, error) {
	return gateway.AuthenticatorUser{}, nil
}

// afterFirstRead runs f once, after the first read of a single user.
type afterFirstRead struct {
	user.Repo
	f    func()
	once sync.Once
}

func (r *afterFirstRead) then(u *user.User, err error) (*user.User, error) {
	r.once.Do(r.f)
	return u, err
}

func (r *afterFirstRead) FindByEmail(ctx context.Context, email string) (*user.User, error) {
	return r.then(r.Repo.FindByEmail(ctx, email))
}

func (r *afterFirstRead) FindByID(ctx context.Context, uid user.ID) (*user.User, error) {
	return r.then(r.Repo.FindByID(ctx, uid))
}

func (r *afterFirstRead) FindByPasswordResetRequest(ctx context.Context, token string) (*user.User, error) {
	return r.then(r.Repo.FindByPasswordResetRequest(ctx, token))
}

func (r *afterFirstRead) FindBySub(ctx context.Context, sub string) (*user.User, error) {
	return r.then(r.Repo.FindBySub(ctx, sub))
}

func (r *afterFirstRead) FindByVerification(ctx context.Context, code string) (*user.User, error) {
	return r.then(r.Repo.FindByVerification(ctx, code))
}

type saveEnv struct {
	c    *repo.Container
	idp  *saveIdP
	mail *mailprovider.Mock
	op   *workspace.Operator
	uc   *interactor.User
	uid  id.UserID
	wid  id.WorkspaceID
}

func newSaveEnv(t *testing.T, c *repo.Container, codeExpires time.Duration) *saveEnv {
	t.Helper()
	ctx := context.Background()
	user.DefaultPasswordEncoder = &user.NoopPasswordEncoder{}
	e := &saveEnv{idp: &saveIdP{}, mail: &mailprovider.Mock{}, uid: id.NewUserID(), wid: id.NewWorkspaceID()}
	e.op = &workspace.Operator{User: &e.uid}
	require.NoError(t, c.User.Save(ctx, user.New().ID(e.uid).Name("alice").Alias("alice").Email(saveEmail).Workspace(e.wid).
		Auths([]user.Auth{user.AuthFrom(saveSub), user.AuthFrom("google-oauth2|save"), user.NewReearthAuth(e.uid.String())}).
		PasswordPlainText("Passw0rd-old").PasswordReset(user.PasswordResetFrom("reset-token", time.Now())).
		Verification(user.VerificationFrom("signup-code", time.Now().Add(codeExpires), false)).MustBuild()))
	require.NoError(t, c.Workspace.Save(ctx, workspace.New().ID(e.wid).Name("alice").Alias("alice").Personal(true).
		Members(map[id.UserID]workspace.Member{e.uid: {Role: role.RoleOwner, InvitedBy: e.uid}}).MustBuild()))
	maintainer, err := c.Role.FindByName(ctx, role.RoleMaintainer.String())
	if errors.Is(err, rerror.ErrNotFound) {
		maintainer = role.New().NewID().Name(role.RoleMaintainer.String()).MustBuild()
		err = c.Role.Save(ctx, *maintainer)
	}
	require.NoError(t, err)
	require.NoError(t, c.Permittable.Save(ctx, *permittable.New().NewID().UserID(e.uid).RoleIDs(id.RoleIDList{maintainer.ID()}).MustBuild()))
	e.use(c)
	return e
}

func (e *saveEnv) use(c *repo.Container) {
	e.c = c
	e.uc = interactor.NewUser(c, &gateway.Container{
		Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: e.idp},
		Mail:           e.mail,
		MailRenderer:   mail.MustNewRenderer(mail.DefaultSettings()),
	}, nil, "", "").(*interactor.User)
}

func (e *saveEnv) edit(ctx context.Context, c *repo.Container, f func(*user.User)) error {
	u, err := c.User.FindByID(ctx, e.uid)
	if err != nil {
		return err
	}
	u = u.Clone()
	f(u)
	return c.User.Save(ctx, u)
}

func (e *saveEnv) sync(verified bool) error {
	e.idp.verified = verified
	_, err := e.uc.SyncSSOUser(context.Background(), interfaces.SyncSSOUserParam{Email: saveEmail, Name: "alice", Sub: saveSub})
	return err
}

type saveCase struct {
	name    string
	expired bool
	call    func(*saveEnv) error
	saved   func(*user.User) bool
}

func saveCases() []saveCase {
	ctx := context.Background()
	return []saveCase{
		{name: "CreateVerification", expired: true, call: func(e *saveEnv) error {
			return e.uc.CreateVerification(ctx, saveEmail)
		}, saved: func(u *user.User) bool { return u.Verification().Code() != "signup-code" }},
		{name: "Deactivate", call: func(e *saveEnv) error {
			_, err := e.uc.Deactivate(ctx, e.uid, e.op)
			return err
		}, saved: func(u *user.User) bool { return u.DeletedAt() != nil }},
		{name: "Logout", call: func(e *saveEnv) error {
			_, err := e.uc.Logout(ctx, e.op)
			return err
		}, saved: func(u *user.User) bool { return !u.LatestLogoutAt().IsZero() }},
		{name: "PasswordReset", call: func(e *saveEnv) error {
			return e.uc.PasswordReset(ctx, savePassword, "reset-token")
		}, saved: func(u *user.User) bool { return u.PasswordReset() == nil }},
		{name: "RemoveMyAuth", call: func(e *saveEnv) error {
			_, err := e.uc.RemoveMyAuth(ctx, "google-oauth2", e.op)
			return err
		}, saved: func(u *user.User) bool { return !u.HasAuthProvider("google-oauth2") }},
		{name: "Restore", call: func(e *saveEnv) error {
			_, err := e.uc.Restore(ctx, e.uid, e.op)
			return err
		}, saved: func(u *user.User) bool { return u.DeletedAt() == nil }},
		{name: "StartPasswordReset", call: func(e *saveEnv) error {
			return e.uc.StartPasswordReset(ctx, saveEmail)
		}, saved: func(u *user.User) bool { return u.PasswordReset().Token != "reset-token" }},
		{name: "SyncSSOUser_Resend", expired: true, call: func(e *saveEnv) error { return e.sync(false) },
			saved: func(u *user.User) bool { return u.Verification().Code() != "signup-code" }},
		{name: "SyncSSOUser_Verified", call: func(e *saveEnv) error { return e.sync(true) },
			saved: func(u *user.User) bool { return u.Verification().IsVerified() }},
		{name: "UpdateMe", call: func(e *saveEnv) error {
			_, err := e.uc.UpdateMe(ctx, interfaces.UpdateMeParam{Name: lo.ToPtr("alicia")}, e.op)
			return err
		}, saved: func(u *user.User) bool { return u.Name() == "alicia" }},
		{name: "UpdateUserBySub", call: func(e *saveEnv) error {
			return e.uc.UpdateUserBySub(ctx, saveSub, lo.ToPtr("alicia"), e.op)
		}, saved: func(u *user.User) bool { return u.Name() == "alicia" }},
		{name: "VerifyUser", call: func(e *saveEnv) error {
			_, err := e.uc.VerifyUser(ctx, "signup-code")
			return err
		}, saved: func(u *user.User) bool { return u.Verification().IsVerified() }},
	}
}

// saveRaces lets another request change the user while call runs. Each race
// returns call's error after both have finished.
func saveRaces(caps Caps) map[string]func(t *testing.T, e *saveEnv, change func(context.Context, *repo.Container) error, call func(*saveEnv) error) error {
	ctx := context.Background()
	races := map[string]func(*testing.T, *saveEnv, func(context.Context, *repo.Container) error, func(*saveEnv) error) error{
		"ChangedAfterTheFirstRead": func(t *testing.T, e *saveEnv, change func(context.Context, *repo.Container) error, call func(*saveEnv) error) error {
			plain, hooked := e.c, *e.c
			hooked.User = &afterFirstRead{Repo: plain.User, f: func() { require.NoError(t, change(ctx, plain)) }}
			e.use(&hooked)
			defer e.use(plain)
			return call(e)
		},
	}
	if caps.RealTransactions {
		races["ChangeNotCommittedYet"] = func(t *testing.T, e *saveEnv, change func(context.Context, *repo.Container) error, call func(*saveEnv) error) error {
			res := make(chan error, 1)
			require.NoError(t, usecasex.DoTransaction(ctx, e.c.Transaction, 0, func(ctx context.Context) error {
				if _, err := e.c.Workspace.FindByIDForUpdate(ctx, e.wid); err != nil {
					return err
				}
				if err := change(ctx, e.c); err != nil {
					return err
				}
				go func() { res <- call(e) }()
				time.Sleep(200 * time.Millisecond)
				return nil
			}))
			return <-res
		}
	}
	return races
}

func runUserSave(t *testing.T, nc Factory) {
	ctx := context.Background()

	for _, tc := range saveCases() {
		t.Run("UserSave_KeepsAnotherChange_"+tc.name, func(t *testing.T) {
			_, caps, done := nc(t)
			t.Cleanup(done)
			for name, race := range saveRaces(caps) {
				t.Run(name, func(t *testing.T) {
					c, _, done := nc(t)
					t.Cleanup(done)
					expires := time.Hour
					if tc.expired {
						expires = -time.Hour
					}
					e := newSaveEnv(t, c, expires)
					err := race(t, e, func(ctx context.Context, c *repo.Container) error {
						return e.edit(ctx, c, func(u *user.User) { u.UpdateAlias("moved") })
					}, tc.call)

					u, findErr := c.User.FindByID(ctx, e.uid)
					require.NoError(t, findErr)
					assert.Equal(t, "moved", u.Alias(), "the change of the other request")
					// A MongoDB transaction refuses the second writer instead of waiting.
					if caps.RowLocks || !caps.RealTransactions {
						require.NoError(t, err)
						assert.True(t, tc.saved(u), "the change of %s", tc.name)
					}
				})
			}
		})
	}

	edit := func(e *saveEnv, f func(*user.User)) func(context.Context, *repo.Container) error {
		return func(ctx context.Context, c *repo.Container) error { return e.edit(ctx, c, f) }
	}
	move := func(u *user.User) { _ = u.UpdateEmail("moved@example.com") }
	for _, tc := range []struct {
		name    string
		expired bool
		change  func(*saveEnv) func(context.Context, *repo.Container) error
		call    func(*saveEnv) error
		check   func(*testing.T, *saveEnv, *user.User, error)
	}{
		{name: "CreateVerification_AddressChanged", expired: true,
			change: func(e *saveEnv) func(context.Context, *repo.Container) error { return edit(e, move) },
			call:   func(e *saveEnv) error { return e.uc.CreateVerification(ctx, saveEmail) },
			check: func(t *testing.T, e *saveEnv, u *user.User, err error) {
				assert.NoError(t, err)
				assert.Equal(t, "signup-code", u.Verification().Code())
				assert.Equal(t, "moved@example.com", u.Email())
				assert.Zero(t, e.idp.resent)
			}},
		{name: "Logout_UserDeleted",
			change: func(e *saveEnv) func(context.Context, *repo.Container) error {
				return func(ctx context.Context, c *repo.Container) error {
					return errors.Join(c.Workspace.Remove(ctx, e.wid), c.User.Remove(ctx, e.uid))
				}
			},
			call: func(e *saveEnv) error { _, err := e.uc.Logout(ctx, e.op); return err },
			check: func(t *testing.T, _ *saveEnv, u *user.User, err error) {
				assert.Error(t, err)
				assert.Nil(t, u, "a deleted user stays deleted")
			}},
		{name: "PasswordReset_TokenReplaced",
			change: func(e *saveEnv) func(context.Context, *repo.Container) error {
				return edit(e, func(u *user.User) { u.SetPasswordReset(user.PasswordResetFrom("newer-token", time.Now())) })
			},
			call: func(e *saveEnv) error { return e.uc.PasswordReset(ctx, savePassword, "reset-token") },
			check: func(t *testing.T, _ *saveEnv, u *user.User, err error) {
				assert.Error(t, err)
				require.NotNil(t, u.PasswordReset())
				assert.Equal(t, "newer-token", u.PasswordReset().Token)
				changed, err := u.MatchPassword(savePassword)
				require.NoError(t, err)
				assert.False(t, changed)
			}},
		{name: "StartPasswordReset_AddressChanged",
			change: func(e *saveEnv) func(context.Context, *repo.Container) error { return edit(e, move) },
			call:   func(e *saveEnv) error { return e.uc.StartPasswordReset(ctx, saveEmail) },
			check: func(t *testing.T, e *saveEnv, u *user.User, err error) {
				assert.NoError(t, err)
				assert.Equal(t, "moved@example.com", u.Email())
				assert.Equal(t, "reset-token", u.PasswordReset().Token)
				assert.Empty(t, e.mail.Envelopes())
			}},
		{name: "SyncSSOUser_AddressChanged",
			change: func(e *saveEnv) func(context.Context, *repo.Container) error { return edit(e, move) },
			call:   func(e *saveEnv) error { return e.sync(true) },
			check: func(t *testing.T, _ *saveEnv, u *user.User, err error) {
				assert.NoError(t, err)
				assert.Equal(t, "moved@example.com", u.Email())
				assert.False(t, u.Verification().IsVerified(), "the provider verified another address")
			}},
		{name: "SyncSSOUser_VerifiedMeanwhile", expired: true,
			change: func(e *saveEnv) func(context.Context, *repo.Container) error {
				return edit(e, func(u *user.User) { u.Verification().SetVerified(true) })
			},
			call: func(e *saveEnv) error { return e.sync(false) },
			check: func(t *testing.T, _ *saveEnv, u *user.User, err error) {
				assert.NoError(t, err)
				assert.True(t, u.Verification().IsVerified())
			}},
		{name: "VerifyUser_CodeReplaced",
			change: func(e *saveEnv) func(context.Context, *repo.Container) error {
				return edit(e, func(u *user.User) {
					u.SetVerification(user.VerificationFrom("newer-code", time.Now().Add(time.Hour), false))
				})
			},
			call: func(e *saveEnv) error { _, err := e.uc.VerifyUser(ctx, "signup-code"); return err },
			check: func(t *testing.T, _ *saveEnv, u *user.User, err error) {
				assert.Error(t, err)
				assert.False(t, u.Verification().IsVerified())
				assert.Equal(t, "newer-code", u.Verification().Code())
			}},
	} {
		t.Run("UserSave_ChecksAgain_"+tc.name, func(t *testing.T) {
			_, caps, done := nc(t)
			t.Cleanup(done)
			for name, race := range saveRaces(caps) {
				t.Run(name, func(t *testing.T) {
					c, _, done := nc(t)
					t.Cleanup(done)
					expires := time.Hour
					if tc.expired {
						expires = -time.Hour
					}
					e := newSaveEnv(t, c, expires)
					err := race(t, e, tc.change(e), tc.call)
					u, findErr := c.User.FindByID(ctx, e.uid)
					if !errors.Is(findErr, rerror.ErrNotFound) {
						require.NoError(t, findErr)
					}
					tc.check(t, e, u, err)
				})
			}
		})
	}

	t.Run("UserSave_AnonMailRequestsGiveUpOnAHeldLock", func(t *testing.T) {
		c, caps, done := nc(t)
		t.Cleanup(done)
		if !caps.RowLocks {
			t.Skip("backend does not lock rows")
		}
		e := newSaveEnv(t, c, -time.Hour)
		calls := map[string]func(context.Context, string) error{
			"CreateVerification": e.uc.CreateVerification,
			"StartPasswordReset": e.uc.StartPasswordReset,
		}
		require.NoError(t, usecasex.DoTransaction(ctx, c.Transaction, 0, func(ctx context.Context) error {
			if _, err := c.Workspace.FindByIDForUpdate(ctx, e.wid); err != nil {
				return err
			}
			for name, call := range calls {
				res := make(chan error, 1)
				go func() { res <- call(context.Background(), saveEmail) }()
				select {
				case err := <-res:
					assert.NoError(t, err, name)
				case <-time.After(2 * time.Second):
					assert.Fail(t, "still waits for the lock", name)
				}
			}
			return nil
		}))
		u, err := c.User.FindByID(ctx, e.uid)
		require.NoError(t, err)
		assert.Equal(t, "signup-code", u.Verification().Code())
		assert.Equal(t, "reset-token", u.PasswordReset().Token)
		assert.Empty(t, e.mail.Envelopes())
		assert.Zero(t, e.idp.resent)

		for name, call := range calls {
			require.NoError(t, call(ctx, saveEmail), name)
		}
		assert.Len(t, e.mail.Envelopes(), 1, "a later request works")
		assert.Equal(t, 1, e.idp.resent)
	})

	t.Run("UserSave_ParallelWithDeleteMe", func(t *testing.T) {
		c, caps, done := nc(t)
		t.Cleanup(done)
		if !caps.RowLocks {
			t.Skip("backend does not lock rows")
		}
		for range 10 {
			e := newSaveEnv(t, c, time.Hour)
			for range 2 {
				require.NoError(t, c.Workspace.Save(ctx, workspace.New().NewID().Name("shared").
					Members(map[id.UserID]workspace.Member{e.uid: {Role: role.RoleOwner, InvitedBy: e.uid}}).MustBuild()))
			}
			calls := []func(*saveEnv) error{func(e *saveEnv) error { return e.uc.DeleteMe(ctx, e.uid, e.op) }}
			for _, tc := range saveCases() {
				if tc.name != "SyncSSOUser_Resend" && tc.name != "SyncSSOUser_Verified" {
					calls = append(calls, tc.call)
				}
			}
			var wg sync.WaitGroup
			errs := make([]error, len(calls))
			for n, call := range calls {
				wg.Go(func() { errs[n] = call(e) })
			}
			wg.Wait()
			require.NoError(t, errs[0])
			for _, err := range errs[1:] {
				if err != nil && !errors.Is(err, interfaces.ErrUserInvalidPasswordReset) && !errors.Is(err, interfaces.ErrPermissionDenied) {
					assert.ErrorIs(t, err, rerror.ErrNotFound)
				}
			}
			_, err := c.User.FindByID(ctx, e.uid)
			assert.ErrorIs(t, err, rerror.ErrNotFound)
		}
	})
}
