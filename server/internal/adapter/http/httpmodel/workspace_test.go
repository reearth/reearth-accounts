package httpmodel

import (
	"testing"
	"time"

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

	got := NewWorkspaceResponse(t.Context(), unusedPhotos(t), w, map[user.ID]*user.User{owner: ownerUser}, MemberUsers{}, EmailViewer{})
	require.NotNil(t, got)
	assert.ElementsMatch(t, []WorkspaceMemberResponse{
		{UserID: owner.String(), Role: "owner"},
		{IntegrationID: integration.String(), Role: "reader"},
	}, got.Members)
}

func TestNewWorkspaceResponse_JoinedAtFollowsWorkspaceVisibility(t *testing.T) {
	joined := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	alice := user.New().NewID().Name("alice").Email("alice@example.com").Workspace(workspace.NewID()).MustBuild()
	bob := user.New().NewID().Name("bob").Email("bob@example.com").Workspace(workspace.NewID()).MustBuild()
	stranger := user.New().NewID().Name("eve").Email("eve@example.com").Workspace(workspace.NewID()).MustBuild()
	w := workspace.New().NewID().Name("team").Alias("team").
		Members(map[user.ID]workspace.Member{
			alice.ID(): {Role: role.RoleOwner, InvitedBy: alice.ID(), JoinedAt: joined},
			bob.ID():   {Role: role.RoleReader, InvitedBy: alice.ID(), JoinedAt: joined},
		}).
		MustBuild()
	users := map[user.ID]*user.User{alice.ID(): alice, bob.ID(): bob}
	viaClient := &workspace.Operator{User: lo.ToPtr(bob.ID()), Client: &workspace.Client{ID: "veda", Name: "veda"}}

	joinedAtOf := func(viewer EmailViewer) map[string]bool {
		got := NewWorkspaceResponse(t.Context(), unusedPhotos(t), w, users, MemberUsers{}, viewer)
		out := map[string]bool{}
		for _, m := range got.Members {
			out[m.UserID] = m.JoinedAt != nil
		}
		return out
	}

	assert.Equal(t, map[string]bool{alice.ID().String(): true, bob.ID().String(): true},
		joinedAtOf(ViewerOf(bob, &workspace.Operator{User: lo.ToPtr(bob.ID())})), "a member sees every member's")
	assert.Equal(t, map[string]bool{alice.ID().String(): false, bob.ID().String(): true},
		joinedAtOf(ViewerOf(bob, viaClient)), "a client acting for a member sees only that member's")
	assert.Equal(t, map[string]bool{alice.ID().String(): false, bob.ID().String(): false},
		joinedAtOf(ViewerOf(stranger, &workspace.Operator{User: lo.ToPtr(stranger.ID())})), "a non-member sees none")
}
