package conformance

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/invitation"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runInvitation(t *testing.T, nc Factory) {
	t.Run("Invitation_CreateFind", func(t *testing.T) { testInvitationCreateFind(t, nc) })
	t.Run("Invitation_UniquePending", func(t *testing.T) { testInvitationUniquePending(t, nc) })
	t.Run("Invitation_Answer", func(t *testing.T) { testInvitationAnswer(t, nc) })
	t.Run("Invitation_AnswerRace", func(t *testing.T) { testInvitationAnswerRace(t, nc) })
	t.Run("Invitation_Reinvite", func(t *testing.T) { testInvitationReinvite(t, nc) })
	t.Run("Invitation_MarkMemberAdded", func(t *testing.T) { testInvitationMarkMemberAdded(t, nc) })
	t.Run("Invitation_AddMemberIfAbsent", func(t *testing.T) { testInvitationAddMemberIfAbsent(t, nc) })
	t.Run("Invitation_ConcurrentAccepts", func(t *testing.T) { testInvitationConcurrentAccepts(t, nc) })
	t.Run("Invitation_Repair", func(t *testing.T) { testInvitationRepair(t, nc) })
}

// invitationContainer skips on a backend that does not store invitations yet.
func invitationContainer(t *testing.T, nc Factory) (*repo.Container, func()) {
	t.Helper()
	c, _, done := nc(t)
	if c.WorkspaceInvitation == nil {
		done()
		t.Skip("backend does not store workspace invitations")
	}
	return c, done
}

func newInvitation(t *testing.T, ws id.WorkspaceID, to invitation.Invitee, by id.UserID, now time.Time) invitation.Invitation {
	t.Helper()
	inv, err := invitation.New(ws, to, role.RoleWriter, by, now, now.Add(invitation.DefaultTTL))
	require.NoError(t, err)
	return inv
}

func findInvitation(t *testing.T, c *repo.Container, iid id.InvitationID) invitation.Invitation {
	t.Helper()
	inv, err := c.WorkspaceInvitation.FindByID(context.Background(), iid)
	require.NoError(t, err)
	assert.Contains(t, invitation.States, inv.State, "a stored state is one of invitation.States")
	return *inv
}

func testInvitationCreateFind(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	ws, by, u := id.NewWorkspaceID(), id.NewUserID(), id.NewUserID()

	byUser := newInvitation(t, ws, invitation.ToUser(u), by, now)
	byEmail := newInvitation(t, ws, invitation.ToEmail("Guest@Example.com"), by, now)
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, byUser))
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, byEmail))

	got := findInvitation(t, c, byUser.ID)
	assert.True(t, got.CreatedAt.Equal(now))
	assert.True(t, got.ExpiresAt.Equal(byUser.ExpiresAt))
	got.CreatedAt, got.ExpiresAt = byUser.CreatedAt, byUser.ExpiresAt
	assert.Equal(t, byUser, got)

	got = findInvitation(t, c, byEmail.ID)
	addr, ok := got.Invitee.Email()
	assert.True(t, ok)
	assert.Equal(t, "guest@example.com", addr)

	_, err := c.WorkspaceInvitation.FindByID(ctx, id.NewInvitationID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testInvitationUniquePending(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	ws, by, u := id.NewWorkspaceID(), id.NewUserID(), id.NewUserID()

	first := newInvitation(t, ws, invitation.ToEmail("guest@example.com"), by, now)
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, first))

	err := c.WorkspaceInvitation.Create(ctx, newInvitation(t, ws, invitation.ToEmail("GUEST@example.com"), by, now))
	assert.ErrorIs(t, err, invitation.ErrDuplicatePending, "an email in another case is the same invitee")

	require.NoError(t, c.WorkspaceInvitation.Create(ctx, newInvitation(t, id.NewWorkspaceID(), invitation.ToEmail("guest@example.com"), by, now)),
		"another workspace may invite the same address")
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, newInvitation(t, ws, invitation.ToUser(u), by, now)),
		"an invitation by user ID and one by email can both be pending")
	assert.ErrorIs(t, c.WorkspaceInvitation.Create(ctx, newInvitation(t, ws, invitation.ToUser(u), by, now)), invitation.ErrDuplicatePending)

	got, err := c.WorkspaceInvitation.FindPending(ctx, ws, invitation.ToEmail("Guest@Example.com"))
	require.NoError(t, err)
	assert.Equal(t, first.ID, got.ID)

	late := first.ExpiresAt.Add(time.Hour)
	assert.ErrorIs(t, c.WorkspaceInvitation.Create(ctx, newInvitation(t, ws, invitation.ToEmail("guest@example.com"), by, late)),
		invitation.ErrDuplicatePending, "an expired invitation blocks a new one until it is closed")

	ok, err := c.WorkspaceInvitation.Answer(ctx, first.ID, invitation.Expire(late))
	require.NoError(t, err)
	require.True(t, ok)
	_, err = c.WorkspaceInvitation.FindPending(ctx, ws, invitation.ToEmail("guest@example.com"))
	assert.ErrorIs(t, err, rerror.ErrNotFound)

	next := newInvitation(t, ws, invitation.ToEmail("guest@example.com"), by, late)
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, next), "once closed, inviting again creates a new record")
	assert.NotEqual(t, first.ID, next.ID)
}

