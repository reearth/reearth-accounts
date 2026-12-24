package interactor

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/rbac"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/membership"
	"github.com/reearth/reearth-accounts/server/pkg/pagination"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/util"
	"github.com/samber/lo"
)

// maxFetchWorkspaceIDs caps a single Fetch-by-IDs call, matching the admin
// API's existing per-request ID limit (internal/admin/.../handler_list.go).
const maxFetchWorkspaceIDs = 100

// maxFindByIntegrationIDs caps a single FindByIntegrations call, like
// maxFetchWorkspaceIDs.
const maxFindByIntegrationIDs = 100

type WorkspaceMemberCountEnforcer func(context.Context, *workspace.Workspace, user.List, *workspace.Operator) error

type Workspace struct {
	repos              *repo.Container
	enforceMemberCount WorkspaceMemberCountEnforcer
	userquery          interfaces.UserQuery
	permittableRepo    permittable.Repo
	roleRepo           role.Repo
	// TODO: we need to generate policy for accounts
	// after that we need to check permission on each function
	cerbos interfaces.Cerbos
}

func NewWorkspace(r *repo.Container, enforceMemberCount WorkspaceMemberCountEnforcer, cerbos interfaces.Cerbos) interfaces.Workspace {
	return &Workspace{
		repos:              r,
		enforceMemberCount: enforceMemberCount,
		userquery:          NewUserQuery(r.User, r.Users...),
		permittableRepo:    r.Permittable,
		roleRepo:           r.Role,
		cerbos:             cerbos,
	}
}

// Fetch returns workspaces by IDs without operator-based filtering.
// This method returns repository results as-is and does not itself enforce
// authentication, authorization, or field-level data minimization.
// This is intentional: trusted internal callers may invoke Fetch with a nil or
// unauthenticated operator context when resolving workspace metadata, so this
// layer must not require operator-based filtering. Any unauthenticated usage
// must ensure that only the intended workspace fields are exposed by a higher layer.
func (i *Workspace) Fetch(ctx context.Context, ids workspace.IDList, operator *workspace.Operator) (workspace.List, error) {
	if len(ids) > maxFetchWorkspaceIDs {
		return nil, interfaces.ErrTooManyWorkspaceIDs
	}
	ws, err := i.repos.Workspace.FindByIDs(ctx, ids)
	if err != nil || !operator.ViaClient() {
		return ws, err
	}
	return lo.Filter(ws, func(w *workspace.Workspace, _ int) bool {
		return w != nil && operator.IsReadableWorkspace(w.ID())
	}), nil
}

func (i *Workspace) FetchByID(ctx context.Context, id workspace.ID, operator *workspace.Operator) (*workspace.Workspace, error) {
	ws, err := i.repos.Workspace.FindByID(ctx, id)
	return scopeToClientSubject(operator, ws, err)
}

func (i *Workspace) FetchByName(ctx context.Context, name string, operator *workspace.Operator) (*workspace.Workspace, error) {
	ws, err := i.repos.Workspace.FindByName(ctx, name)
	return scopeToClientSubject(operator, ws, err)
}

func (i *Workspace) FetchByAlias(ctx context.Context, alias string, operator *workspace.Operator) (*workspace.Workspace, error) {
	ws, err := i.repos.Workspace.FindByAlias(ctx, alias)
	return scopeToClientSubject(operator, ws, err)
}

func (i *Workspace) FindByIntegrations(ctx context.Context, ids workspace.IntegrationIDList, operator *workspace.Operator) (workspace.List, error) {
	// Repeated IDs ask for nothing more, so they don't count toward the cap.
	ids = lo.Uniq(ids)
	if len(ids) > maxFindByIntegrationIDs {
		return nil, interfaces.ErrTooManyIntegrationIDs
	}
	if len(ids) == 0 {
		return nil, nil
	}
	res, err := i.repos.Workspace.FindByIntegrations(ctx, ids)
	if err != nil {
		return nil, err
	}
	// Soft-deleted workspaces are dropped here: the repos return them.
	res = lo.Filter(res, func(w *workspace.Workspace, _ int) bool {
		return w != nil && !w.IsDeleted()
	})
	return filterWorkspaces(res, operator, nil, true, true)
}

func (i *Workspace) FindByUser(ctx context.Context, id workspace.UserID, operator *workspace.Operator) (workspace.List, error) {
	if err := refuseAnotherUser(operator, id); err != nil {
		return nil, err
	}
	res, err := i.repos.Workspace.FindByUser(ctx, id)
	return filterWorkspaces(res, operator, err, true, true)
}

