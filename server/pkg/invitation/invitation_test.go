package invitation

import (
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var t0 = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func pending(t *testing.T) Invitation {
	t.Helper()
	inv, err := New(id.NewWorkspaceID(), ToEmail(" Guest@Example.com "), role.RoleWriter, id.NewUserID(), t0, t0.Add(DefaultTTL))
	require.NoError(t, err)
	return inv
}

func TestInvitee(t *testing.T) {
	u := id.NewUserID()

	byUser := ToUser(u)
	got, ok := byUser.User()
	assert.True(t, ok)
	assert.Equal(t, u, got)
	_, ok = byUser.Email()
	assert.False(t, ok)

	byEmail := ToEmail(" Guest@Example.COM ")
	addr, ok := byEmail.Email()
	assert.True(t, ok)
	assert.Equal(t, "guest@example.com", addr)
	_, ok = byEmail.User()
	assert.False(t, ok)

	assert.Equal(t, ToEmail("guest@example.com").Key(), byEmail.Key())
	assert.NotEqual(t, byUser.Key(), byEmail.Key())
	assert.False(t, Invitee{}.valid())
}

func TestExpiresAt(t *testing.T) {
	d := func(v time.Duration) *time.Duration { return &v }

	got, err := ExpiresAt(t0, nil, DefaultTTL)
	require.NoError(t, err)
	assert.Equal(t, t0.Add(7*24*time.Hour), got)

	got, err = ExpiresAt(t0, d(MinTTL), DefaultTTL)
	require.NoError(t, err)
	assert.Equal(t, t0.Add(time.Hour), got)

	got, err = ExpiresAt(t0, d(MaxTTL), DefaultTTL)
	require.NoError(t, err)
	assert.Equal(t, t0.Add(30*24*time.Hour), got)

	_, err = ExpiresAt(t0, d(MinTTL-time.Second), DefaultTTL)
	assert.ErrorIs(t, err, ErrInvalidExpiresIn)
	_, err = ExpiresAt(t0, d(MaxTTL+time.Second), DefaultTTL)
	assert.ErrorIs(t, err, ErrInvalidExpiresIn)
}

func TestNew(t *testing.T) {
	ws, by := id.NewWorkspaceID(), id.NewUserID()
	exp := t0.Add(time.Hour)

	inv, err := New(ws, ToUser(id.NewUserID()), role.RoleReader, by, t0, exp)
	require.NoError(t, err)
	assert.False(t, inv.ID.IsNil())
	assert.Equal(t, StatePending, inv.State)
	assert.Nil(t, inv.RespondedAt)
	assert.Nil(t, inv.MemberAddedAt)

	_, err = New(id.WorkspaceID{}, ToUser(by), role.RoleReader, by, t0, exp)
	assert.ErrorIs(t, err, ErrMissingField)
	_, err = New(ws, ToUser(by), role.RoleReader, id.UserID{}, t0, exp)
	assert.ErrorIs(t, err, ErrMissingField)
	_, err = New(ws, Invitee{}, role.RoleReader, by, t0, exp)
	assert.ErrorIs(t, err, ErrInvalidInvitee)
	_, err = New(ws, ToUser(by), role.RoleType("admin"), by, t0, exp)
	assert.ErrorIs(t, err, ErrInvalidRole)
	_, err = New(ws, ToUser(by), role.RoleReader, by, t0, t0)
	assert.ErrorIs(t, err, ErrInvalidExpiresIn)
}

func TestStateAt(t *testing.T) {
	inv := pending(t)
	assert.Equal(t, StatePending, inv.StateAt(inv.ExpiresAt.Add(-time.Nanosecond)))
	assert.Equal(t, StateExpired, inv.StateAt(inv.ExpiresAt))

	declined, err := inv.Answered(Decline(t0))
	require.NoError(t, err)
	assert.Equal(t, StateDeclined, declined.StateAt(inv.ExpiresAt.Add(time.Hour)))
}

func TestAnswered(t *testing.T) {
	u := id.NewUserID()
	before := t0.Add(time.Hour)

	tests := []struct {
		name string
		a    Answer
		want State
	}{
		{"accept", Accept(u, before), StateAccepted},
		{"decline", Decline(before), StateDeclined},
		{"revoke", Revoke(before), StateRevoked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			inv := pending(t)
			got, err := inv.Answered(tt.a)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.State)
			require.NotNil(t, got.RespondedAt)
			assert.Equal(t, before, *got.RespondedAt)
			assert.Equal(t, tt.a.By, got.AcceptedBy)
			assert.Equal(t, StatePending, inv.State, "Answered does not change the receiver")

			_, err = got.Answered(Revoke(before))
			assert.ErrorIs(t, err, ErrNotPending, "a final state takes no second answer")
		})
	}

	t.Run("after expiry", func(t *testing.T) {
		inv := pending(t)
		for _, a := range []Answer{Accept(u, inv.ExpiresAt), Decline(inv.ExpiresAt), Revoke(inv.ExpiresAt)} {
			_, err := inv.Answered(a)
			assert.ErrorIs(t, err, ErrExpired)
		}
	})

	t.Run("expire", func(t *testing.T) {
		inv := pending(t)
		_, err := inv.Answered(Expire(inv.ExpiresAt.Add(-time.Second)))
		assert.ErrorIs(t, err, ErrNotPending, "expire before the expiry time fails")

		got, err := inv.Answered(Expire(inv.ExpiresAt))
		require.NoError(t, err)
		assert.Equal(t, StateExpired, got.State)
	})

	t.Run("invalid", func(t *testing.T) {
		inv := pending(t)
		for _, a := range []Answer{
			{To: StateAccepted, At: before},
			{To: StateDeclined, By: u, At: before},
			{To: StatePending, At: before},
			{To: "unknown", At: before},
		} {
			_, err := inv.Answered(a)
			assert.ErrorIs(t, err, ErrInvalidAnswer)
		}
	})
}