func testInvitationAnswer(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	ws, by, u := id.NewWorkspaceID(), id.NewUserID(), id.NewUserID()
	before := now.Add(time.Hour)

	tests := []struct {
		name string
		a    func(exp time.Time) invitation.Answer
		want invitation.State
	}{
		{"accept", func(time.Time) invitation.Answer { return invitation.Accept(u, before) }, invitation.StateAccepted},
		{"decline", func(time.Time) invitation.Answer { return invitation.Decline(before) }, invitation.StateDeclined},
		{"revoke", func(time.Time) invitation.Answer { return invitation.Revoke(before) }, invitation.StateRevoked},
		{"expire", func(exp time.Time) invitation.Answer { return invitation.Expire(exp) }, invitation.StateExpired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := newInvitation(t, ws, invitation.ToUser(id.NewUserID()), by, now)
			require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))

			ok, err := c.WorkspaceInvitation.Answer(ctx, inv.ID, tt.a(inv.ExpiresAt))
			require.NoError(t, err)
			assert.True(t, ok)
			got := findInvitation(t, c, inv.ID)
			assert.Equal(t, tt.want, got.State)
			require.NotNil(t, got.RespondedAt)
			if tt.want == invitation.StateAccepted {
				assert.Equal(t, u, got.AcceptedBy)
			} else {
				assert.True(t, got.AcceptedBy.IsNil())
			}

			ok, err = c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Revoke(before))
			require.NoError(t, err)
			assert.False(t, ok, "a final state takes no second answer")
			assert.Equal(t, tt.want, findInvitation(t, c, inv.ID).State)
		})
	}

	t.Run("accept after expiry", func(t *testing.T) {
		inv := newInvitation(t, ws, invitation.ToUser(id.NewUserID()), by, now)
		require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))
		ok, err := c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Accept(u, inv.ExpiresAt))
		require.NoError(t, err)
		assert.False(t, ok)
		got := findInvitation(t, c, inv.ID)
		assert.Equal(t, invitation.StatePending, got.State)
		assert.Equal(t, invitation.StateExpired, got.StateAt(inv.ExpiresAt))
	})

	t.Run("expire before expiry", func(t *testing.T) {
		inv := newInvitation(t, ws, invitation.ToUser(id.NewUserID()), by, now)
		require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))
		ok, err := c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Expire(before))
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("unknown invitation", func(t *testing.T) {
		ok, err := c.WorkspaceInvitation.Answer(ctx, id.NewInvitationID(), invitation.Decline(before))
		require.NoError(t, err)
		assert.False(t, ok)
	})

	t.Run("invalid answer", func(t *testing.T) {
		inv := newInvitation(t, ws, invitation.ToUser(id.NewUserID()), by, now)
		require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))
		_, err := c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Answer{To: invitation.StateAccepted, At: before})
		assert.ErrorIs(t, err, invitation.ErrInvalidAnswer)
	})
}

func testInvitationAnswerRace(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	ws, by, u := id.NewWorkspaceID(), id.NewUserID(), id.NewUserID()
	at := now.Add(time.Hour)

	for i := 0; i < 20; i++ {
		inv := newInvitation(t, ws, invitation.ToUser(id.NewUserID()), by, now)
		require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))

		answers := []invitation.Answer{invitation.Accept(u, at), invitation.Revoke(at), invitation.Decline(at)}
		won := make([]bool, len(answers))
		var wg sync.WaitGroup
		for j, a := range answers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ok, err := c.WorkspaceInvitation.Answer(ctx, inv.ID, a)
				assert.NoError(t, err)
				won[j] = ok
			}()
		}
		wg.Wait()

		winners := 0
		var want invitation.State
		for j, ok := range won {
			if ok {
				winners++
				want = answers[j].To
			}
		}
		require.Equal(t, 1, winners, "exactly one racing answer wins")
		assert.Equal(t, want, findInvitation(t, c, inv.ID).State)
	}
}