func (i *Workspace) FetchByUserWithPagination(ctx context.Context, userID workspace.UserID, input interfaces.FetchByUserWithPaginationParam, operator *workspace.Operator) (interfaces.FetchByUserWithPaginationResult, error) {
	p := pagination.ToPagination(input.Page, input.Size)
	// Only a user's own list needs no filtering, so only it pages in the repository.
	ownList := operator.IsUserSelf() && *operator.User == userID
	if !ownList {
		ws, err := i.FindByUser(ctx, userID, operator)
		if err != nil {
			return interfaces.FetchByUserWithPaginationResult{}, err
		}
		// The repository returns this list in no fixed order, and pages must not overlap.
		slices.SortFunc(ws, func(a, b *workspace.Workspace) int {
			return strings.Compare(a.ID().String(), b.ID().String())
		})
		start, end := pageBounds(p.Offset.Offset, p.Offset.Limit, len(ws))
		return interfaces.FetchByUserWithPaginationResult{
			Workspaces: ws[start:end],
			TotalCount: len(ws),
		}, nil
	}

	workspaces, pageInfo, err := i.repos.Workspace.FindByUserWithPagination(ctx, userID, p)
	if err != nil {
		return interfaces.FetchByUserWithPaginationResult{}, err
	}

	return interfaces.FetchByUserWithPaginationResult{
		Workspaces: workspace.List(workspaces),
		TotalCount: int(pageInfo.TotalCount),
	}, nil
}

// pageBounds clamps an offset page to [0, n]; a huge page number can overflow
// the offset ToPagination computes.
func pageBounds(offset, limit int64, n int) (int, int) {
	if offset < 0 || offset >= int64(n) || limit <= 0 {
		return n, n
	}
	return int(offset), int(min(offset+limit, int64(n)))
}

// refuseAnotherUser keeps a client acting for a user to that user's own
// workspace list (ADR-0002 decision 6). A user's own token may still ask about
// another user, filtered to the workspaces it can read.
func refuseAnotherUser(operator *workspace.Operator, uid workspace.UserID) error {
	if operator.ViaClient() && operator.User != nil && *operator.User != uid {
		return interfaces.ErrPermissionDenied
	}
	return nil
}

// scopeToClientSubject hides a workspace from a client call whose subject is
// not a member of it (ADR-0002 decisions 5 and 6). A user's own lookups stay
// unscoped.
func scopeToClientSubject(operator *workspace.Operator, ws *workspace.Workspace, err error) (*workspace.Workspace, error) {
	if err != nil || !operator.ViaClient() {
		return ws, err
	}
	if ws == nil || !operator.IsReadableWorkspace(ws.ID()) {
		return nil, rerror.ErrNotFound
	}
	return ws, nil
}

// FindAll lists workspaces across all tenants, unfiltered by any operator's
// readable-workspace set. Restricted to the owner role (see
// checkMaintainerPermission) since it exposes every workspace across every tenant.
func (i *Workspace) FindAll(ctx context.Context, input interfaces.FindAllWorkspacesParam, operator *workspace.Operator) (interfaces.FindAllWorkspacesResult, error) {
	if !operator.IsUserSelf() {
		return interfaces.FindAllWorkspacesResult{}, interfaces.ErrInvalidOperator
	}
	if err := i.checkMaintainerPermission(ctx, operator, rbac.ActionManage); err != nil {
		return interfaces.FindAllWorkspacesResult{}, err
	}

	status := input.Status
	if status == "" {
		status = workspace.StatusActive
	}
	workspaces, pageInfo, err := i.repos.Workspace.FindAll(ctx, input.Keyword, nil, status, pagination.ToPagination(input.Page, input.Size), input.ExcludePersonal)
	if err != nil {
		return interfaces.FindAllWorkspacesResult{}, err
	}

	return interfaces.FindAllWorkspacesResult{
		Workspaces: workspaces,
		TotalCount: int(pageInfo.TotalCount),
	}, nil
}

