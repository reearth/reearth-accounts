package cip

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	firebase "firebase.google.com/go/v4"
	fbauth "firebase.google.com/go/v4/auth"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	leakUID   = "made-up-uid"
	leakEmail = "made.up@example.test"
)

// failingClient fails every call with err, except GetUser when user is set.
type failingClient struct {
	err  error
	user *fbauth.UserRecord
}

func (c failingClient) UpdateUser(context.Context, string, *fbauth.UserToUpdate) (*fbauth.UserRecord, error) {
	return nil, c.err
}

func (c failingClient) GetUser(context.Context, string) (*fbauth.UserRecord, error) {
	if c.user != nil {
		return c.user, nil
	}
	return nil, c.err
}

func (c failingClient) EmailVerificationLink(context.Context, string) (string, error) {
	return "", c.err
}

// sdkError is the error the Firebase SDK returns for an HTTP response.
func sdkError(t *testing.T, status int, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	t.Setenv("FIREBASE_AUTH_EMULATOR_HOST", strings.TrimPrefix(srv.URL, "http://"))

	app, err := firebase.NewApp(context.Background(), &firebase.Config{ProjectID: "made-up-project"})
	require.NoError(t, err)
	c, err := app.Auth(context.Background())
	require.NoError(t, err)
	_, err = c.GetUser(context.Background(), leakUID)
	require.Error(t, err)
	return err
}

func TestCIP_FailureLogsOmitPersonalData(t *testing.T) {
	quoted := leakUID + " with " + leakEmail

	failures := []struct {
		name string
		err  error
		want string
	}{
		{"user not found", sdkError(t, http.StatusOK, `{"users":[]}`), "firebase: status 200: user_not_found"},
		{"email already exists", sdkError(t, http.StatusBadRequest, `{"error":{"message":"EMAIL_EXISTS: `+quoted+`"}}`), "firebase: status 400: email_already_exists"},
		{"response body", sdkError(t, http.StatusForbidden, `{"mfaInfo":"`+quoted+`"}`), "firebase: status 403: permission_denied"},
		{"unknown status", sdkError(t, http.StatusTeapot, quoted), "firebase: status 418: *internal.FirebaseError"},
		{"malformed email", fmt.Errorf("malformed email string: %q", quoted), "firebase: *errors.errorString"},
		{"timeout", fmt.Errorf("%s: %w", quoted, context.DeadlineExceeded), "firebase: deadline_exceeded"},
	}

	email := leakEmail
	calls := []struct {
		name    string
		user    *fbauth.UserRecord
		call    func(*Authenticator) error
		wantErr string
	}{
		{"UpdateUser", nil, func(a *Authenticator) error {
			_, err := a.UpdateUser(context.Background(), gateway.AuthenticatorUpdateUserParam{ID: leakUID, Email: &email})
			return err
		}, "failed to update user"},
		{"GetUser", nil, func(a *Authenticator) error {
			_, err := a.GetUser(context.Background(), leakUID)
			return err
		}, "failed to get user"},
		{"ResendVerificationEmail/get user", nil, func(a *Authenticator) error {
			return a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Sub: leakUID, UserID: id.NewUserID()})
		}, "failed to resend verification email"},
		{"ResendVerificationEmail/link", &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: leakUID, Email: leakEmail}}, func(a *Authenticator) error {
			return a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Sub: leakUID, UserID: id.NewUserID()})
		}, "failed to resend verification email"},
	}

	for _, c := range calls {
		for _, f := range failures {
			t.Run(c.name+"/"+f.name, func(t *testing.T) {
				var buf bytes.Buffer
				log.SetOutput(&buf)
				defer log.SetOutput(os.Stdout)

				err := c.call(newTestAuthenticator(failingClient{err: f.err, user: c.user}))
				require.EqualError(t, err, c.wantErr)

				assert.NotContains(t, buf.String(), leakUID)
				assert.NotContains(t, buf.String(), leakEmail)
				assert.Contains(t, buf.String(), f.want)
			})
		}
	}
}
