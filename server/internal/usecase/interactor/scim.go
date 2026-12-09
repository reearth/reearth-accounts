package interactor

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/reearth/reearth-accounts/server/internal/rbac"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
)

type Scim struct {
	cerbos          interfaces.Cerbos
	permittableRepo permittable.Repo
	repos           *repo.Container
	roleRepo        role.Repo
}

func NewScim(repos *repo.Container, cerbos interfaces.Cerbos) *Scim {
	return &Scim{
		cerbos:          cerbos,
		permittableRepo: repos.Permittable,
		repos:           repos,
		roleRepo:        repos.Role,
	}
}

// findRole looks up a role by name, auto-creating it when REEARTH_MOCK_AUTH is set.
func (i *Scim) findRole(ctx context.Context, roleName string) (*role.Role, error) {
	r, err := i.roleRepo.FindByName(ctx, roleName)
	if err != nil {
		if errors.Is(err, rerror.ErrNotFound) && os.Getenv("REEARTH_MOCK_AUTH") == "true" {
			applog.Info(ctx, "[MockAuth] Auto-creating role", applog.Role(roleName))
			newRole := role.New().NewID().Name(roleName).MustBuild()
			if saveErr := i.roleRepo.Save(ctx, *newRole); saveErr != nil {
				return nil, applog.ErrorWithCallerLogging(ctx, "failed to auto-create role", saveErr)
			}
			return newRole, nil
		}
		return nil, err
	}
	return r, nil
}

// updatePermittable syncs a user's workspace role into the Permittable store.
func (i *Scim) updatePermittable(ctx context.Context, userID user.ID, workspaceID workspace.ID, roleName role.RoleType) error {
	r, err := i.findRole(ctx, string(roleName))
	if err != nil {
		return err
	}

	p, err := i.permittableRepo.FindByUserID(ctx, userID)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return err
	}
	if p == nil {
		p, err = permittable.New().NewID().UserID(userID).Build()
		if err != nil {
			return err
		}
	}
	p.UpdateWorkspaceRole(workspaceID, r.ID())
	return i.permittableRepo.Save(ctx, *p)
}

// removePermittable removes a user's workspace role from the Permittable store.
func (i *Scim) removePermittable(ctx context.Context, workspaceID workspace.ID, userID user.ID) error {
	p, err := i.permittableRepo.FindByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, rerror.ErrNotFound) {
			return nil
		}
		return applog.ErrorWithCallerLogging(ctx, "failed to fetch permittable", err)
	}
	before := p.UpdatedAt()
	p.RemoveWorkspaceRole(workspaceID)
	if p.UpdatedAt().Equal(before) {
		return nil
	}
	return i.permittableRepo.Save(ctx, *p)
}

func (i *Scim) DeleteScimGroup(ctx context.Context, workspaceID workspace.ID, groupName string) error {
	return Run0(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return err
		}

		cfg := ws.ScimConfig()
		if cfg == nil {
			return nil
		}

		mapping := cfg.GroupRoleMapping()
		delete(mapping, groupName)
		cfg.SetGroupRoleMapping(mapping)
		ws.SetScimConfig(cfg)

		return i.repos.Workspace.Save(ctx, ws)
	})
}

func (i *Scim) DeprovisionScimUser(ctx context.Context, workspaceID workspace.ID, externalID string) error {
	return Run0(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return err
		}

		userID, ok := ws.Members().UserByExternalID(externalID)
		if !ok {
			return interfaces.ErrSCIMUserNotFound
		}

		if ws.Members().IsOnlyOwner(userID) {
			return interfaces.ErrOwnerCannotLeaveTheWorkspace
		}

		if err := ws.Members().SetUserDisabled(userID, true); err != nil {
			return err
		}

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return err
		}

		return i.removePermittable(ctx, workspaceID, userID)
	})
}

func (i *Scim) DeprovisionScimUserByUserID(ctx context.Context, workspaceID workspace.ID, userID user.ID) error {
	return Run0(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return err
		}

		if !ws.Members().HasUser(userID) {
			return interfaces.ErrSCIMUserNotFound
		}

		if ws.Members().IsOnlyOwner(userID) {
			return interfaces.ErrOwnerCannotLeaveTheWorkspace
		}

		if err := ws.Members().SetUserDisabled(userID, true); err != nil {
			return err
		}

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return err
		}

		return i.removePermittable(ctx, workspaceID, userID)
	})
}