func (i *Workspace) Create(ctx context.Context, alias, name, description string, firstUser workspace.UserID, skipOwnerMembership bool, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelf() {
		return nil, interfaces.ErrInvalidOperator
	}

	if len(strings.TrimSpace(name)) == 0 {
		return nil, user.ErrInvalidName
	}

	if !util.IsSafePathName(alias) {
		return nil, user.ErrInvalidAlias
	}

	firstUsers, err := i.userquery.FetchByID(ctx, []user.ID{firstUser})
	if err != nil {
		return nil, err
	}
	if firstUsers[0] == nil {
		return nil, rerror.ErrNotFound
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		metadata := workspace.NewMetadata()
		metadata.SetDescription(description)

		aliasVal := strings.TrimSpace(alias)
		wid := workspace.NewID()
		if aliasVal == "" {
			aliasVal = "w-" + wid.String()
		}

		ws, wErr := workspace.New().
			ID(wid).
			Alias(aliasVal).
			Name(name).
			Metadata(metadata).
			CreatedAt(lo.ToPtr(time.Now())).
			CreatedBy(operator.User).
			Build()
		if wErr != nil {
			return nil, wErr
		}

		if !skipOwnerMembership {
			if err = ws.Members().Join(firstUsers[0], role.RoleOwner, *operator.User); err != nil {
				return nil, err
			}
		}

		if err = i.repos.Workspace.Create(ctx, ws); err != nil {
			if errors.Is(err, workspace.ErrDuplicateWorkspaceAlias) {
				return nil, interfaces.ErrWorkspaceAliasAlreadyExists
			}
			return nil, err
		}

		if !skipOwnerMembership {
			if err := i.changeMemberRole(ctx, ws, firstUsers[0].ID(), role.RoleOwner); err != nil {
				return nil, err
			}
			operator.AddNewWorkspace(ws.ID())
		}
		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) Update(ctx context.Context, param interfaces.UpdateWorkspaceParam, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, param.ID)
		if err != nil {
			return nil, applog.ErrorWithCallerLogging(ctx, "failed to find workspace", err)
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		if err := i.checkOwnerLikePermission(ctx, ws, operator, rbac.ActionEdit); err != nil {
			return nil, err
		}

		// Update name if provided
		if param.Name != nil {
			name := strings.TrimSpace(*param.Name)
			if len(name) == 0 {
				return nil, user.ErrInvalidName
			}
			ws.Rename(name)
		}

		// Update alias if provided
		if param.Alias != nil {
			aliasVal := strings.TrimSpace(*param.Alias)
			if aliasVal == "" {
				aliasVal = "w-" + param.ID.String()
			}
			if aliasVal != ws.Alias() {
				// When Cerbos is configured, check edit_alias permission separately for finer-grained control.
				// When Cerbos is not configured, alias editing is allowed by the general edit permission (owner-only) check above.
				if i.cerbos != nil && operator.User != nil {
					result, cErr := i.cerbos.CheckPermission(ctx, *operator.User, interfaces.CheckPermissionParam{
						Service:        rbac.ServiceName,
						Resource:       rbac.ResourceWorkspace,
						Action:         rbac.ActionEditAlias,
						WorkspaceAlias: ws.Alias(),
					})
					if cErr != nil {
						return nil, applog.ErrorWithCallerLogging(ctx, "failed to check alias edit permission", cErr)
					}
					if result != nil && !result.Allowed {
						return nil, interfaces.ErrPermissionDenied
					}
				}

				if existing, ferr := i.repos.Workspace.FindByAlias(ctx, aliasVal); ferr == nil && existing != nil && existing.ID() != ws.ID() {
					return nil, interfaces.ErrWorkspaceAliasAlreadyExists
				}
				ws.UpdateAlias(aliasVal)
			}
		}

		// Update metadata fields
		metadata := ws.Metadata()

		if param.Description != nil {
			metadata.SetDescription(*param.Description)
		}
		if param.Website != nil {
			metadata.SetWebsite(*param.Website)
		}

		if param.PhotoURL != nil {
			photoURL, err := photoPath(*param.PhotoURL)
			if err != nil {
				return nil, err
			}
			metadata.SetPhotoURL(photoURL)
		}

		ws.SetMetadata(*metadata)

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, applog.ErrorWithCallerLogging(ctx, "failed to save workspace", err)
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) AddUserMember(ctx context.Context, workspaceID workspace.ID, users map[workspace.UserID]role.RoleType, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelf() {
		return nil, interfaces.ErrInvalidOperator
	}

	keys := slices.Collect(maps.Keys(users))

	ul, err := i.userquery.FetchByID(ctx, keys)
	if err != nil {
		return nil, applog.ErrorWithCallerLogging(ctx, "failed to fetch user", err)
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return nil, applog.ErrorWithCallerLogging(ctx, "failed to fetch workspace", err)
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		grantsOwner := slices.Contains(slices.Collect(maps.Values(users)), role.RoleOwner)
		if err := i.checkMemberPermission(ctx, ws, operator, rbac.ActionAddMember, grantsOwner); err != nil {
			return nil, err
		}

		if i.enforceMemberCount != nil {
			if err := i.enforceMemberCount(ctx, ws, ul, operator); err != nil {
				return nil, applog.ErrorWithCallerLogging(ctx, "failed to enforce member count", err)
			}
		}

		joined := make(map[user.ID]role.RoleType, len(ul))
		for _, m := range ul {
			if m == nil {
				continue
			}

			err = ws.Members().Join(m, users[m.ID()], *operator.User)
			if err != nil {
				return nil, applog.ErrorWithCallerLogging(ctx, "failed to join user to workspace", err)
			}

			joined[m.ID()] = users[m.ID()]
		}

		if err := i.bulkUpdatePermittable(ctx, ws.ID(), joined); err != nil {
			return nil, applog.ErrorWithCallerLogging(ctx, "failed to update permittable", err)
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, applog.ErrorWithCallerLogging(ctx, "failed to save workspace", err)
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) AddIntegrationMember(ctx context.Context, wId workspace.ID, iId workspace.IntegrationID, role role.RoleType, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelf() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction().WithOwnableWorkspaces(wId), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, wId)
		if err != nil {
			return nil, err
		}

		err = ws.Members().AddIntegration(iId, role, *operator.User)
		if err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) RemoveUserMember(ctx context.Context, id workspace.ID, u workspace.UserID, operator *workspace.Operator) (*workspace.Workspace, error) {
	return i.RemoveMultipleUserMembers(ctx, id, workspace.UserIDList{u}, operator)
}

func (i *Workspace) RemoveMultipleUserMembers(ctx context.Context, id workspace.ID, userIds workspace.UserIDList, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	if userIds.Len() == 0 {
		return nil, workspace.ErrNoSpecifiedUsers
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, id)
		if err != nil {
			return nil, err
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		removesOwner := slices.ContainsFunc(userIds, func(uId workspace.UserID) bool {
			return ws.Members().UserRole(uId) == role.RoleOwner
		})
		if err := i.checkMemberPermission(ctx, ws, operator, rbac.ActionDeleteMember, removesOwner); err != nil {
			return nil, err
		}

		for _, uId := range userIds {
			if ws.Members().IsOnlyOwner(uId) {
				return nil, interfaces.ErrOwnerCannotLeaveTheWorkspace
			}

			err := ws.Members().Leave(uId)
			if err != nil {
				return nil, err
			}
		}

		if err := i.bulkRemovePermittable(ctx, id, user.IDList(userIds)); err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) RemoveIntegration(ctx context.Context, wId workspace.ID, iId workspace.IntegrationID, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().WithOwnableWorkspaces(wId).Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, wId)
		if err != nil {
			return nil, err
		}

		err = ws.Members().DeleteIntegration(iId)
		if err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) RemoveIntegrations(ctx context.Context, wId workspace.ID, iIDs workspace.IntegrationIDList, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().WithOwnableWorkspaces(wId).Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, wId)
		if err != nil {
			return nil, err
		}

		err = ws.DeleteIntegrations(iIDs)
		if err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) UpdateUserMember(ctx context.Context, id workspace.ID, u workspace.UserID, newRole role.RoleType, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, id)
		if err != nil {
			return nil, err
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		currentRole := ws.Members().UserRole(u)
		touchesOwner := newRole == role.RoleOwner || currentRole == role.RoleOwner
		if err := i.checkMemberPermission(ctx, ws, operator, rbac.ActionEditMember, touchesOwner); err != nil {
			return nil, err
		}

		if operator.User != nil && u == *operator.User && !currentRole.Includes(newRole) {
			return nil, interfaces.ErrCannotSelfPromote
		}

		if newRole != role.RoleOwner && ws.Members().IsOnlyOwner(u) {
			return nil, interfaces.ErrCannotChangeOwnerRole
		}

		if err := i.changeMemberRole(ctx, ws, u, newRole); err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

// UpdateUserMemberViaService sets a member's role without the self-promotion guard applied in UpdateUserMember
func (i *Workspace) UpdateUserMemberViaService(ctx context.Context, id workspace.ID, u workspace.UserID, newRole role.RoleType, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}
	if newRole == role.RoleOwner {
		return nil, workspace.ErrCannotChangeRoleToOwner
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, id)
		if err != nil {
			return nil, err
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		touchesOwner := ws.Members().UserRole(u) == role.RoleOwner
		if err := i.checkMemberPermission(ctx, ws, operator, rbac.ActionEditMember, touchesOwner); err != nil {
			return nil, err
		}

		if ws.Members().IsOnlyOwner(u) {
			return nil, interfaces.ErrCannotChangeOwnerRole
		}

		if err := i.changeMemberRole(ctx, ws, u, newRole); err != nil {
			return nil, err
		}

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) UpdateIntegration(ctx context.Context, wId workspace.ID, iId workspace.IntegrationID, role role.RoleType, operator *workspace.Operator) (_ *workspace.Workspace, err error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().WithOwnableWorkspaces(wId).Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, wId)
		if err != nil {
			return nil, err
		}

		err = ws.Members().UpdateIntegrationRole(iId, role)
		if err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) Remove(ctx context.Context, id workspace.ID, operator *workspace.Operator) error {
	if !operator.IsUserSelfOrService() {
		return interfaces.ErrInvalidOperator
	}

	return Run0(ctx, operator, i.repos, Usecase().Transaction().WithOwnableWorkspaces(id), func(ctx context.Context) error {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, id)
		if err != nil {
			return err
		}

		if ws.IsPersonal() {
			return workspace.ErrCannotModifyPersonalWorkspace
		}

		userIDs := make(user.IDList, 0, len(ws.Members().Users()))
		for uId := range ws.Members().Users() {
			userIDs = append(userIDs, uId)
		}
		if err := i.bulkRemovePermittable(ctx, id, userIDs); err != nil {
			return err
		}

		err = i.repos.Workspace.Remove(ctx, id)
		if err != nil {
			return err
		}

		return nil
	})
}

