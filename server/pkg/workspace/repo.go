package workspace

import (
	"context"
	"errors"

	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/usecasex"
)

var (
	ErrDuplicateWorkspaceAlias = errors.New("duplicate workspace alias")
	// ErrCursorPaginationUnsupported is returned by FindAll when cursor-based
	// pagination is requested. The admin cross-tenant list is offset-based only.
	ErrCursorPaginationUnsupported = errors.New("cursor pagination is not supported")
	// ErrNotImplemented is returned by a repository method that a given backend
	// does not implement.
	ErrNotImplemented = errors.New("not implemented for this backend")
)

// StatusFilter selects which workspaces FindAll returns based on soft-delete
// state.
type StatusFilter string

const (
	StatusAll     StatusFilter = "all"
	StatusActive  StatusFilter = "active"
	StatusDeleted StatusFilter = "deleted"
)

//go:generate mockgen -source=./repo.go -destination=./mock_workspace.go -package workspace
type Repo interface {
	Filtered(WorkspaceFilter) Repo
	// FindAll lists workspaces across all tenants. keyword filters by name/alias
	// (nil or blank = no keyword filter). personal filters by workspace type:
	// nil returns both, true returns only personal workspaces, false returns only
	// team (non-personal) workspaces.
	FindAll(ctx context.Context, keyword *string, personal *bool, status StatusFilter, pagination *usecasex.Pagination, excludePersonal bool) (List, *usecasex.PageInfo, error)
	FindByID(context.Context, ID) (*Workspace, error)
	// FindByIDForUpdate is FindByID that, on Postgres, also row-locks the
	// workspace until the surrounding transaction ends. It serializes callers
	// that also use it: the second one waits and then reads what the first
	// committed. A writer that reads with FindByID is not blocked and can still
	// save a stale copy over it. Outside a transaction the lock is released
	// immediately. Mongo and memory take no lock: a Mongo transaction already
	// aborts the second writer with a write conflict.
	FindByIDForUpdate(context.Context, ID) (*Workspace, error)
	FindByName(context.Context, string) (*Workspace, error)
	FindByAlias(ctx context.Context, alias string) (*Workspace, error)
	FindByAliases(ctx context.Context, aliases []string) (List, error)
	// FindIDByAlias is FindByAlias for callers that only need the ID; it skips
	// loading members, integrations and SCIM settings.
	FindIDByAlias(ctx context.Context, alias string) (ID, error)
	FindByIDs(context.Context, IDList) (List, error)
	FindByUser(context.Context, user.ID) (List, error)
	FindByUserWithPagination(ctx context.Context, id user.ID, pagination *usecasex.Pagination) (List, *usecasex.PageInfo, error)
	FindByIntegration(context.Context, IntegrationID) (List, error)
	FindByIntegrations(context.Context, IntegrationIDList) (List, error)
	Create(context.Context, *Workspace) error
	Save(context.Context, *Workspace) error
	// AddMemberByInvitation applies Workspace.AddMemberByInvitation to the
	// stored workspace as one conditional update: it adds or leaves only that
	// member and appends inv to the consumed invitations, so two invitees
	// accepting at once both become members. It returns false when inv is
	// already consumed.
	AddMemberByInvitation(ctx context.Context, id ID, u UserID, m Member, inv InvitationID) (bool, error)
	SaveAll(context.Context, List) error
	Remove(context.Context, ID) error
	RemoveAll(context.Context, IDList) error
}
