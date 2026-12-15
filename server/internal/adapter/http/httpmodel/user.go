package httpmodel

import (
	"context"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/dregexp"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/util"
)

// UserMetadataResponse mirrors UserMetadata.
type UserMetadataResponse struct {
	Description string `json:"description"`
	Website     string `json:"website"`
	// A signed URL that expires, so do not store it.
	PhotoURL string `json:"photo_url"`
	Lang     string `json:"lang"`
	Theme    string `json:"theme"`
}

// VerificationResponse mirrors Verification.
type VerificationResponse struct {
	Expiration string `json:"expiration"`
	Verified   bool   `json:"verified"`
}

// MemberUserResponse holds exactly the fields of the GraphQL User type. A
// workspace member's embedded user uses it alone, so, as in GraphQL, it shows
// no deletion state.
type MemberUserResponse struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Alias string `json:"alias"`
	// Email is empty unless the caller is this user. Signup, verification,
	// maintainer-only routes and sync-sso called with its API key include it.
	Email     string  `json:"email"`
	Host      *string `json:"host,omitempty"`
	Workspace string  `json:"workspace"`
	// Auths lists the user's login providers. Like Email, it is empty unless
	// the caller is this user.
	Auths        []string              `json:"auths"`
	Metadata     *UserMetadataResponse `json:"metadata"`
	Verification *VerificationResponse `json:"verification,omitempty"`
}