// Deactivate soft-deletes a workspace (sets deleted_at) instead of removing it
// outright — members and data are left intact so it can later be Restored.
// Owner-only (see rbac.ActionDeactivate); the same Cerbos-or-ownership check as
// Remove, so a trusted global-owner account (e.g. LINKS-Veda) can deactivate
// workspaces it manages without being a member.
func (i *Workspace) Deactivate(ctx context.Context, id workspace.ID, operator *workspace.Operator) (*workspace.Workspace, error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, id)
		if err != nil {
			return nil, err
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		if err := i.checkOwnerLikePermission(ctx, ws, operator, rbac.ActionEdit); err != nil {
			return nil, err
		}

		ws.Delete()

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return nil, err
		}

		return ws, nil
	})
}

// Restore reverses Deactivate (clears deleted_at). Same permission model as
// Deactivate.
func (i *Workspace) Restore(ctx context.Context, id workspace.ID, operator *workspace.Operator) (*workspace.Workspace, error) {
	if !operator.IsUserSelfOrService() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, id)
		if err != nil {
			return nil, err
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		if err := i.checkOwnerLikePermission(ctx, ws, operator, rbac.ActionEdit); err != nil {
			return nil, err
		}

		ws.Restore()

		if err := i.repos.Workspace.Save(ctx, ws); err != nil {
			return nil, err
		}

		return ws, nil
	})
}