func (i *Scim) GenerateScimToken(ctx context.Context, workspaceID workspace.ID, operator *workspace.Operator) (string, error) {
	if !operator.IsUserSelf() {
		return "", interfaces.ErrInvalidOperator
	}
	return Run1(ctx, operator, i.repos, Usecase().Transaction().WithMaintainableWorkspaces(workspaceID), func(ctx context.Context) (string, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return "", err
		}

		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		// Token format: "<workspaceID>.<base64url-random>"
		// The workspace ID prefix lets the auth middleware do a single FindByID
		// instead of scanning every workspace on every SCIM request.
		plaintext := workspaceID.String() + "." + base64.RawURLEncoding.EncodeToString(raw)

		// SHA-256 is sufficient for 256-bit random tokens; bcrypt's slowness only
		// matters for low-entropy secrets (passwords), not cryptographically random keys.
		sum := sha256.Sum256([]byte(plaintext))
		tokenHash := hex.EncodeToString(sum[:])

		// A SCIM config exists only once a platform admin has made SCIM
		// available for the workspace (SetWorkspaceScimAvailable). Creating it
		// here would let any workspace maintainer, including the owner of a
		// personal workspace, skip that approval (compliance SEC-06).
		cfg := ws.ScimConfig()
		if cfg == nil {
			return "", interfaces.ErrSCIMNotEnabled
		}
		cfg.SetTokenHash(tokenHash)
		ws.SetScimConfig(cfg)

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return "", err
		}

		return plaintext, nil
	})
}

func (i *Scim) GetScimConfig(ctx context.Context, workspaceID workspace.ID, operator *workspace.Operator) (*workspace.ScimConfig, error) {
	if !operator.IsUserSelf() {
		return nil, interfaces.ErrInvalidOperator
	}
	return Run1(ctx, operator, i.repos, Usecase().WithMaintainableWorkspaces(workspaceID), func(ctx context.Context) (*workspace.ScimConfig, error) {
		ws, err := i.repos.Workspace.FindByID(ctx, workspaceID)
		if err != nil {
			return nil, err
		}

		cfg := ws.ScimConfig()
		if cfg == nil {
			return nil, nil
		}

		if cfg.TokenHash() != "" {
			cfg.SetTokenHash("***")
		}

		return cfg, nil
	})
}

func (i *Scim) GetScimUser(ctx context.Context, workspaceID workspace.ID, userID user.ID) (*user.User, error) {
	ws, err := i.repos.Workspace.FindByID(ctx, workspaceID)
	if err != nil {
		return nil, err
	}

	m := ws.Members().User(userID)
	if m == nil {
		return nil, interfaces.ErrSCIMUserNotFound
	}

	return i.repos.User.FindByID(ctx, userID)
}

// ListScimUsers returns active workspace members, optionally filtered by a
// simple SCIM filter expression. Supported filters:
//   - empty: all active members
//   - `userName eq "<email>"`: members whose account email matches
//   - `externalId eq "<id>"`: members whose SCIM external ID matches
//
// Unsupported filter expressions return ErrOperationDenied.
func (i *Scim) ListScimUsers(ctx context.Context, workspaceID workspace.ID, filter string) ([]*user.User, error) {
	ws, err := i.repos.Workspace.FindByID(ctx, workspaceID)
	if err != nil {
		return nil, err
	}

	members := ws.Members().Users()

	// Parse filter
	var filterAttr, filterVal string
	if f := strings.TrimSpace(filter); f != "" {
		parts := strings.SplitN(f, " eq ", 2)
		if len(parts) != 2 {
			return nil, interfaces.ErrOperationDenied
		}
		filterAttr = strings.ToLower(strings.TrimSpace(parts[0]))
		filterVal = strings.Trim(strings.TrimSpace(parts[1]), `"`)
		if filterAttr != "username" && filterAttr != "externalid" {
			return nil, interfaces.ErrOperationDenied
		}
	}

	// Collect all user IDs (including disabled — SCIM needs them for reconciliation).
	userIDs := make(user.IDList, 0, len(members))
	for uid, m := range members {
		if filterAttr == "externalid" {
			if m.ExternalID == filterVal {
				userIDs = append(userIDs, uid)
			}
			continue
		}
		userIDs = append(userIDs, uid)
	}
	// Sort for stable ordering across calls — map iteration is non-deterministic,
	// and the repositories preserve the requested-ID order, so pagination would
	// otherwise produce duplicates or gaps on consecutive pages.
	sort.Slice(userIDs, func(i, j int) bool {
		return userIDs[i].String() < userIDs[j].String()
	})

	if len(userIDs) == 0 {
		return nil, nil
	}

	users, err := i.repos.User.FindByIDs(ctx, userIDs)
	if err != nil {
		return nil, err
	}

	res := make([]*user.User, 0, len(users))
	for _, u := range users {
		if u == nil {
			continue
		}
		if filterAttr == "username" && !strings.EqualFold(u.Email(), filterVal) {
			continue
		}
		res = append(res, u)
	}
	return res, nil
}

