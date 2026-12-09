package gqlmodel

import (
	"context"

	"github.com/hasura/go-graphql-client"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient/gqlerror"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
)

type Workspace struct {
	ID       graphql.ID        `json:"id" graphql:"id"`
	Name     graphql.String    `json:"name" graphql:"name"`
	Alias    graphql.String    `json:"alias" graphql:"alias"`
	Members  []WorkspaceMember `graphql:"members"`
	Metadata WorkspaceMetadata `json:"metadata" graphql:"metadata"`
	Personal bool              `json:"personal" graphql:"personal"`
}

func ToWorkspace(ctx context.Context, w Workspace) (*workspace.Workspace, error) {
	id, err := workspace.IDFrom(string(w.ID))
	if err != nil {
		applog.Error(ctx, "[ToWorkspace] failed to convert workspace id", applog.WorkspaceID(w.ID))
		return nil, gqlerror.ReturnAccountsError(ctx, err)
	}

	members := make(map[workspace.UserID]workspace.Member)
	integrations := make(map[workspace.IntegrationID]workspace.Member)
	for _, m := range w.Members {
		switch m.Typename {
		case "WorkspaceIntegrationMember":
			integrationID, err := workspace.IntegrationIDFrom(string(m.IntegrationMember.IntegrationID))
			if err != nil {
				applog.Error(ctx, "[ToWorkspace] failed to convert integration id", applog.IntegrationID(m.IntegrationMember.IntegrationID))
				return nil, gqlerror.ReturnAccountsError(ctx, err)
			}
			var invitedBy workspace.UserID
			if m.IntegrationMember.InvitedByID != "" {
				invitedBy, err = workspace.UserIDFrom(string(m.IntegrationMember.InvitedByID))
				if err != nil {
					applog.Error(ctx, "[ToWorkspace] failed to convert inviter id", applog.UserID(m.IntegrationMember.InvitedByID))
					return nil, gqlerror.ReturnAccountsError(ctx, err)
				}
			}
			integrations[integrationID] = workspace.Member{
				Role:      role.RoleType(m.IntegrationMember.Role),
				Disabled:  !bool(m.IntegrationMember.Active),
				InvitedBy: invitedBy,
			}
		default:
			userID, err := workspace.UserIDFrom(string(m.UserMember.UserID))
			if err != nil {
				applog.Error(ctx, "[ToWorkspace] failed to convert user id", applog.UserID(m.UserMember.UserID))
				return nil, gqlerror.ReturnAccountsError(ctx, err)
			}
			members[userID] = workspace.Member{
				Role: role.RoleType(m.UserMember.Role),
			}
		}
	}

	return workspace.New().
		ID(id).
		Name(string(w.Name)).
		Alias(string(w.Alias)).
		Metadata(workspace.MetadataFrom(
			string(w.Metadata.Description),
			string(w.Metadata.Website),
			string(w.Metadata.Location),
			string(w.Metadata.BillingEmail),
			string(w.Metadata.PhotoURL),
		)).
		Members(members).
		Integrations(integrations).
		Personal(w.Personal).
		MustBuild(), nil
}

func ToWorkspaces(ctx context.Context, gqlWorkspaces []Workspace) workspace.List {
	workspaces := make(workspace.List, 0, len(gqlWorkspaces))
	for _, w := range gqlWorkspaces {
		if ws, err := ToWorkspace(ctx, w); err != nil {
			applog.Error(ctx, "failed to convert workspace", applog.Err(err))
			continue
		} else if ws != nil {
			workspaces = append(workspaces, ws)
		}
	}
	return workspaces
}