func (i *Workspace) TransferOwnership(ctx context.Context, workspaceID workspace.ID, newOwnerID workspace.UserID, operator *workspace.Operator) (*workspace.Workspace, error) {
	if !operator.IsUserSelf() {
		return nil, interfaces.ErrInvalidOperator
	}

	return Run1(ctx, operator, i.repos, Usecase().Transaction().WithOwnableWorkspaces(workspaceID), func(ctx context.Context) (*workspace.Workspace, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, workspaceID)
		if err != nil {
			return nil, err
		}

		if ws.IsPersonal() {
			return nil, workspace.ErrCannotModifyPersonalWorkspace
		}

		if !ws.Members().HasUser(newOwnerID) {
			return nil, workspace.ErrTargetUserNotInTheWorkspace
		}

		// A self or disabled target would leave no active owner once the caller is demoted.
		target := ws.Members().User(newOwnerID)
		if newOwnerID == *operator.User || target.Disabled || target.Role == role.RoleReader {
			return nil, workspace.ErrCannotChangeRoleToOwner
		}

		if err := i.changeMemberRole(ctx, ws, newOwnerID, role.RoleOwner); err != nil {
			return nil, err
		}

		if err := i.changeMemberRole(ctx, ws, *operator.User, role.RoleMaintainer); err != nil {
			return nil, err
		}

		err = i.repos.Workspace.Save(ctx, ws)
		if err != nil {
			return nil, err
		}

		i.applyDefaultPolicy(ws, operator)
		return ws, nil
	})
}