func (i *Scim) ProvisionScimUser(ctx context.Context, param interfaces.ProvisionScimUserParam) (*user.User, error) {
	return Run1(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) (*user.User, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, param.WorkspaceID)
		if err != nil {
			return nil, err
		}
		if !ws.ScimConfig().Enabled() {
			return nil, interfaces.ErrSCIMNotEnabled
		}

		roleType := param.Role
		if roleType == "" {
			roleType = role.RoleReader
		}
		if !roleType.Valid() || roleType == role.RoleSelf || roleType == role.RoleOwner {
			return nil, fmt.Errorf("%w: invalid workspace role %q", interfaces.ErrOperationDenied, roleType)
		}

		// Idempotent: already provisioned by this ExternalID — sync disabled state.
		if uid, ok := ws.Members().UserByExternalID(param.ExternalID); ok {
			mem := ws.Members().User(uid)
			if mem != nil && mem.Disabled != param.Disabled {
				if param.Disabled && ws.Members().IsOnlyOwner(uid) {
					return nil, interfaces.ErrOwnerCannotLeaveTheWorkspace
				}
				if err := ws.Members().SetUserDisabled(uid, param.Disabled); err != nil {
					return nil, err
				}
				if err := i.repos.Workspace.Save(ctx, ws); err != nil {
					return nil, err
				}
				if param.Disabled {
					if err := i.removePermittable(ctx, param.WorkspaceID, uid); err != nil {
						return nil, err
					}
				} else {
					if err := i.updatePermittable(ctx, uid, param.WorkspaceID, ws.Members().UserRole(uid)); err != nil {
						return nil, err
					}
				}
			} else if !param.Disabled {
				if err := i.updatePermittable(ctx, uid, param.WorkspaceID, ws.Members().UserRole(uid)); err != nil {
					return nil, err
				}
			}
			return i.repos.User.FindByID(ctx, uid)
		}

		// User may already exist from JIT or manual invite
		existingUser, err := i.repos.User.FindByEmail(ctx, param.Email)
		if err != nil && !errors.Is(err, rerror.ErrNotFound) {
			return nil, err
		}

		if existingUser != nil {
			alreadyMember := ws.Members().HasUser(existingUser.ID())
			if !alreadyMember {
				if err := ws.Members().Join(existingUser, roleType, existingUser.ID()); err != nil {
					return nil, err
				}
			} else {
				// Existing workspace member: guard sole-owner before disabling.
				if param.Disabled && ws.Members().IsOnlyOwner(existingUser.ID()) {
					return nil, interfaces.ErrOwnerCannotLeaveTheWorkspace
				}
				mem := ws.Members().User(existingUser.ID())
				if mem != nil && mem.Disabled != param.Disabled {
					if err := ws.Members().SetUserDisabled(existingUser.ID(), param.Disabled); err != nil {
						return nil, err
					}
				}
				// SCIM never changes an owner's role; another owner may have granted it.
				if currentRole := ws.Members().UserRole(existingUser.ID()); currentRole != roleType && currentRole != role.RoleOwner {
					if err := ws.Members().UpdateUserRole(existingUser.ID(), roleType); err != nil {
						return nil, err
					}
				}
			}
			if err := ws.Members().SetUserExternalID(existingUser.ID(), param.ExternalID); err != nil {
				return nil, err
			}
			// For new joins with param.Disabled, set the disabled flag before persisting.
			if !alreadyMember && param.Disabled {
				if err := ws.Members().SetUserDisabled(existingUser.ID(), true); err != nil {
					return nil, err
				}
			}
			if err := i.repos.Workspace.Save(ctx, ws); err != nil {
				return nil, err
			}
			if param.Disabled {
				if err := i.removePermittable(ctx, param.WorkspaceID, existingUser.ID()); err != nil {
					return nil, err
				}
			} else {
				if err := i.updatePermittable(ctx, existingUser.ID(), param.WorkspaceID, ws.Members().UserRole(existingUser.ID())); err != nil {
					return nil, err
				}
			}
			return existingUser, nil
		}

		// Create new user + personal workspace
		newUser, personalWS, err := workspace.Init(workspace.InitParams{
			Email: param.Email,
			Name:  param.Name,
		})
		if err != nil {
			return nil, err
		}
		roleSelf, err := i.findRole(ctx, role.RoleSelf.String())
		if err != nil {
			return nil, err
		}
		roleOwner, err := i.findRole(ctx, role.RoleOwner.String())
		if err != nil {
			return nil, err
		}
		if !param.Disabled {
			if _, err := i.findRole(ctx, roleType.String()); err != nil {
				return nil, err
			}
		}
		if err := i.repos.User.Create(ctx, newUser); err != nil {
			return nil, err
		}
		if err := i.repos.Workspace.Save(ctx, personalWS); err != nil {
			return nil, err
		}

		// Bootstrap permittable with the self role and personal workspace owner
		// role, mirroring what normal signup paths do so the user can access
		// their own personal workspace through Cerbos.
		personalWsRole := permittable.NewWorkspaceRole(personalWS.ID(), roleOwner.ID())
		perm := permittable.New().NewID().
			RoleIDs([]id.RoleID{roleSelf.ID()}).
			UserID(newUser.ID()).
			WorkspaceRoles([]permittable.WorkspaceRole{personalWsRole}).
			MustBuild()
		if err := i.permittableRepo.Save(ctx, *perm); err != nil {
			return nil, err
		}

		if err := ws.Members().Join(newUser, roleType, newUser.ID()); err != nil {
			return nil, err
		}
		if err := ws.Members().SetUserExternalID(newUser.ID(), param.ExternalID); err != nil {
			return nil, err
		}
		if param.Disabled {
			if err := ws.Members().SetUserDisabled(newUser.ID(), true); err != nil {
				return nil, err
			}
		}
		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return nil, err
		}
		if !param.Disabled {
			if err := i.updatePermittable(ctx, newUser.ID(), param.WorkspaceID, roleType); err != nil {
				return nil, err
			}
		}

		return newUser, nil
	})
}

