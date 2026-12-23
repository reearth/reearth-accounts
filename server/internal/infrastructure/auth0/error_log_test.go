package auth0

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAuth0_FailureLogsOmitPersonalData(t *testing.T) {
	const sub = "auth0|made-up-subject"
	const email = "made.up@example.test"

	answer := func(status int, body string) transportFunc {
		return func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
	}
	quoted := "The user " + sub + " with " + email + " was refused"

	failures := []struct {
		name string
		rt   transportFunc
		want string
	}{
		{"message", answer(400, `{"statusCode":400,"error":"Bad Request","message":"`+quoted+`","errorCode":"invalid_body"}`), "status 400: invalid_body"},
		{"error description", answer(403, `{"error":"access_denied","error_description":"`+quoted+`"}`), "status 403: access_denied"},
		{"code that quotes the user", answer(400, `{"errorCode":"`+sub+`","error":"`+email+`"}`), "status 400"},
		{"body that is not JSON", answer(502, "<html>"+quoted+"</html>"), "status 502"},
		{"success with a body that is not JSON", answer(200, quoted), "status 200"},
		{"transport error", func(*http.Request) (*http.Response, error) { return nil, errors.New(quoted) }, "no response"},
		{"timeout", func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded }, "timeout"},
		{"redirect that cannot be parsed", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"http://[" + quoted}}, Body: http.NoBody}, nil
		}, "no response"},
	}

	newEmail := email
	calls := []struct {
		name  string
		route string
		call  func(*Auth0) error
	}{
		{"UpdateUser", "PATCH api/v2/users/{id}", func(a *Auth0) error {
			_, err := a.UpdateUser(context.Background(), gateway.AuthenticatorUpdateUserParam{ID: sub, Email: &newEmail})
			return err
		}},
		{"GetMFAStatus", "GET api/v2/users/{id}", func(a *Auth0) error {
			_, err := a.GetMFAStatus(context.Background(), sub)
			return err
		}},
		{"UpdateUser with an ID that breaks the URL", "PATCH api/v2/users/{id}", func(a *Auth0) error {
			_, err := a.UpdateUser(context.Background(), gateway.AuthenticatorUpdateUserParam{ID: sub + "%zz" + email, Email: &newEmail})
			return err
		}},
		{"GetUser with a token to refresh", "POST oauth/token", func(a *Auth0) error {
			a.token, a.expireAt = "", time.Time{}
			_, err := a.GetUser(context.Background(), sub)
			return err
		}},
	}

	for _, c := range calls {
		for _, f := range failures {
			t.Run(c.name+"/"+f.name, func(t *testing.T) {
				var buf bytes.Buffer
				log.SetOutput(&buf)
				defer log.SetOutput(os.Stdout)

				a := New("https://auth0.example.test", clientID, clientSecret, 0)
				a.client = &http.Client{Transport: f.rt}
				a.token, a.expireAt = token, time.Now().Add(24*time.Hour)

				err := c.call(a)
				require.Error(t, err)

				logged := buf.String()
				for _, s := range []string{sub, url.PathEscape(sub), "made-up-subject", email, "was refused"} {
					assert.NotContains(t, logged, s)
					assert.NotContains(t, err.Error(), s)
				}
				assert.Contains(t, logged, c.route)
				if !strings.Contains(c.name, "breaks the URL") {
					assert.Contains(t, logged, f.want)
				}
			})
		}
	}
}

func TestAuth0Route(t *testing.T) {
	for path, want := range map[string]string{
		"oauth/token":                            "oauth/token",
		"api/v2/users/auth0|made-up":             "api/v2/users/{id}",
		"api/v2/users/auth0|made-up/enrollments": "api/v2/users/{id}",
		"api/v2/guardian/enrollments/ticket":     "api/v2/guardian/enrollments/ticket",
		"api/v2/guardian/enrollments/dev_madeup": "api/v2/guardian/enrollments/{id}",
	} {
		assert.Equal(t, want, auth0Route(path))
	}
}