func (i *Workspace) applyDefaultPolicy(ws *workspace.Workspace, o *workspace.Operator) {
	if ws.Policy() == nil && o.DefaultPolicy != nil {
		ws.SetPolicy(o.DefaultPolicy)
	}
}

func filterWorkspaces(
	workspaces workspace.List,
	operator *workspace.Operator,
	err error,
	omitNil, applyDefaultPolicy bool,
) (workspace.List, error) {
	if err != nil {
		return nil, err
	}

	if operator == nil {
		if omitNil {
			return nil, nil
		}
		return make([]*workspace.Workspace, len(workspaces)), nil
	}

	for i, ws := range workspaces {
		if ws == nil || !operator.IsReadableWorkspace(ws.ID()) {
			workspaces[i] = nil
		}
	}

	if omitNil {
		workspaces = lo.Filter(workspaces, func(t *workspace.Workspace, _ int) bool {
			return t != nil
		})
	}

	if applyDefaultPolicy && operator.DefaultPolicy != nil {
		for _, ws := range workspaces {
			if ws == nil {
				continue
			}
			if ws.Policy() == nil {
				ws.SetPolicy(operator.DefaultPolicy)
			}
		}
	}

	return workspaces, nil
}

// changeMemberRole saves uid's Permittable; the caller saves ws.
func (i *Workspace) changeMemberRole(ctx context.Context, ws *workspace.Workspace, uid user.ID, roleName role.RoleType) error {
	r, err := i.roleRepo.FindByName(ctx, string(roleName))
	if err != nil {
		return err
	}
	p, err := i.permittableRepo.FindByUserID(ctx, uid)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return err
	}
	if p == nil {
		if p, err = permittable.NewForUser(uid); err != nil {
			return err
		}
	}
	if err := membership.ChangeMemberRole(ws, p, uid, r); err != nil {
		return err
	}
	return i.permittableRepo.Save(ctx, *p)
}

func (i *Workspace) bulkRemovePermittable(ctx context.Context, workspaceID workspace.ID, userIDs user.IDList) error {
	if len(userIDs) == 0 {
		return nil
	}

	existing, err := i.permittableRepo.FindByUserIDs(ctx, userIDs)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return applog.ErrorWithCallerLogging(ctx, "failed to fetch permittables", err)
	}

	toSave := make(permittable.List, 0, len(existing))
	for _, p := range existing {
		before := p.UpdatedAt()
		p.RemoveWorkspaceRole(workspaceID)
		if p.UpdatedAt() != before {
			toSave = append(toSave, p)
		}
	}

	if len(toSave) == 0 {
		return nil
	}

	return i.permittableRepo.SaveMany(ctx, toSave)
}

func (i *Workspace) bulkUpdatePermittable(ctx context.Context, workspaceID workspace.ID, userRoles map[user.ID]role.RoleType) error {
	if len(userRoles) == 0 {
		return nil
	}

	// Deduplicate role lookups: fetch each unique role name once.
	roleIDByName := make(map[role.RoleType]role.ID, len(userRoles))
	for _, roleName := range userRoles {
		if _, seen := roleIDByName[roleName]; seen {
			continue
		}
		r, err := i.roleRepo.FindByName(ctx, string(roleName))
		if err != nil {
			return err
		}
		roleIDByName[roleName] = r.ID()
	}

	// Batch fetch existing permittables for all users in one round-trip.
	userIDs := make(user.IDList, 0, len(userRoles))
	for uid := range userRoles {
		userIDs = append(userIDs, uid)
	}
	existing, err := i.permittableRepo.FindByUserIDs(ctx, userIDs)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return applog.ErrorWithCallerLogging(ctx, "failed to fetch permittables", err)
	}

	permByUserID := make(map[user.ID]*permittable.Permittable, len(existing))
	for _, p := range existing {
		permByUserID[p.UserID()] = p
	}

	// Build updated/new permittables and save them in one round-trip.
	toSave := make(permittable.List, 0, len(userRoles))
	for uid, roleName := range userRoles {
		p, ok := permByUserID[uid]
		if !ok {
			p, err = permittable.NewForUser(uid)
			if err != nil {
				return err
			}
		}
		p.UpdateWorkspaceRole(workspaceID, roleIDByName[roleName])
		toSave = append(toSave, p)
	}

	return i.permittableRepo.SaveMany(ctx, toSave)
}