func (i *Scim) ReactivateScimUserByUserID(ctx context.Context, workspaceID workspace.ID, userID user.ID) error {
	return Run0(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return err
		}

		m := ws.Members().User(userID)
		if m == nil {
			return interfaces.ErrSCIMUserNotFound
		}

		if !m.Disabled {
			return nil
		}

		if err := ws.Members().SetUserDisabled(userID, false); err != nil {
			return err
		}

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return err
		}

		return i.updatePermittable(ctx, userID, workspaceID, ws.Members().UserRole(userID))
	})
}

func (i *Scim) RevokeScimToken(ctx context.Context, workspaceID workspace.ID, operator *workspace.Operator) error {
	if !operator.IsUserSelf() {
		return interfaces.ErrInvalidOperator
	}
	return Run0(ctx, operator, i.repos, Usecase().Transaction().WithMaintainableWorkspaces(workspaceID), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return err
		}

		cfg := ws.ScimConfig()
		if cfg == nil {
			return nil
		}
		cfg.SetEnabled(false)
		cfg.SetTokenHash("")
		ws.SetScimConfig(cfg)

		return i.repos.Workspace.Save(ctx, ws)
	})
}

// SyncScimGroup reconciles workspace membership for one IdP group.
//
// NOTE: Group isolation — members from group A are not tracked separately from
// group B. If a user belongs to multiple groups, removing them from one group
// while they remain in another will still disable them. Full group isolation
// requires persisting a per-member group ID, which is a future enhancement.
func (i *Scim) SyncScimGroup(ctx context.Context, workspaceID workspace.ID, _, groupName string, members []interfaces.ScimGroupMember) error {
	return Run0(ctx, nil, i.repos, Usecase().Transaction(), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return err
		}
		if !ws.ScimConfig().Enabled() {
			return interfaces.ErrSCIMNotEnabled
		}

		// Determine role for this group.
		// Owner role is never applied via SCIM group sync: it must be assigned
		// through the normal member management API so that ErrCannotChangeRoleToOwner
		// and self-promotion guards are enforced. This also prevents a misconfigured
		// SCIM config (set before the owner-mapping guard was in place) from silently
		// escalating members.
		groupRole := role.RoleReader
		if mapping := ws.ScimConfig().GroupRoleMapping(); mapping != nil {
			if r, ok := mapping[groupName]; ok && r != role.RoleOwner {
				groupRole = r
			}
		}

		// Index incoming members by ExternalID and UserID.
		// Wire members from group sync carry UserID but no ExternalID, so we
		// must check both sets to avoid incorrectly deprovisioning them.
		incomingExtIDs := make(map[string]struct{}, len(members))
		incomingUserIDs := make(map[user.ID]struct{}, len(members))
		for _, m := range members {
			if m.ExternalID != "" {
				incomingExtIDs[m.ExternalID] = struct{}{}
			}
			if m.UserID != nil {
				incomingUserIDs[*m.UserID] = struct{}{}
			}
		}

		// Provision or update role for each incoming member
		for _, m := range members {
			uid, exists := ws.Members().UserByExternalID(m.ExternalID)
			if exists {
				mem := ws.Members().User(uid)
				// Re-enable if the member was previously deprovisioned.
				if mem != nil && mem.Disabled {
					if err := ws.Members().SetUserDisabled(uid, false); err != nil {
						return err
					}
					if err := i.updatePermittable(ctx, uid, workspaceID, ws.Members().UserRole(uid)); err != nil {
						return err
					}
				}
				if currentRole := ws.Members().UserRole(uid); currentRole != groupRole {
					// SCIM never changes an owner's role; another owner may have granted it.
					if currentRole == role.RoleOwner {
						continue
					}
					if err := ws.Members().UpdateUserRole(uid, groupRole); err != nil {
						return err
					}
					if err := i.updatePermittable(ctx, uid, workspaceID, groupRole); err != nil {
						return err
					}
				}
				continue
			}

			// Resolve user from provided UserID
			var targetUser *user.User
			if m.UserID != nil {
				targetUser, err = i.repos.User.FindByID(ctx, *m.UserID)
				if err != nil && !errors.Is(err, rerror.ErrNotFound) {
					return err
				}
			}
			if targetUser == nil {
				continue
			}

			// Group sync only manages users who are already members, which are
			// the users this workspace's SCIM /Users endpoint exposes. Joining an
			// arbitrary account by ID would add users without their consent and
			// expose their email through /Users (compliance SEC-06). An IdP
			// provisions a user through POST /Users before referencing it in a
			// group, so legitimate members are never skipped here.
			if !ws.Members().HasUser(targetUser.ID()) {
				continue
			}
			mem := ws.Members().User(targetUser.ID())
			// Re-enable existing member if disabled.
			if mem != nil && mem.Disabled {
				if err := ws.Members().SetUserDisabled(targetUser.ID(), false); err != nil {
					return err
				}
			}
			if currentRole := ws.Members().UserRole(targetUser.ID()); currentRole != groupRole {
				// SCIM never changes an owner's role: skip the role update but
				// still link the ExternalID and sync Permittable with the
				// retained role so the user can be reconciled on later syncs.
				if currentRole != role.RoleOwner {
					if err := ws.Members().UpdateUserRole(targetUser.ID(), groupRole); err != nil {
						return err
					}
				}
			}
			// Only update ExternalID when the incoming member provides one;
			// otherwise preserve the ID already set by the user provisioner.
			if m.ExternalID != "" {
				if err := ws.Members().SetUserExternalID(targetUser.ID(), m.ExternalID); err != nil {
					return err
				}
			}
			// Use the member's effective role (an owner keeps owner).
			if err := i.updatePermittable(ctx, targetUser.ID(), workspaceID, ws.Members().UserRole(targetUser.ID())); err != nil {
				return err
			}
		}

		// Soft-disable members no longer in the group.
		// Scoped to groupRole so members of other role buckets are never touched.
		// A member is still present if matched by ExternalID or by UserID
		// (wire group members arrive with UserID only, no ExternalID).
		for uid, mem := range ws.Members().Users() {
			if mem.Role != groupRole {
				continue
			}
			if mem.Disabled {
				continue
			}
			if _, ok := incomingUserIDs[uid]; ok {
				continue
			}
			if mem.ExternalID == "" {
				continue
			}
			if _, ok := incomingExtIDs[mem.ExternalID]; ok {
				continue
			}
			if ws.Members().IsOnlyOwner(uid) {
				continue
			}
			if err := ws.Members().SetUserDisabled(uid, true); err != nil {
				return err
			}
			if err := i.removePermittable(ctx, workspaceID, uid); err != nil {
				return err
			}
		}

		return i.repos.Workspace.Save(ctx, ws)
	})
}

