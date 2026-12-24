package interactor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingSaveUserRepo struct {
	*memory.User
}

func (failingSaveUserRepo) StorePasswordReset(context.Context, user.ID, string, *user.PasswordReset) (bool, error) {
	return false, errors.New("write conflict")
}

func (failingSaveUserRepo) ClaimVerification(context.Context, user.ID, *user.Verification, time.Time) (bool, error) {
	return false, errors.New("write conflict")
}

func TestUser_AnonMailRequestsHideFailuresAfterTheAccountIsFound(t *testing.T) {
	const (
		passwordEmail   = "password@save-fails.test"
		unverifiedEmail = "unverified@save-fails.test"
	)

	pwID := id.NewUserID()
	pw := user.New().ID(pwID).Workspace(id.NewWorkspaceID()).Name("pw").Email(passwordEmail).
		Auths([]user.Auth{*user.ReearthSub(pwID.String())}).MustBuild()
	unverified := user.New().NewID().Workspace(id.NewWorkspaceID()).Name("unverified").Email(unverifiedEmail).
		Auths([]user.Auth{{Provider: user.ProviderAuth0, Sub: "auth0|unverified"}}).
		Verification(user.VerificationFrom("code", time.Time{}, false)).MustBuild()

	tests := []struct {
		name   string
		call   func(*User, context.Context, string) error
		email  string
		userID id.UserID
	}{
		{"password reset for a password account", (*User).StartPasswordReset, passwordEmail, pw.ID()},
		{"verification for an unverified Auth0 account", (*User).CreateVerification, unverifiedEmail, unverified.ID()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := memory.New()
			r.User = failingSaveUserRepo{memory.NewUserWith(pw, unverified)}
			m := &mailprovider.Mock{}
			idp := &mockAuthenticator{}
			g := &gateway.Container{
				Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: idp},
				Mail:           m,
			}
			uc := NewUser(r, g, nil, "", "").(*User)

			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stdout) })

			require.NoError(t, tt.call(uc, context.Background(), tt.email))

			assert.Empty(t, m.Envelopes())
			assert.False(t, idp.resendVerificationEmailCalled, "no send without a claim")
			assert.Contains(t, logs.String(), "ERROR")
			assert.Contains(t, logs.String(), tt.userID.String())
			assert.NotContains(t, logs.String(), tt.email)
		})
	}
}
