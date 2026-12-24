package interactor

import (
	"context"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const resetEmail = "u@reset.test"

// changedAfterRead changes the stored user between the read and the write of a
// use case.
type changedAfterRead struct {
	*memory.User
	change func(*user.User)
}

func (r changedAfterRead) FindByEmail(ctx context.Context, email string) (*user.User, error) {
	read, err := r.User.FindByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	stored := read.Clone()
	r.change(stored)
	return read, r.Save(ctx, stored)
}

func startResetWithChange(t *testing.T, change func(*user.User)) (*user.User, *mailprovider.Mock) {
	t.Helper()
	uid := id.NewUserID()
	users := memory.NewUserWith(user.New().ID(uid).Workspace(id.NewWorkspaceID()).Name("u").Email(resetEmail).
		Auths([]user.Auth{*user.ReearthSub(uid.String())}).MustBuild())
	r := memory.New()
	r.User = changedAfterRead{User: users, change: change}
	m := &mailprovider.Mock{}

	require.NoError(t, NewUser(r, &gateway.Container{Mail: m}, nil, "", "").StartPasswordReset(context.Background(), resetEmail))
	stored, err := users.FindByID(context.Background(), uid)
	require.NoError(t, err)
	return stored, m
}

func TestUser_StartPasswordReset_StoresOnlyTheReset(t *testing.T) {
	stored, m := startResetWithChange(t, func(u *user.User) {
		u.SetVerification(user.VerificationFrom("claim", time.Now().Add(time.Minute), false))
	})
	assert.Equal(t, "claim", stored.Verification().Code())
	require.Len(t, m.Envelopes(), 1)
	assert.Contains(t, m.Envelopes()[0].Message.Text(), stored.PasswordReset().Token)
}

func TestUser_StartPasswordReset_NeedsTheAddressThatWasAskedFor(t *testing.T) {
	stored, m := startResetWithChange(t, func(u *user.User) {
		require.NoError(t, u.UpdateEmail("new@reset.test"))
	})
	assert.Equal(t, "new@reset.test", stored.Email())
	assert.Nil(t, stored.PasswordReset())
	assert.Empty(t, m.Envelopes())
}
