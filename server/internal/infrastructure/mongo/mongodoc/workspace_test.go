package mongodoc

import (
	"maps"
	"testing"

	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceDocument_RoundTrip_ScimConfigAndExternalID(t *testing.T) {
	uid := id.NewUserID()

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	cfg.SetTokenHash("bcrypt-hash")
	cfg.SetGroupRoleMapping(map[string]role.RoleType{"admins": role.RoleOwner})

	ws, err := workspace.New().NewID().Name("team").Alias("team").Email("t@example.com").
		Members(map[id.UserID]workspace.Member{
			uid: {Role: role.RoleOwner, InvitedBy: uid, ExternalID: "ext-456"},
		}).
		ScimConfig(cfg).
		Build()
	require.NoError(t, err)

	doc, _ := NewWorkspace(ws)

	// ScimConfig persisted
	require.NotNil(t, doc.ScimConfig)
	assert.True(t, doc.ScimConfig.Enabled)
	assert.Equal(t, "bcrypt-hash", doc.ScimConfig.TokenHash)
	assert.Equal(t, map[string]string{"admins": string(role.RoleOwner)}, doc.ScimConfig.GroupRoleMapping)

	// ExternalID persisted on member sub-doc
	require.Contains(t, doc.Members, uid.String())
	assert.Equal(t, "ext-456", doc.Members[uid.String()].ExternalID)

	// Hydrate back to domain
	got, err := doc.Model()
	require.NoError(t, err)

	gotCfg := got.ScimConfig()
	require.NotNil(t, gotCfg)
	assert.True(t, gotCfg.Enabled())
	assert.Equal(t, "bcrypt-hash", gotCfg.TokenHash())
	assert.Equal(t, map[string]role.RoleType{"admins": role.RoleOwner}, gotCfg.GroupRoleMapping())

	assert.Equal(t, "ext-456", got.Members().Users()[uid].ExternalID)
}

func TestWorkspaceDocument_RoundTrip_ClearScimConfig(t *testing.T) {
	uid := id.NewUserID()

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	cfg.SetTokenHash("old-hash")

	ws, err := workspace.New().NewID().Name("team").Alias("team").Email("t@example.com").
		Members(map[id.UserID]workspace.Member{
			uid: {Role: role.RoleOwner, InvitedBy: uid},
		}).
		ScimConfig(cfg).
		Build()
	require.NoError(t, err)

	// Clear the SCIM config
	ws.SetScimConfig(nil)

	doc, _ := NewWorkspace(ws)
	assert.Nil(t, doc.ScimConfig)

	got, err := doc.Model()
	require.NoError(t, err)
	assert.Nil(t, got.ScimConfig())
}

func TestWorkspaceDocument_Invitations(t *testing.T) {
	owner, u := id.NewUserID(), id.NewUserID()
	inv := id.NewInvitationID()
	ws := workspace.New().NewID().Name("team").
		Members(map[id.UserID]workspace.Member{owner: {Role: role.RoleOwner, InvitedBy: owner}}).
		MustBuild()
	added, err := ws.AddMemberByInvitation(u, workspace.Member{Role: role.RoleWriter, InvitedBy: owner}, inv)
	require.NoError(t, err)
	require.True(t, added)

	doc, _ := NewWorkspace(ws)
	assert.Equal(t, []string{inv.String()}, doc.ConsumedInvitations)
	assert.Equal(t, inv.String(), doc.Members[u.String()].InvitationID)
	assert.Empty(t, doc.Members[owner.String()].InvitationID)

	withoutID := maps.Clone(doc.Members)
	m := withoutID[u.String()]
	m.InvitationID = ""
	withoutID[u.String()] = m
	want, err := ComputeWorkspaceMembersHash(withoutID, doc.Integrations)
	require.NoError(t, err)
	assert.Equal(t, want, doc.MembersHash, "the invitation ID does not change the members hash")

	got, err := doc.Model()
	require.NoError(t, err)
	assert.Equal(t, workspace.InvitationIDList{inv}, got.ConsumedInvitations())
	assert.Equal(t, inv, got.Members().User(u).InvitationID)
	assert.True(t, got.Members().User(owner).InvitationID.IsNil())

	empty, _ := NewWorkspace(workspace.New().NewID().MustBuild())
	assert.Empty(t, empty.ConsumedInvitations)
}
