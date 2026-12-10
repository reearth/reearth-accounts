package workspace

import (
	"context"

	"github.com/reearth/reearth-accounts/server/pkg/gqlclient/gqlerror"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
)

// IntegrationWorkspace is a workspace the acting integration belongs to, with
// its role there.
type IntegrationWorkspace struct {
	ID       workspace.ID
	Name     string
	Alias    string
	Personal bool
	Role     role.RoleType
}

// LeaveAllWorkspacesResult lists the workspaces the acting integration left
// and those it could not leave. Calling again removes only what is left.
type LeaveAllWorkspacesResult struct {
	Removed workspace.IDList
	Failed  workspace.IDList
}

type actingIntegrationQuery struct {
	ActingIntegration struct {
		Workspaces []struct {
			Role      string `graphql:"role"`
			Workspace struct {
				ID       string `graphql:"id"`
				Name     string `graphql:"name"`
				Alias    string `graphql:"alias"`
				Personal bool   `graphql:"personal"`
			} `graphql:"workspace"`
		} `graphql:"workspaces"`
	} `graphql:"actingIntegration"`
}

type leaveAllWorkspacesMutation struct {
	LeaveAllWorkspaces struct {
		RemovedWorkspaceIDs []string `graphql:"removedWorkspaceIds"`
		FailedWorkspaceIDs  []string `graphql:"failedWorkspaceIds"`
	} `graphql:"leaveAllWorkspaces"`
}

// ActingIntegrationWorkspaces lists the workspaces of the integration the
// request acts for. The server takes the integration from the client token's
// act-as subject, so there is no ID to pass.
func (r *workspaceRepo) ActingIntegrationWorkspaces(ctx context.Context) ([]IntegrationWorkspace, error) {
	var q actingIntegrationQuery
	if err := r.client.Query(ctx, &q, nil); err != nil {
		return nil, gqlerror.ReturnAccountsError(ctx, err)
	}
	res := make([]IntegrationWorkspace, 0, len(q.ActingIntegration.Workspaces))
	for _, m := range q.ActingIntegration.Workspaces {
		wid, err := workspace.IDFrom(m.Workspace.ID)
		if err != nil {
			return nil, err
		}
		rt, err := role.RoleFrom(m.Role)
		if err != nil {
			return nil, err
		}
		res = append(res, IntegrationWorkspace{
			ID:       wid,
			Name:     m.Workspace.Name,
			Alias:    m.Workspace.Alias,
			Personal: m.Workspace.Personal,
			Role:     rt,
		})
	}
	return res, nil
}

// LeaveAllWorkspaces removes the acting integration from every workspace it
// belongs to. A workspace in Failed was not left; a retry is safe.
func (r *workspaceRepo) LeaveAllWorkspaces(ctx context.Context) (LeaveAllWorkspacesResult, error) {
	var m leaveAllWorkspacesMutation
	if err := r.client.Mutate(ctx, &m, nil); err != nil {
		return LeaveAllWorkspacesResult{}, gqlerror.ReturnAccountsError(ctx, err)
	}
	removed, err := id.WorkspaceIDListFrom(m.LeaveAllWorkspaces.RemovedWorkspaceIDs)
	if err != nil {
		return LeaveAllWorkspacesResult{}, err
	}
	failed, err := id.WorkspaceIDListFrom(m.LeaveAllWorkspaces.FailedWorkspaceIDs)
	if err != nil {
		return LeaveAllWorkspacesResult{}, err
	}
	return LeaveAllWorkspacesResult{Removed: removed, Failed: failed}, nil
}
