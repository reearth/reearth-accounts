package interactor

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type slowMail struct {
	mailprovider.Mock
	delay time.Duration
}

func (m *slowMail) Send(ctx context.Context, e mail.Envelope) error {
	time.Sleep(m.delay)
	return m.Mock.Send(ctx, e)
}

type slowIdP struct {
	*mockAuthenticator
	delay time.Duration
}

func (a slowIdP) ResendVerificationEmail(ctx context.Context, t gateway.VerificationTarget) error {
	time.Sleep(a.delay)
	return a.mockAuthenticator.ResendVerificationEmail(ctx, t)
}

const (
	floorPasswordEmail   = "password@floor.test"
	floorSSOEmail        = "sso@floor.test"
	floorUnknownEmail    = "nobody@floor.test"
	floorUnverifiedEmail = "unverified@floor.test"
)

func newFloorUser(t *testing.T, floor, sendDelay time.Duration) (*User, *slowMail, *mockAuthenticator) {
	t.Helper()
	ctx := context.Background()
	r := memory.New()
	pw := id.NewUserID()
	for _, u := range []*user.User{
		user.New().ID(pw).Workspace(id.NewWorkspaceID()).Name("pw").Email(floorPasswordEmail).
			Auths([]user.Auth{*user.ReearthSub(pw.String())}).MustBuild(),
		user.New().NewID().Workspace(id.NewWorkspaceID()).Name("sso").Email(floorSSOEmail).
			Auths([]user.Auth{{Provider: user.ProviderAuth0, Sub: "auth0|sso"}}).MustBuild(),
		user.New().NewID().Workspace(id.NewWorkspaceID()).Name("unverified").Email(floorUnverifiedEmail).
			Auths([]user.Auth{{Provider: user.ProviderAuth0, Sub: "auth0|unverified"}}).
			Verification(user.VerificationFrom("code", time.Time{}, false)).MustBuild(),
	} {
		require.NoError(t, r.User.Save(ctx, u))
	}
	m := &slowMail{delay: sendDelay}
	idp := &mockAuthenticator{}
	g := &gateway.Container{
		Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: slowIdP{idp, sendDelay}},
		Mail:           m,
	}
	return NewUser(r, g, nil, "", "", WithAnonMailResponseFloor(floor)).(*User), m, idp
}

func captureAnonMailLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stdout) })
	return &buf
}

func TestUser_AnonMailRequestsAnswerAfterTheFloor(t *testing.T) {
	const floor = 200 * time.Millisecond
	const slack = 150 * time.Millisecond

	tests := []struct {
		name  string
		call  func(*User, context.Context, string) error
		email string
	}{
		{"password reset for an unknown email", (*User).StartPasswordReset, floorUnknownEmail},
		{"password reset for an SSO-only account", (*User).StartPasswordReset, floorSSOEmail},
		{"password reset for a password account", (*User).StartPasswordReset, floorPasswordEmail},
		{"verification for an unknown email", (*User).CreateVerification, floorUnknownEmail},
		{"verification for an unverified Auth0 account", (*User).CreateVerification, floorUnverifiedEmail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uc, m, idp := newFloorUser(t, floor, 50*time.Millisecond)
			logs := captureAnonMailLog(t)

			start := time.Now()
			require.NoError(t, tt.call(uc, context.Background(), tt.email))
			elapsed := time.Since(start)

			assert.GreaterOrEqual(t, elapsed, floor)
			assert.Less(t, elapsed, floor+slack)
			assert.NotContains(t, logs.String(), "exceeded response floor")
			assert.NotContains(t, logs.String(), tt.email)
			if tt.email == floorPasswordEmail {
				assert.Len(t, m.Envelopes(), 1, "the slow send must still happen")
			}
			if tt.email == floorUnverifiedEmail {
				assert.True(t, idp.resendVerificationEmailCalled, "the slow resend must still happen")
			}
		})
	}

	t.Run("a send slower than the floor is logged", func(t *testing.T) {
		uc, m, _ := newFloorUser(t, floor, 300*time.Millisecond)
		logs := captureAnonMailLog(t)

		start := time.Now()
		require.NoError(t, uc.StartPasswordReset(context.Background(), floorPasswordEmail))

		assert.GreaterOrEqual(t, time.Since(start), 300*time.Millisecond)
		assert.Len(t, m.Envelopes(), 1)
		assert.Contains(t, logs.String(), "ERROR")
		assert.Contains(t, logs.String(), "anonymous mail request exceeded response floor")
		assert.Contains(t, logs.String(), string(mail.KindPasswordReset))
		assert.NotContains(t, logs.String(), floorPasswordEmail)
	})
}

type heldLockWorkspaceRepo struct {
	workspace.Repo
	held time.Duration
}

func (r heldLockWorkspaceRepo) FindByIDForUpdate(ctx context.Context, wid workspace.ID) (*workspace.Workspace, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(r.held):
		return r.Repo.FindByIDForUpdate(ctx, wid)
	}
}

func TestUser_AnonMailRequestsGiveUpOnAHeldLockBeforeTheFloor(t *testing.T) {
	const floor = 300 * time.Millisecond
	const slack = 150 * time.Millisecond

	for _, tt := range []struct {
		name  string
		call  func(*User, context.Context, string) error
		email string
	}{
		{"password reset", (*User).StartPasswordReset, floorPasswordEmail},
		{"verification", (*User).CreateVerification, floorUnverifiedEmail},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uc, m, idp := newFloorUser(t, floor, 0)
			uc.repos.Workspace = heldLockWorkspaceRepo{uc.repos.Workspace, 2 * time.Second}
			logs := captureAnonMailLog(t)

			start := time.Now()
			require.NoError(t, tt.call(uc, context.Background(), tt.email))
			elapsed := time.Since(start)

			assert.GreaterOrEqual(t, elapsed, floor)
			assert.Less(t, elapsed, floor+slack)
			assert.NotContains(t, logs.String(), "exceeded response floor")
			assert.Empty(t, m.Envelopes())
			assert.False(t, idp.resendVerificationEmailCalled)
		})
	}
}
