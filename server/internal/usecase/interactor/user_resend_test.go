package interactor

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const resendEmail = "u@resend.test"

type resendIdP struct {
	mockAuthenticator
	calls atomic.Int32
	send  func(context.Context) error
}

func (a *resendIdP) ResendVerificationEmail(ctx context.Context, _ gateway.VerificationTarget) error {
	a.calls.Add(1)
	return a.send(ctx)
}

func newResend(t *testing.T, v *user.Verification, floor time.Duration, send func(context.Context) error) (*User, *resendIdP, *repo.Container) {
	t.Helper()
	r := memory.New()
	require.NoError(t, r.User.Save(context.Background(), user.New().NewID().Workspace(id.NewWorkspaceID()).Name("u").Email(resendEmail).
		Auths([]user.Auth{user.AuthFrom("samlp|org|u")}).Verification(v).MustBuild()))
	idp := &resendIdP{send: send}
	g := &gateway.Container{Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: idp}}
	return NewUser(r, g, nil, "", "", WithAnonMailResponseFloor(floor)).(*User), idp, r
}

func storedVerification(t *testing.T, r *repo.Container) *user.Verification {
	t.Helper()
	u, err := r.User.FindByEmail(context.Background(), resendEmail)
	require.NoError(t, err)
	return u.Verification()
}

func TestCreateVerification_TwoRequestsAtOnceSendOneMail(t *testing.T) {
	uc, idp, _ := newResend(t, nil, 0, func(context.Context) error {
		time.Sleep(50 * time.Millisecond)
		return nil
	})

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, uc.CreateVerification(context.Background(), resendEmail))
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(1), idp.calls.Load())
}

func TestCreateVerification_WaitsFiveMinutesAfterAFailedSend(t *testing.T) {
	fail := true
	uc, idp, r := newResend(t, nil, 0, func(context.Context) error {
		if fail {
			return errors.New("idp unavailable")
		}
		return nil
	})
	now := time.Now()
	uc.now = func() time.Time { return now }
	ctx := context.Background()

	for range 3 {
		require.NoError(t, uc.CreateVerification(ctx, resendEmail))
	}
	assert.Equal(t, int32(1), idp.calls.Load())
	assert.WithinDuration(t, now.Add(5*time.Minute), storedVerification(t, r).Expiration(), time.Second)

	fail = false
	now = now.Add(5*time.Minute + time.Second)
	require.NoError(t, uc.CreateVerification(ctx, resendEmail))
	assert.Equal(t, int32(2), idp.calls.Load())
	assert.WithinDuration(t, now.Add(24*time.Hour), storedVerification(t, r).Expiration(), time.Second)

	now = now.Add(24*time.Hour - time.Second)
	require.NoError(t, uc.CreateVerification(ctx, resendEmail))
	assert.Equal(t, int32(2), idp.calls.Load())
}

func TestCreateVerification_KeepsAMarkSetDuringTheSend(t *testing.T) {
	var r *repo.Container
	uc, _, container := newResend(t, nil, 0, func(ctx context.Context) error {
		u, err := r.User.FindByEmail(ctx, resendEmail)
		if err != nil {
			return err
		}
		u = u.Clone()
		u.SetVerification(user.VerificationFrom("used", time.Now().Add(time.Hour), true))
		return r.User.Save(ctx, u)
	})
	r = container

	require.NoError(t, uc.CreateVerification(context.Background(), resendEmail))
	assert.True(t, storedVerification(t, r).IsVerified())
	assert.Equal(t, "used", storedVerification(t, r).Code())
}

func TestCreateVerification_FinishesTheSendWhenTheClientHangsUp(t *testing.T) {
	ctx, hangUp := context.WithCancel(context.Background())
	uc, _, r := newResend(t, nil, 0, func(ctx context.Context) error {
		hangUp()
		return ctx.Err()
	})

	require.NoError(t, uc.CreateVerification(ctx, resendEmail))
	assert.Greater(t, time.Until(storedVerification(t, r).Expiration()), 23*time.Hour)
}

func TestCreateVerification_LogsAStoppedSendApartFromARefusedOne(t *testing.T) {
	const stopped, refused = "verification resend stopped at the time limit", "verification resend failed"
	for name, tt := range map[string]struct {
		send      func(context.Context) error
		want, not string
	}{
		"refused": {send: func(context.Context) error { return errors.New("refused") }, want: refused, not: stopped},
		"stopped": {send: func(ctx context.Context) error {
			<-ctx.Done()
			return errors.New("connection closed")
		}, want: stopped, not: refused},
	} {
		t.Run(name, func(t *testing.T) {
			uc, _, _ := newResend(t, nil, 50*time.Millisecond, tt.send)
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stdout) })

			require.NoError(t, uc.CreateVerification(context.Background(), resendEmail))
			assert.Contains(t, logs.String(), tt.want)
			assert.NotContains(t, logs.String(), tt.not)
			assert.NotContains(t, logs.String(), resendEmail)
		})
	}
}

func TestCreateVerification_AnswersInTheSameTimeForEveryState(t *testing.T) {
	const floor = 200 * time.Millisecond
	ok := func(context.Context) error { return nil }
	for name, tt := range map[string]struct {
		email string
		v     *user.Verification
		send  func(context.Context) error
		calls int32
	}{
		"unknown":    {email: "nobody@resend.test", send: ok},
		"verified":   {v: user.VerificationFrom("c", time.Time{}, true), send: ok},
		"claimed":    {v: user.VerificationFrom("c", time.Now().Add(time.Minute), false), send: ok},
		"valid code": {v: user.VerificationFrom("c", time.Now().Add(time.Hour), false), send: ok},
		"sent":       {send: ok, calls: 1},
		"failed":     {send: func(context.Context) error { return errors.New("refused") }, calls: 1},
		"slow provider": {send: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, calls: 1},
		"slow provider that ignores the deadline": {send: func(context.Context) error {
			time.Sleep(600 * time.Millisecond)
			return nil
		}, calls: 1},
	} {
		t.Run(name, func(t *testing.T) {
			email := tt.email
			if email == "" {
				email = resendEmail
			}
			uc, idp, _ := newResend(t, tt.v, floor, tt.send)

			done := make(chan time.Duration, 1)
			start := time.Now()
			go func() {
				assert.NoError(t, uc.CreateVerification(context.Background(), email))
				done <- time.Since(start)
			}()
			select {
			case elapsed := <-done:
				assert.GreaterOrEqual(t, elapsed, floor)
				assert.Less(t, elapsed, floor+150*time.Millisecond)
			case <-time.After(2 * time.Second):
				t.Fatal("no answer")
			}
			assert.Equal(t, tt.calls, idp.calls.Load())
		})
	}
}