// checkMemberPermission lets a maintainer manage members, except for changes
// that grant or take away the owner role, which only an owner may make.
func (i *Workspace) checkMemberPermission(ctx context.Context, ws *workspace.Workspace, operator *workspace.Operator, action string, touchesOwner bool) error {
	if touchesOwner {
		// Cerbos also grants the member actions to maintainers, so ask with an owner-only action.
		return i.checkOwnerLikePermission(ctx, ws, operator, rbac.ActionTransferOwnership)
	}
	if operator.IsMaintainingWorkspace(ws.ID()) {
		return nil
	}
	return i.checkOwnerLikePermission(ctx, ws, operator, action)
}

// checkOwnerLikePermission checks the given action via Cerbos (workspace-scoped
// or global role — the latter lets a trusted account such as LINKS-Veda's manage
// workspaces it created without members) or falls back to the operator's real
// ownership when Cerbos isn't configured.
func (i *Workspace) checkOwnerLikePermission(ctx context.Context, ws *workspace.Workspace, operator *workspace.Operator, action string) error {
	// Cerbos principals are users; a service caller is judged by its integration's
	// workspace role alone (ADR-0002 decision 5).
	if i.cerbos != nil && operator.User != nil {
		result, cErr := i.cerbos.CheckPermission(ctx, *operator.User, interfaces.CheckPermissionParam{
			Service:        rbac.ServiceName,
			Resource:       rbac.ResourceWorkspace,
			Action:         action,
			WorkspaceAlias: ws.Alias(),
		})
		if cErr != nil {
			return applog.ErrorWithCallerLogging(ctx, "failed to check permission", cErr)
		}
		if result != nil {
			if !result.Allowed {
				return interfaces.ErrPermissionDenied
			}
			return nil
		}
	}

	if !operator.IsOwningWorkspace(ws.ID()) {
		return interfaces.ErrOperationDenied
	}
	return nil
}

