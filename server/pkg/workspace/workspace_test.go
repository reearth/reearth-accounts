package workspace

import (
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspace_ID(t *testing.T) {
	wid := NewID()
	assert.Equal(t, wid, (&Workspace{id: wid}).ID())
}

func TestWorkspace_Name(t *testing.T) {
	assert.Equal(t, "x", (&Workspace{name: "x"}).Name())
}
func TestWorkspace_Alias(t *testing.T) {
	assert.Equal(t, "x", (&Workspace{alias: "x"}).Alias())
}
func TestWorkspace_Members(t *testing.T) {
	m := NewMembersWith(map[UserID]Member{
		NewUserID(): {Role: role.RoleOwner},
	}, nil, false)
	assert.Equal(t, m, (&Workspace{members: m}).Members())
}

func TestWorkspace_IsPersonal(t *testing.T) {
	m := NewMembersWith(map[UserID]Member{
		NewUserID(): {Role: role.RoleOwner},
	}, nil, true)
	assert.True(t, (&Workspace{members: m}).IsPersonal())
	assert.False(t, (&Workspace{}).IsPersonal())
}

func TestWorkspace_Rename(t *testing.T) {
	w := &Workspace{}
	w.Rename("a")
	assert.Equal(t, "a", w.name)
}

func TestWorkspace_UpdateAlias(t *testing.T) {
	w := &Workspace{}
	w.UpdateAlias("a")
	assert.Equal(t, "a", w.alias)
}

func TestWorkspace_UpdateEmail(t *testing.T) {
	w := &Workspace{}
	w.UpdateEmail("a")
	assert.Equal(t, "a", w.email)
}

func TestWorkspace_Policy(t *testing.T) {
	w := &Workspace{}
	w.SetPolicy(PolicyID("ccc").Ref())
	assert.Equal(t, PolicyID("ccc").Ref(), w.Policy())
}

func TestWorkspace_UpdatedAt(t *testing.T) {
	w := &Workspace{}
	now := time.Now()

	// Test Rename updates timestamp
	w.Rename("newname")
	assert.False(t, w.updatedAt.IsZero())
	assert.True(t, w.updatedAt.After(now) || w.updatedAt.Equal(now))

	// Test UpdateAlias updates timestamp
	prevTime := w.updatedAt
	time.Sleep(time.Millisecond)
	w.UpdateAlias("newalias")
	assert.True(t, w.updatedAt.After(prevTime))

	// Test UpdateEmail updates timestamp
	prevTime = w.updatedAt
	time.Sleep(time.Millisecond)
	w.UpdateEmail("new@example.com")
	assert.True(t, w.updatedAt.After(prevTime))

	// Test SetMetadata updates timestamp
	prevTime = w.updatedAt
	time.Sleep(time.Millisecond)
	w.SetMetadata(NewMetadata())
	assert.True(t, w.updatedAt.After(prevTime))

	// Test SetPolicy updates timestamp
	prevTime = w.updatedAt
	time.Sleep(time.Millisecond)
	w.SetPolicy(PolicyID("test").Ref())
	assert.True(t, w.updatedAt.After(prevTime))
}

func TestWorkspace_UpdatedAt_Getter(t *testing.T) {
	now := time.Now()
	w := &Workspace{
		id:        NewID(),
		name:      "test",
		updatedAt: now,
	}

	assert.Equal(t, now, w.UpdatedAt())
}

func TestWorkspace_AddMemberByInvitation(t *testing.T) {
	owner, u := NewUserID(), NewUserID()
	inv := id.NewInvitationID()
	w := New().NewID().Members(map[UserID]Member{owner: {Role: role.RoleOwner, InvitedBy: owner}}).MustBuild()

	added, err := w.AddMemberByInvitation(u, Member{Role: role.RoleWriter, InvitedBy: owner}, inv)
	require.NoError(t, err)
	assert.True(t, added)
	m := w.Members().User(u)
	require.NotNil(t, m)
	assert.Equal(t, role.RoleWriter, m.Role)
	assert.Equal(t, inv, m.InvitationID)
	assert.Equal(t, InvitationIDList{inv}, w.ConsumedInvitations())

	added, err = w.AddMemberByInvitation(u, Member{Role: role.RoleMaintainer, InvitedBy: owner}, inv)
	require.NoError(t, err)
	assert.False(t, added, "a consumed invitation adds nobody")

	require.NoError(t, w.Members().Leave(u))
	added, err = w.AddMemberByInvitation(u, Member{Role: role.RoleWriter, InvitedBy: owner}, inv)
	require.NoError(t, err)
	assert.False(t, added, "a member who left cannot rejoin with the same invitation")
	assert.False(t, w.Members().HasUser(u))

	second := id.NewInvitationID()
	added, err = w.AddMemberByInvitation(owner, Member{Role: role.RoleReader, InvitedBy: owner}, second)
	require.NoError(t, err)
	assert.True(t, added, "an invitation for a current member is consumed")
	assert.Equal(t, role.RoleOwner, w.Members().User(owner).Role, "and leaves the member as they are")
	assert.Equal(t, InvitationIDList{inv, second}, w.ConsumedInvitations())

	_, err = w.AddMemberByInvitation(u, Member{}, id.InvitationID{})
	assert.ErrorIs(t, err, ErrInvalidID)

	personal := New().NewID().Members(map[UserID]Member{owner: {Role: role.RoleOwner}}).Personal(true).MustBuild()
	_, err = personal.AddMemberByInvitation(u, Member{Role: role.RoleWriter}, id.NewInvitationID())
	assert.ErrorIs(t, err, ErrCannotModifyPersonalWorkspace)
}

func TestBuilder_ConsumedInvitations(t *testing.T) {
	ids := InvitationIDList{id.NewInvitationID()}
	w := New().NewID().ConsumedInvitations(ids).MustBuild()
	assert.Equal(t, ids, w.ConsumedInvitations())
	ids[0] = id.NewInvitationID()
	assert.NotEqual(t, ids, w.ConsumedInvitations(), "the builder copies the list")
}
