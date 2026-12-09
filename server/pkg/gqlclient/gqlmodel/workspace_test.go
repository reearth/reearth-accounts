package gqlmodel_test

import (
	"context"
	"testing"

	"github.com/hasura/go-graphql-client"

	"github.com/reearth/reearth-accounts/server/pkg/gqlclient/gqlmodel"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToWorkspace_MembersOfBothKinds(t *testing.T) {
	ctx := context.Background()
	userID := workspace.NewUserID()
	inviterID := workspace.NewUserID()
	integrationID := workspace.NewIntegrationID()
	inactiveID := workspace.NewIntegrationID()

	ws, err := gqlmodel.ToWorkspace(ctx, gqlmodel.Workspace{
		ID:   "01j9x0yy00000000000000001a",
		Name: "ws",
		Members: []gqlmodel.WorkspaceMember{
			{Typename: "WorkspaceUserMember", UserMember: gqlmodel.WorkspaceUserMember{UserID: graphql.ID(userID.String()), Role: "owner"}},
			{Typename: "WorkspaceIntegrationMember", IntegrationMember: gqlmodel.WorkspaceIntegrationMember{IntegrationID: graphql.ID(integrationID.String()), Role: "writer", Active: true, InvitedByID: graphql.ID(inviterID.String())}},
			{Typename: "WorkspaceIntegrationMember", IntegrationMember: gqlmodel.WorkspaceIntegrationMember{IntegrationID: graphql.ID(inactiveID.String()), Role: "reader", Active: false}},
		},
	})
	require.NoError(t, err)

	assert.Equal(t, []workspace.UserID{userID}, ws.Members().UserIDs())
	assert.Equal(t, role.RoleOwner, ws.Members().UserRole(userID))
	assert.Equal(t, role.RoleWriter, ws.Members().IntegrationRole(integrationID))
	assert.Equal(t, inviterID, ws.Members().Integration(integrationID).InvitedBy)
	assert.False(t, ws.Members().Integration(integrationID).Disabled)
	assert.True(t, ws.Members().Integration(inactiveID).Disabled)
	assert.True(t, ws.Members().Integration(inactiveID).InvitedBy.IsNil())
}

func TestToWorkspaces_KeepsWorkspaceWithIntegrationMember(t *testing.T) {
	ctx := context.Background()
	list := gqlmodel.ToWorkspaces(ctx, []gqlmodel.Workspace{{
		ID: "01j9x0yy00000000000000001a",
		Members: []gqlmodel.WorkspaceMember{
			{Typename: "WorkspaceUserMember", UserMember: gqlmodel.WorkspaceUserMember{UserID: graphql.ID(workspace.NewUserID().String()), Role: "owner"}},
			{Typename: "WorkspaceIntegrationMember", IntegrationMember: gqlmodel.WorkspaceIntegrationMember{IntegrationID: graphql.ID(workspace.NewIntegrationID().String()), Role: "reader", Active: true, InvitedByID: graphql.ID(workspace.NewUserID().String())}},
		},
	}})
	assert.Len(t, list, 1)
}