func testInvitationReinvite(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	ws, by, other := id.NewWorkspaceID(), id.NewUserID(), id.NewUserID()

	inv := newInvitation(t, ws, invitation.ToEmail("guest@example.com"), by, now)
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))

	re := invitation.Reinvite{At: now.Add(time.Hour), ExpiresAt: now.Add(48 * time.Hour), InvitedBy: other, Role: role.RoleMaintainer}
	ok, err := c.WorkspaceInvitation.Reinvite(ctx, inv.ID, re)
	require.NoError(t, err)
	assert.True(t, ok)

	got := findInvitation(t, c, inv.ID)
	assert.Equal(t, invitation.StatePending, got.State)
	assert.Equal(t, role.RoleMaintainer, got.Role)
	assert.Equal(t, other, got.InvitedBy)
	assert.True(t, got.ExpiresAt.Equal(re.ExpiresAt))
	assert.True(t, got.CreatedAt.Equal(now), "inviting again keeps the record")

	late := invitation.Reinvite{At: re.ExpiresAt, ExpiresAt: re.ExpiresAt.Add(time.Hour), InvitedBy: by, Role: role.RoleReader}
	ok, err = c.WorkspaceInvitation.Reinvite(ctx, inv.ID, late)
	require.NoError(t, err)
	assert.False(t, ok, "an expired invitation is closed, not extended")

	ok, err = c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Decline(now.Add(2*time.Hour)))
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = c.WorkspaceInvitation.Reinvite(ctx, inv.ID, re)
	require.NoError(t, err)
	assert.False(t, ok, "a final state is not reinvited")
}

func testInvitationMarkMemberAdded(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	ws, by, u := id.NewWorkspaceID(), id.NewUserID(), id.NewUserID()

	inv := newInvitation(t, ws, invitation.ToUser(u), by, now)
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))

	ok, err := c.WorkspaceInvitation.MarkMemberAdded(ctx, inv.ID, now)
	require.NoError(t, err)
	assert.False(t, ok, "a pending invitation has no member step")

	ok, err = c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Accept(u, now.Add(time.Minute)))
	require.NoError(t, err)
	require.True(t, ok)

	added := now.Add(2 * time.Minute)
	ok, err = c.WorkspaceInvitation.MarkMemberAdded(ctx, inv.ID, added)
	require.NoError(t, err)
	assert.True(t, ok)
	got := findInvitation(t, c, inv.ID)
	require.NotNil(t, got.MemberAddedAt)
	assert.True(t, got.MemberAddedAt.Equal(added))

	ok, err = c.WorkspaceInvitation.MarkMemberAdded(ctx, inv.ID, added.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, ok, "the member step is recorded once")
	assert.True(t, findInvitation(t, c, inv.ID).MemberAddedAt.Equal(added))
}