func TestReinvited(t *testing.T) {
	by := id.NewUserID()
	inv := pending(t)
	r := Reinvite{At: t0.Add(time.Hour), ExpiresAt: t0.Add(48 * time.Hour), InvitedBy: by, Role: role.RoleMaintainer}

	got, err := inv.Reinvited(r)
	require.NoError(t, err)
	assert.Equal(t, inv.ID, got.ID)
	assert.Equal(t, role.RoleMaintainer, got.Role)
	assert.Equal(t, by, got.InvitedBy)
	assert.Equal(t, r.ExpiresAt, got.ExpiresAt)
	assert.Equal(t, StatePending, got.State)

	late := r
	late.At = inv.ExpiresAt
	late.ExpiresAt = inv.ExpiresAt.Add(time.Hour)
	_, err = inv.Reinvited(late)
	assert.ErrorIs(t, err, ErrExpired, "an expired invitation is closed and invited anew")

	declined, err := inv.Answered(Decline(t0))
	require.NoError(t, err)
	_, err = declined.Reinvited(r)
	assert.ErrorIs(t, err, ErrNotPending)

	bad := r
	bad.Role = "admin"
	_, err = inv.Reinvited(bad)
	assert.ErrorIs(t, err, ErrInvalidRole)
}

func TestWithMemberAdded(t *testing.T) {
	inv := pending(t)
	_, err := inv.WithMemberAdded(t0)
	assert.ErrorIs(t, err, ErrNotPending, "a pending invitation has no member step")

	accepted, err := inv.Answered(Accept(id.NewUserID(), t0))
	require.NoError(t, err)
	assert.True(t, accepted.NeedsMember())

	done, err := accepted.WithMemberAdded(t0.Add(time.Minute))
	require.NoError(t, err)
	assert.False(t, done.NeedsMember())
	require.NotNil(t, done.MemberAddedAt)

	_, err = done.WithMemberAdded(t0.Add(2 * time.Minute))
	assert.ErrorIs(t, err, ErrNotPending, "the member step is recorded once")
	assert.True(t, Lost(err))
}