// UserResponse is the GraphQL User type plus deletion state and timestamps.
type UserResponse struct {
	MemberUserResponse
	IsDeleted bool       `json:"is_deleted"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
	CreatedAt *time.Time `json:"created_at,omitempty"`
	// PlatformRoles and Workspaces are populated by GET /api/users/all and by
	// GET /api/users/{id} when callers request their own record. Other endpoints
	// leave them nil.
	PlatformRoles []string                `json:"platform_roles,omitempty"`
	Workspaces    []UserWorkspaceResponse `json:"workspaces,omitempty"`
	// Subs lists the login subs; only maintainer routes return it.
	Subs []string `json:"subs,omitempty"`
}

// UserBySubResponse pairs a requested login sub with the user that holds it.
type UserBySubResponse struct {
	Sub  string        `json:"sub"`
	User *UserResponse `json:"user"`
}

// UserWorkspaceResponse is a single workspace membership surfaced on UserResponse.Workspaces.
// Name and Alias are populated by ApplyPermittables when a workspace map is provided.
type UserWorkspaceResponse struct {
	WorkspaceID string `json:"workspace_id"`
	Name        string `json:"name,omitempty"`
	Alias       string `json:"alias,omitempty"`
	Role        string `json:"role"`
}

// MeResponse mirrors the GraphQL Me type.
type MeResponse struct {
	ID             string                `json:"id"`
	Name           string                `json:"name"`
	Alias          string                `json:"alias"`
	Email          string                `json:"email"`
	Metadata       *UserMetadataResponse `json:"metadata"`
	Host           *string               `json:"host,omitempty"`
	LatestLogoutAt *time.Time            `json:"latest_logout_at,omitempty"`
	MyWorkspaceID  string                `json:"my_workspace_id"`
	// MyWorkspace is set only with ?expand=my_workspace. It stays absent when
	// the personal workspace no longer exists, rather than failing the request.
	MyWorkspace *WorkspaceResponse `json:"my_workspace,omitempty"`
	Auths       []string           `json:"auths"`
}

// MFAStatusResponse mirrors the GraphQL MFAStatus type.
type MFAStatusResponse struct {
	Enrolled bool `json:"enrolled"`
}

// MFAEnrollResponse mirrors the GraphQL MFAEnrollResult type.
type MFAEnrollResponse struct {
	EnrollmentURL string `json:"enrollment_url"`
}

// MFARecoveryCodeResponse mirrors the GraphQL MFARecoveryCodeResult type.
type MFARecoveryCodeResponse struct {
	RecoveryCode string `json:"recovery_code"`
}

// SimpleUserResponse mirrors the user.Simple shape used by userByNameOrEmail.
type SimpleUserResponse struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Email is empty unless the caller is this user.
	Email string `json:"email"`
}

func metadataResponse(u *user.User) *UserMetadataResponse {
	m := u.Metadata()
	return &UserMetadataResponse{
		Description: m.Description(),
		Website:     m.Website(),
		PhotoURL:    m.PhotoURL(),
		Lang:        m.Lang().String(),
		Theme:       string(m.Theme()),
	}
}

// EmailViewer decides whose email and login providers a user response
// carries. GraphQL shows them only to that user (@visibility(level: SELF)),
// and REST follows it.
type EmailViewer struct {
	all                  bool
	self                 *user.ID
	billingEmailAsMember bool
	subs                 bool
}

// ViewerOf shows the caller's own email and login providers only. A nil
// caller sees none. A client acting for the caller sees the caller's own
// fields but nothing the caller sees only as a workspace member, such as a
// billing email (ADR-0002 decision 6).
func ViewerOf(caller *user.User, op *workspace.Operator) EmailViewer {
	if caller == nil {
		return EmailViewer{}
	}
	uid := caller.ID()
	return EmailViewer{self: &uid, billingEmailAsMember: op.IsUserSelf()}
}

// UnrestrictedViewer shows every email and login provider. Use it only where
// the route already limits who gets the record: signup and verification return
// the caller's own record, the sync-sso API key is a trusted service, and the
// interactor admits only maintainers.
func UnrestrictedViewer() EmailViewer { return EmailViewer{all: true} }

// MaintainerViewer is UnrestrictedViewer plus login subs, for routes the
// interactor admits only maintainers to.
func MaintainerViewer() EmailViewer { return EmailViewer{all: true, subs: true} }

func (v EmailViewer) sees(uid user.ID) bool {
	return v.all || (v.self != nil && *v.self == uid)
}

func (v EmailViewer) email(uid user.ID, email string) string {
	if v.sees(uid) {
		return email
	}
	return ""
}

func (v EmailViewer) auths(uid user.ID, auths user.Auths) []string {
	if !v.sees(uid) {
		return []string{}
	}
	return util.Map(auths, func(a user.Auth) string { return a.Provider })
}

// newMemberUserResponse converts a domain user to the GraphQL User fields,
// leaving the photo unsigned.
func newMemberUserResponse(u *user.User, viewer EmailViewer) *MemberUserResponse {
	if u == nil {
		return nil
	}
	var v *VerificationResponse
	if u.Verification() != nil {
		v = &VerificationResponse{
			Expiration: u.Verification().Expiration().Format("2006-01-02T15:04:05.000Z"),
			Verified:   u.Verification().IsVerified(),
		}
	}
	host := u.Host()
	var hp *string
	if host != "" {
		hp = &host
	}
	return &MemberUserResponse{
		ID:           u.ID().String(),
		Name:         u.Name(),
		Alias:        u.Alias(),
		Email:        viewer.email(u.ID(), u.Email()),
		Host:         hp,
		Workspace:    u.Workspace().String(),
		Auths:        viewer.auths(u.ID(), u.Auths()),
		Metadata:     metadataResponse(u),
		Verification: v,
	}
}

// NewUserResponse converts a domain user to a UserResponse with a signed photo.
func NewUserResponse(ctx context.Context, photos adapter.PhotoSigner, u *user.User, viewer EmailViewer) *UserResponse {
	return NewUserResponses(ctx, photos, user.List{u}, viewer)[0]
}

// NewUserResponses converts a domain user list, signing every photo.
func NewUserResponses(ctx context.Context, photos adapter.PhotoSigner, ul user.List, viewer EmailViewer) []*UserResponse {
	out := make([]*UserResponse, 0, len(ul))
	var urls []*string
	for _, u := range ul {
		if u == nil {
			out = append(out, nil)
			continue
		}
		r := &UserResponse{
			MemberUserResponse: *newMemberUserResponse(u, viewer),
			IsDeleted:          u.IsDeleted(),
			DeletedAt:          u.DeletedAt(),
			CreatedAt:          u.CreatedAt(),
		}
		if viewer.subs {
			r.Subs = util.Map(u.Auths(), func(a user.Auth) string { return a.Sub })
		}
		urls = append(urls, &r.Metadata.PhotoURL)
		out = append(out, r)
	}
	photos.SignAll(ctx, urls)
	return out
}

// WorkspaceInfo holds the display fields resolved from a workspace record.
type WorkspaceInfo struct {
	Name  string
	Alias string
}

// ApplyPermittables enriches a batch of UserResponses with global roles and
// workspace memberships from their Permittable records, keyed by user ID.
// roleNames maps role ULID → role name (e.g. "owner"). wsInfo maps workspace
// ULID → WorkspaceInfo. Both maps may be nil; absent entries fall back to raw IDs.
func ApplyPermittables(responses []*UserResponse, perms permittable.List, roleNames map[string]string, wsInfo map[string]WorkspaceInfo) {
	byUserID := make(map[string]*permittable.Permittable, len(perms))
	for _, p := range perms {
		byUserID[p.UserID().String()] = p
	}

	for _, res := range responses {
		p, ok := byUserID[res.ID]
		if !ok {
			continue
		}

		roleIDs := p.RoleIDs()
		platformRoles := make([]string, 0, len(roleIDs))
		for _, r := range roleIDs {
			rid := r.String()
			if name, ok := roleNames[rid]; ok {
				platformRoles = append(platformRoles, name)
			} else {
				platformRoles = append(platformRoles, rid)
			}
		}
		res.PlatformRoles = platformRoles

		wsRoles := p.WorkspaceRoles()
		workspaces := make([]UserWorkspaceResponse, 0, len(wsRoles))
		for _, wr := range wsRoles {
			wsID := wr.ID().String()
			roleID := wr.RoleID().String()
			roleName := roleID
			if name, ok := roleNames[roleID]; ok {
				roleName = name
			}
			entry := UserWorkspaceResponse{
				WorkspaceID: wsID,
				Role:        roleName,
			}
			if info, ok := wsInfo[wsID]; ok {
				entry.Name = info.Name
				entry.Alias = info.Alias
			}
			workspaces = append(workspaces, entry)
		}
		res.Workspaces = workspaces
	}
}

// NewMeResponse converts a domain user to a MeResponse with a signed photo.
func NewMeResponse(ctx context.Context, photos adapter.PhotoSigner, u *user.User) *MeResponse {
	if u == nil {
		return nil
	}
	var ll *time.Time
	if !u.LatestLogoutAt().IsZero() {
		t := u.LatestLogoutAt()
		ll = &t
	}
	host := u.Host()
	var hp *string
	if host != "" {
		hp = &host
	}
	res := &MeResponse{
		ID:             u.ID().String(),
		Name:           u.Name(),
		Alias:          u.Alias(),
		Email:          u.Email(),
		Metadata:       metadataResponse(u),
		Host:           hp,
		LatestLogoutAt: ll,
		MyWorkspaceID:  u.Workspace().String(),
		Auths:          util.Map(u.Auths(), func(a user.Auth) string { return a.Provider }),
	}
	photos.SignAll(ctx, []*string{&res.Metadata.PhotoURL})
	return res
}

// NewSimpleUserResponse converts a *user.Simple.
func NewSimpleUserResponse(u *user.Simple, viewer EmailViewer) *SimpleUserResponse {
	if u == nil {
		return nil
	}
	return &SimpleUserResponse{ID: u.ID.String(), Name: u.Name, Email: viewer.email(u.ID, u.Email)}
}

// --- Request DTOs ---

// UpdateMeRequest mirrors updateMe input.
type UpdateMeRequest struct {
	Alias                *string `json:"alias,omitempty"`
	Description          *string `json:"description,omitempty"`
	Email                *string `json:"email,omitempty" validate:"omitempty,email"`
	Lang                 *string `json:"lang,omitempty"`
	Name                 *string `json:"name,omitempty"`
	Password             *string `json:"password,omitempty"`
	PasswordConfirmation *string `json:"password_confirmation,omitempty"`
	PhotoURL             *string `json:"photo_url,omitempty"`
	Theme                *string `json:"theme,omitempty" validate:"omitempty,oneof=default dark light"`
	Website              *string `json:"website,omitempty"`
}

// ToInteractorInput converts to interfaces.UpdateMeParam.
func (r *UpdateMeRequest) ToInteractorInput() interfaces.UpdateMeParam {
	return interfaces.UpdateMeParam{
		Alias:                r.Alias,
		Description:          r.Description,
		Email:                r.Email,
		Lang:                 ParseLang(r.Lang),
		Name:                 r.Name,
		Password:             r.Password,
		PasswordConfirmation: r.PasswordConfirmation,
		PhotoURL:             r.PhotoURL,
		Theme:                ParseTheme(r.Theme),
		Website:              r.Website,
	}
}

// SignupRequest mirrors signup input.
type SignupRequest struct {
	ID          *string            `json:"id,omitempty"`
	WorkspaceID *string            `json:"workspace_id,omitempty"`
	Name        string             `json:"name" validate:"required"`
	Email       string             `json:"email" validate:"required,email"`
	Password    string             `json:"password" validate:"required"`
	Secret      *string            `json:"secret,omitempty"`
	Lang        *string            `json:"lang,omitempty"`
	Theme       *string            `json:"theme,omitempty" validate:"omitempty,oneof=default dark light"`
	MockAuth    *bool              `json:"mock_auth,omitempty"`
	Policies    []PolicyRefRequest `json:"policies,omitempty" validate:"omitempty,dive"`
}

// SignupOIDCRequest mirrors signupOIDC input.
type SignupOIDCRequest struct {
	ID          *string            `json:"id,omitempty"`
	WorkspaceID *string            `json:"workspace_id,omitempty"`
	Name        *string            `json:"name,omitempty"`
	Email       *string            `json:"email,omitempty" validate:"omitempty,email"`
	Sub         *string            `json:"sub,omitempty"`
	Lang        *string            `json:"lang,omitempty"`
	Secret      *string            `json:"secret,omitempty"`
	Policies    []PolicyRefRequest `json:"policies,omitempty" validate:"omitempty,dive"`
}

// SyncSSOUserRequest is the request body for POST /users/sync-sso.
type SyncSSOUserRequest struct {
	ID          *string `json:"id,omitempty"`
	WorkspaceID *string `json:"workspace_id,omitempty"`
	Name        string  `json:"name" validate:"required"`
	Email       string  `json:"email" validate:"required,email"`
	Sub         string  `json:"sub" validate:"required"`
	Lang        *string `json:"lang,omitempty"`
	Theme       *string `json:"theme,omitempty" validate:"omitempty,oneof=default dark light"`
}

// CreateVerificationRequest mirrors createVerification input.
type CreateVerificationRequest struct {
	Email string `json:"email" validate:"required,email"`
}

// VerifyUserRequest mirrors verifyUser input.
type VerifyUserRequest struct {
	Code string `json:"code" validate:"required"`
}

// StartPasswordResetRequest mirrors startPasswordReset input.
type StartPasswordResetRequest struct {
	Email string `json:"email" validate:"required,email"`
}

// PasswordResetRequest mirrors passwordReset input.
type PasswordResetRequest struct {
	Password string `json:"password" validate:"required"`
	Token    string `json:"token" validate:"required"`
}

// FindOrCreateRequest mirrors findOrCreate input.
type FindOrCreateRequest struct {
	Sub   string `json:"sub" validate:"required"`
	Iss   string `json:"iss" validate:"required"`
	Token string `json:"token" validate:"required"`
}

// UpdateUserBySubRequest is the request body for PATCH /api/users/by-sub/:sub.
// Accepts optional fields; omitted fields are left unchanged.
type UpdateUserBySubRequest struct {
	Name *string `json:"name,omitempty"`
}

// SetPlatformRolesBySubRequest is the request body for PUT /api/users/by-sub/:sub/platform-roles.
// RoleNames accepts human-readable role names (e.g. "owner"). An empty slice clears all platform roles.
type SetPlatformRolesBySubRequest struct {
	RoleNames []string `json:"role_names"`
}

// MessageResponse is a simple {success:true} body for void mutations.
type MessageResponse struct {
	Success bool `json:"success"`
}

// SanitizeUsername replaces email-formatted usernames with a unique string
func SanitizeUsername(username string) string {
	if dregexp.IsEmailFormat(username) {
		// Generate unique string using ULID (26 characters, guaranteed unique)
		return "user-" + user.NewID().String()
	}
	return username
}