func testInvitationAddMemberIfAbsent(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	owner, u := id.NewUserID(), id.NewUserID()
	ws := newWorkspace(t, "team", owner)
	require.NoError(t, c.Workspace.Create(ctx, ws))
	inv, second := id.NewInvitationID(), id.NewInvitationID()

	ok, err := c.Workspace.AddMemberByInvitation(ctx, ws.ID(), u, workspace.Member{Role: role.RoleWriter, InvitedBy: owner}, inv)
	require.NoError(t, err)
	assert.True(t, ok)
	got, err := c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	m := got.Members().User(u)
	require.NotNil(t, m)
	assert.Equal(t, role.RoleWriter, m.Role)
	assert.Equal(t, owner, m.InvitedBy)
	assert.Equal(t, inv, m.InvitationID)
	assert.Equal(t, workspace.InvitationIDList{inv}, got.ConsumedInvitations())

	ok, err = c.Workspace.AddMemberByInvitation(ctx, ws.ID(), u, workspace.Member{Role: role.RoleMaintainer, InvitedBy: owner}, inv)
	require.NoError(t, err)
	assert.False(t, ok, "a consumed invitation adds nobody")

	ok, err = c.Workspace.AddMemberByInvitation(ctx, ws.ID(), owner, workspace.Member{Role: role.RoleReader, InvitedBy: u}, second)
	require.NoError(t, err)
	assert.True(t, ok)
	got, err = c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.Equal(t, role.RoleOwner, got.Members().User(owner).Role, "an existing member is left as they are")
	assert.ElementsMatch(t, workspace.InvitationIDList{inv, second}, got.ConsumedInvitations())

	_, err = c.Workspace.AddMemberByInvitation(ctx, id.NewWorkspaceID(), u, workspace.Member{Role: role.RoleWriter}, id.NewInvitationID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testInvitationConcurrentAccepts(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	owner := id.NewUserID()
	ws := newWorkspace(t, "team", owner)
	require.NoError(t, c.Workspace.Create(ctx, ws))

	users := make([]id.UserID, 8)
	var wg sync.WaitGroup
	for i := range users {
		users[i] = id.NewUserID()
		wg.Add(1)
		go func(u id.UserID) {
			defer wg.Done()
			ok, err := c.Workspace.AddMemberByInvitation(ctx, ws.ID(), u, workspace.Member{Role: role.RoleWriter, InvitedBy: owner}, id.NewInvitationID())
			assert.NoError(t, err)
			assert.True(t, ok)
		}(users[i])
	}
	wg.Wait()

	got, err := c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	for _, u := range users {
		assert.True(t, got.Members().HasUser(u), "every invitee accepting at once becomes a member")
	}
	assert.Len(t, got.ConsumedInvitations(), len(users))
}

// testInvitationRepair walks the accept steps of ADR-0005 decision 2 with a
// stop between the answer and the member step.
func testInvitationRepair(t *testing.T, nc Factory) {
	c, done := invitationContainer(t, nc)
	defer done()
	ctx := context.Background()
	now := timeFixed()
	owner, u := id.NewUserID(), id.NewUserID()
	ws := newWorkspace(t, "team", owner)
	require.NoError(t, c.Workspace.Create(ctx, ws))

	inv := newInvitation(t, ws.ID(), invitation.ToEmail("guest@example.com"), owner, now)
	require.NoError(t, c.WorkspaceInvitation.Create(ctx, inv))
	acceptedAt := now.Add(time.Hour)
	ok, err := c.WorkspaceInvitation.Answer(ctx, inv.ID, invitation.Accept(u, acceptedAt))
	require.NoError(t, err)
	require.True(t, ok)

	unfinished, err := c.WorkspaceInvitation.FindUnfinished(ctx, acceptedAt)
	require.NoError(t, err)
	assert.Empty(t, unfinished, "an acceptance is not unfinished before the cutoff")

	// The repair runs after the expiry time: it is not an acceptance.
	repairAt := inv.ExpiresAt.Add(time.Hour)
	unfinished, err = c.WorkspaceInvitation.FindUnfinished(ctx, repairAt.Add(-time.Minute))
	require.NoError(t, err)
	require.Len(t, unfinished, 1)
	stopped := unfinished[0]
	assert.Equal(t, inv.ID, stopped.ID)
	assert.Equal(t, u, stopped.AcceptedBy, "the repair adds the accepting user, not an address match")

	ok, err = c.Workspace.AddMemberByInvitation(ctx, ws.ID(), stopped.AcceptedBy, workspace.Member{Role: stopped.Role, InvitedBy: stopped.InvitedBy}, stopped.ID)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = c.WorkspaceInvitation.MarkMemberAdded(ctx, stopped.ID, repairAt)
	require.NoError(t, err)
	assert.True(t, ok)

	unfinished, err = c.WorkspaceInvitation.FindUnfinished(ctx, repairAt.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, unfinished)

	got, err := c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	require.True(t, got.Members().HasUser(u))
	require.NoError(t, got.Members().Leave(u))
	require.NoError(t, c.Workspace.Save(ctx, got))

	ok, err = c.Workspace.AddMemberByInvitation(ctx, ws.ID(), u, workspace.Member{Role: stopped.Role, InvitedBy: stopped.InvitedBy}, stopped.ID)
	require.NoError(t, err)
	assert.False(t, ok, "a removed member cannot rejoin with an old invitation")
	got, err = c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.False(t, got.Members().HasUser(u))
	assert.Equal(t, workspace.InvitationIDList{inv.ID}, got.ConsumedInvitations(), "leaving does not take the ID off the list")
}