func (i *Scim) UpdateScimConfig(ctx context.Context, workspaceID workspace.ID, enabled bool, groupRoleMapping map[string]role.RoleType, operator *workspace.Operator) (*workspace.ScimConfig, error) {
	if !operator.IsUserSelf() {
		return nil, interfaces.ErrInvalidOperator
	}
	return Run1(ctx, operator, i.repos, Usecase().Transaction().WithMaintainableWorkspaces(workspaceID), func(ctx context.Context) (*workspace.ScimConfig, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return nil, err
		}

		for grp, r := range groupRoleMapping {
			if !r.Valid() || r == role.RoleSelf {
				return nil, fmt.Errorf("%w: invalid role %q for group %q", interfaces.ErrOperationDenied, r, grp)
			}
			// Only workspace owners may configure a group→owner mapping.
			// Maintainers are allowed to manage SCIM but must not be able to
			// escalate themselves or others to owner via SCIM group sync.
			if r == role.RoleOwner && !operator.IsOwningWorkspace(workspaceID) {
				return nil, fmt.Errorf("%w: only workspace owners may map a group to the owner role", interfaces.ErrOperationDenied)
			}
		}

		// See GenerateScimToken: only a platform admin makes SCIM available.
		cfg := ws.ScimConfig()
		if cfg == nil {
			return nil, interfaces.ErrSCIMNotEnabled
		}
		cfg.SetEnabled(enabled)
		cfg.SetGroupRoleMapping(groupRoleMapping)
		ws.SetScimConfig(cfg)

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return nil, err
		}

		result := ws.ScimConfig()
		if result != nil && result.TokenHash() != "" {
			result.SetTokenHash("***")
		}
		return result, nil
	})
}