// checkMaintainerPermission gates admin-only, cross-tenant workspace actions
// (currently FindAll) to principals holding the elevated "maintainer" or "owner"
// global role, either via Cerbos or, when Cerbos isn't configured (e.g.
// local/mock-auth dev), by re-checking the operator's own Permittable directly.
// "owner" here is a global Permittable role (LINKS-Veda's admin account), not a
// per-workspace role. Unlike checkOwnerLikePermission, this is not scoped to a
// single workspace, so there is no per-workspace ownership fallback. Mirrors
// User.checkMaintainerPermission.
func (i *Workspace) checkMaintainerPermission(ctx context.Context, operator *workspace.Operator, action string) error {
	if i.cerbos != nil {
		result, err := i.cerbos.CheckPermission(ctx, *operator.User, interfaces.CheckPermissionParam{
			Service:  rbac.ServiceName,
			Resource: rbac.ResourceWorkspace,
			Action:   action,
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

	p, err := i.permittableRepo.FindByUserID(ctx, *operator.User)
	if err != nil && !errors.Is(err, rerror.ErrNotFound) {
		return err
	}
	if p == nil {
		return interfaces.ErrPermissionDenied
	}

	roles, err := i.roleRepo.FindByIDs(ctx, p.RoleIDs())
	if err != nil {
		return err
	}
	for _, r := range roles {
		if r.Name() == role.RoleMaintainer.String() || r.Name() == role.RoleOwner.String() {
			return nil
		}
	}

	return interfaces.ErrPermissionDenied
}

func actingIntegration(operator *workspace.Operator) (workspace.IntegrationID, bool) {
	if !operator.IsService() || !operator.ViaClient() {
		return workspace.IntegrationID{}, false
	}
	return *operator.Integration, true
}

// integrationWorkspaces reads the memberships from the repository, sorted by
// ID, because the operator's role lists were computed when the request started
// and can be stale.
func (i *Workspace) integrationWorkspaces(ctx context.Context, iid workspace.IntegrationID) (workspace.List, error) {
	ws, err := i.repos.Workspace.FindByIntegration(ctx, iid)
	if errors.Is(err, rerror.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ws = slices.Clone(ws)
	slices.SortFunc(ws, func(a, b *workspace.Workspace) int { return a.ID().Compare(b.ID()) })
	return ws, nil
}

func (i *Workspace) ActingIntegrationMemberships(ctx context.Context, operator *workspace.Operator) ([]interfaces.IntegrationMembership, error) {
	iid, ok := actingIntegration(operator)
	if !ok {
		return nil, interfaces.ErrInvalidOperator
	}
	ws, err := i.integrationWorkspaces(ctx, iid)
	if err != nil {
		return nil, err
	}
	res := make([]interfaces.IntegrationMembership, 0, len(ws))
	for _, w := range ws {
		m := w.Members().Integration(iid)
		if m == nil {
			continue
		}
		res = append(res, interfaces.IntegrationMembership{Workspace: w, Role: m.Role})
	}
	return res, nil
}

func (i *Workspace) LeaveAllAsIntegration(ctx context.Context, operator *workspace.Operator) (interfaces.LeaveAllResult, error) {
	iid, ok := actingIntegration(operator)
	if !ok {
		return interfaces.LeaveAllResult{}, interfaces.ErrInvalidOperator
	}
	ws, err := i.integrationWorkspaces(ctx, iid)
	if err != nil {
		return interfaces.LeaveAllResult{}, err
	}

	res := interfaces.LeaveAllResult{Removed: id.WorkspaceIDList{}, Failed: id.WorkspaceIDList{}}
	for n, w := range ws {
		if err := ctx.Err(); err != nil {
			rest := ws[n:].IDs()
			applog.Warn(ctx, "integration stopped leaving its workspaces: request cancelled", applog.IntegrationID(iid), applog.WorkspaceIDs(rest), applog.Err(err))
			res.Failed = append(res.Failed, rest...)
			break
		}
		removed, err := i.leaveAndConfirm(ctx, w.ID(), iid, operator)
		switch {
		case err != nil:
			applog.Error(ctx, "integration failed to leave a workspace", applog.IntegrationID(iid), applog.WorkspaceID(w.ID()), applog.Err(err))
			res.Failed = append(res.Failed, w.ID())
		case removed:
			applog.Info(ctx, "integration left a workspace", applog.IntegrationID(iid), applog.WorkspaceID(w.ID()))
			res.Removed = append(res.Removed, w.ID())
		}
	}
	applog.Info(ctx, "integration left its workspaces", applog.IntegrationID(iid), applog.RemovedCount(len(res.Removed)), applog.FailedCount(len(res.Failed)))
	return res, nil
}

const leaveAttempts = 3

var errStillMember = errors.New("integration is still a member after leaving")

// leaveAndConfirm reads the workspace again after each leave. On MongoDB
// without transactions, a concurrent Save of the same workspace built from an
// earlier read can put the integration back. A Save that lands after the
// confirming read is not caught.
func (i *Workspace) leaveAndConfirm(ctx context.Context, wid workspace.ID, iid workspace.IntegrationID, operator *workspace.Operator) (bool, error) {
	left := false
	for range leaveAttempts {
		removed, err := i.leaveAsIntegration(ctx, wid, iid, operator)
		if err != nil {
			return false, err
		}
		left = left || removed
		if !left {
			return false, nil
		}
		ws, err := i.repos.Workspace.FindByID(ctx, wid)
		if errors.Is(err, rerror.ErrNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if !ws.Members().HasIntegration(iid) {
			return true, nil
		}
	}
	return false, errStillMember
}

// leaveAsIntegration goes through Save rather than a bulk update across
// workspaces: on MongoDB, Save recomputes the stored members hash, which a
// bulk $unset of the integration would leave stale.
func (i *Workspace) leaveAsIntegration(ctx context.Context, wid workspace.ID, iid workspace.IntegrationID, operator *workspace.Operator) (bool, error) {
	return Run1(ctx, operator, i.repos, Usecase().Transaction(), func(ctx context.Context) (bool, error) {
		ws, err := i.repos.Workspace.FindByIDForUpdate(ctx, wid)
		if errors.Is(err, rerror.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !ws.Members().HasIntegration(iid) {
			return false, nil
		}
		if err := ws.Members().DeleteIntegration(iid); err != nil {
			return false, err
		}
		return true, i.repos.Workspace.Save(ctx, ws)
	})
}
