package httpmodel

import (
	"context"
	"slices"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewWorkspaceResponse_DropsMissingUsers(t *testing.T) {
	ownerUser := user.New().NewID().Name("owner").Email("owner@example.com").Workspace(workspace.NewID()).MustBuild()
	owner, ghost := ownerUser.ID(), user.NewID()
	integration := workspace.NewIntegrationID()
	w := workspace.New().NewID().Name("team").Alias("team").
		Members(map[user.ID]workspace.Member{
			owner: {Role: role.RoleOwner, InvitedBy: owner},
			ghost: {Role: role.RoleWriter, InvitedBy: owner},
		}).
		Integrations(map[workspace.IntegrationID]workspace.Member{
			integration: {Role: role.RoleReader, InvitedBy: owner},
		}).
		MustBuild()

	ctx := adapter.AttachOperator(t.Context(), &workspace.Operator{ReadableWorkspaces: workspace.IDList{w.ID()}})
	got := NewWorkspaceResponse(ctx, unusedPhotos(t), w, map[user.ID]*user.User{owner: ownerUser}, MemberUsers{}, EmailViewer{})
	require.NotNil(t, got)
	assert.ElementsMatch(t, []WorkspaceMemberResponse{
		{UserID: owner.String(), Role: "owner"},
		{IntegrationID: integration.String(), Role: "reader", Active: lo.ToPtr(true), InvitedByID: owner.String()},
	}, got.Members)
}

func TestNewWorkspaceResponse_IntegrationMembers(t *testing.T) {
	owner := user.NewID()
	i1, i2, i3 := workspace.NewIntegrationID(), workspace.NewIntegrationID(), workspace.NewIntegrationID()
	w := workspace.New().NewID().Name("team").Alias("team").
		Members(map[user.ID]workspace.Member{owner: {Role: role.RoleOwner, InvitedBy: owner}}).
		Integrations(map[workspace.IntegrationID]workspace.Member{
			i3: {Role: role.RoleReader, InvitedBy: owner},
			i1: {Role: role.RoleWriter, InvitedBy: owner, Disabled: true},
			i2: {Role: role.RoleOwner, InvitedBy: owner},
		}).
		MustBuild()
	integrationIDs := func(ctx context.Context, viewer EmailViewer) []string {
		got := NewWorkspaceResponse(ctx, unusedPhotos(t), w, nil, MemberUsers{}, viewer)
		require.NotNil(t, got)
		var ids []string
		for _, m := range got.Members {
			if m.IntegrationID != "" {
				ids = append(ids, m.IntegrationID)
			}
		}
		return ids
	}
	sorted := []string{i1.String(), i2.String(), i3.String()}
	slices.Sort(sorted)

	t.Run("a caller who can read the workspace sees them, sorted by ID", func(t *testing.T) {
		ctx := adapter.AttachOperator(t.Context(), &workspace.Operator{ReadableWorkspaces: workspace.IDList{w.ID()}})
		for range 5 {
			assert.Equal(t, sorted, integrationIDs(ctx, EmailViewer{}))
		}
	})

	t.Run("a caller who cannot read the workspace sees none", func(t *testing.T) {
		ctx := adapter.AttachOperator(t.Context(), &workspace.Operator{ReadableWorkspaces: workspace.IDList{workspace.NewID()}})
		assert.Empty(t, integrationIDs(ctx, EmailViewer{}))
		assert.Empty(t, integrationIDs(t.Context(), EmailViewer{}))
	})

	t.Run("a route that limits who gets the record sees them", func(t *testing.T) {
		assert.Equal(t, sorted, integrationIDs(t.Context(), UnrestrictedViewer()))
	})
}