// GetWorkspaceScimState returns whether SCIM has been activated for the workspace
// by a platform admin (i.e. a ScimConfig record exists).
// Requires platform-level maintainer or owner role.
func (i *Scim) GetWorkspaceScimState(ctx context.Context, workspaceID workspace.ID, operator *workspace.Operator) (bool, error) {
	return Run1(ctx, operator, i.repos, Usecase(), func(ctx context.Context) (bool, error) {
		if err := i.checkMaintainerPermission(ctx, operator); err != nil {
			return false, err
		}

		ws, err := i.repos.Workspace.FindByID(ctx, workspaceID)
		if err != nil {
			return false, err
		}
		return ws.ScimAvailable(), nil
	})
}

// SetWorkspaceScimAvailable enables or disables SCIM availability for a workspace.
// When enabling, a ScimConfig is created if one does not yet exist.
// When disabling, the ScimConfig is cleared, revoking any issued token.
// Requires platform-level maintainer or owner role.
func (i *Scim) SetWorkspaceScimAvailable(ctx context.Context, workspaceID workspace.ID, enabled bool, operator *workspace.Operator) (bool, error) {
	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (bool, error) {
		if err := i.checkMaintainerPermission(ctx, operator); err != nil {
			return false, err
		}

		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return false, err
		}

		if enabled {
			if ws.ScimConfig() == nil {
				ws.SetScimConfig(workspace.NewScimConfig())
			}
		} else {
			ws.SetScimConfig(nil)
		}

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return false, err
		}
		return ws.ScimAvailable(), nil
	})
}

// checkMaintainerPermission gates admin SCIM operations to platform-level
// maintainer/owner principals, mirroring the same check used by User.Deactivate.
func (i *Scim) checkMaintainerPermission(ctx context.Context, operator *workspace.Operator) error {
	if !operator.IsUserSelf() {
		return interfaces.ErrPermissionDenied
	}

	if i.cerbos != nil {
		result, err := i.cerbos.CheckPermission(ctx, *operator.User, interfaces.CheckPermissionParam{
			Service:  rbac.ServiceName,
			Resource: rbac.ResourceWorkspace,
			Action:   rbac.ActionManage,
		})
		if err != nil {
			return err
		}
		if result != nil {
			if !result.Allowed {
				return interfaces.ErrPermissionDenied
			}
			return nil
		}
	}

	p, err := i.repos.Permittable.FindByUserID(ctx, *operator.User)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return err
	}
	if p == nil {
		return interfaces.ErrPermissionDenied
	}
	for _, rid := range p.RoleIDs() {
		r, err := i.roleRepo.FindByID(ctx, rid)
		if err != nil {
			continue
		}
		if r.Name() == role.RoleMaintainer.String() || r.Name() == role.RoleOwner.String() {
			return nil
		}
	}
	return interfaces.ErrPermissionDenied
}
