package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnonMailLimit_OneMailRequestPerOperation(t *testing.T) {
	const floor = 2 * time.Second
	reset := `startPasswordReset(input: {email: "` + anonPasswordEmail + `"})`
	verification := `createVerification(input: {email: "` + anonUnverifiedEmail + `"})`
	cases := map[string]struct {
		query    string
		mockAuth bool
	}{
		"startPasswordReset aliased twice":           {query: `mutation { a: ` + reset + ` b: ` + reset + ` }`},
		"startPasswordReset with createVerification": {query: `mutation { ` + reset + ` ` + verification + ` }`},
		// A request with no token cannot use a fragment at the root, so this one is signed in.
		"one in a fragment and one outside it": {
			query:    `mutation { ...reset ` + verification + ` } fragment reset on Mutation { ` + reset + ` }`,
			mockAuth: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := memory.New()
			require.NoError(t, seedAnonMailUsers(context.Background(), r))
			require.NoError(t, seedDemoUser(context.Background(), r))
			m := &mailprovider.Mock{}
			idp := &resendRecorder{}
			e := StartServerWithGateway(t, &app.Config{Mock_Auth: tc.mockAuth, AnonMailResponseFloor: floor}, r, &gateway.Container{
				Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: idp},
				Mail:           m,
				MailRenderer:   testMailRenderer,
			})

			start := time.Now()
			res := e.POST("/api/graphql").WithJSON(GraphQLRequest{Query: tc.query}).Expect()
			took := time.Since(start)

			res.Status(http.StatusBadRequest).JSON().Object().
				Value("errors").Array().Value(0).Object().
				Value("extensions").Object().Value("code").String().IsEqual("TOO_MANY_MAIL_REQUESTS")
			assert.Less(t, took, floor/2, "a refusal must not wait for the response floor")
			assert.Empty(t, m.Envelopes())
			assert.Empty(t, idp.resends())
		})
	}
}

// anonMailLimitServer reads its config from the environment, so the limit's
// env names and defaults are the ones a deployment gets.
func anonMailLimitServer(t *testing.T, env map[string]string) *httpexpect.Expect {
	t.Helper()
	t.Setenv("SKIP_DOTENV", "1")
	t.Setenv("REEARTH_ACCOUNTS_ANON_MAIL_RESPONSE_FLOOR", "0")
	t.Setenv("REEARTH_ACCOUNTS_TRUSTED_PROXIES", "127.0.0.1,::1")
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := app.ReadConfig(false)
	require.NoError(t, err)
	r := memory.New()
	require.NoError(t, seedDemoUser(context.Background(), r))
	return StartServerWithGateway(t, cfg, r, nil)
}

func gqlMailRequest(e *httpexpect.Expect, field, ip string) *httpexpect.Response {
	return e.POST("/api/graphql").
		WithHeader("X-Forwarded-For", ip).
		WithJSON(GraphQLRequest{Query: `mutation { ` + field + `(input: {email: "` + anonUnknownEmail + `"}) }`}).
		Expect()
}

func TestAnonMailLimit_GraphQL(t *testing.T) {
	const ip, otherIP = "203.0.113.7", "203.0.113.8"

	t.Run("by default the sixth request from one address answers 429", func(t *testing.T) {
		e := anonMailLimitServer(t, nil)
		for i := range 5 {
			field := []string{"startPasswordReset", "createVerification"}[i%2]
			gqlMailRequest(e, field, ip).Status(http.StatusOK).JSON().Object().
				Value("data").Object().Value(field).Boolean().IsTrue()
		}
		for _, field := range []string{"startPasswordReset", "createVerification"} {
			gqlMailRequest(e, field, ip).Status(http.StatusTooManyRequests).JSON().Object().
				Value("errors").Array().Value(0).Object().
				Value("extensions").Object().Value("code").String().IsEqual("RATE_LIMITED")
		}

		gqlMailRequest(e, "startPasswordReset", otherIP).Status(http.StatusOK).JSON().Object().
			NotContainsKey("errors")
	})

	t.Run("other operations are not charged", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{
			"REEARTH_MOCK_AUTH": "true", "REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "1",
		})
		for range 3 {
			e.POST("/api/graphql").WithHeader("X-Forwarded-For", ip).
				WithJSON(GraphQLRequest{Query: `{ __typename }`}).
				Expect().Status(http.StatusOK)
		}
		gqlMailRequest(e, "startPasswordReset", ip).Status(http.StatusOK)
		gqlMailRequest(e, "startPasswordReset", ip).Status(http.StatusTooManyRequests)
	})

	t.Run("addresses in one IPv6 /64 share a budget", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{"REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "1"})
		gqlMailRequest(e, "startPasswordReset", "2001:db8:0:1::1").Status(http.StatusOK)
		gqlMailRequest(e, "startPasswordReset", "2001:db8:0:1:ffff::2").Status(http.StatusTooManyRequests)
		gqlMailRequest(e, "startPasswordReset", "2001:db8:0:2::1").Status(http.StatusOK)
	})

	t.Run("a signed-in request is charged to its address", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{
			"REEARTH_MOCK_AUTH": "true", "REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "1",
		})
		// Mock auth signs in every request it cannot read as anonymous, and a fragment at the root is one.
		signedIn := `mutation { ...v } fragment v on Mutation { createVerification(input: {email: "` + anonUnknownEmail + `"}) }`
		send := func() *httpexpect.Response {
			return e.POST("/api/graphql").WithHeader("X-Forwarded-For", ip).WithJSON(GraphQLRequest{Query: signedIn}).Expect()
		}
		send().Status(http.StatusOK).JSON().Object().NotContainsKey("errors")
		send().Status(http.StatusTooManyRequests)
		gqlMailRequest(e, "createVerification", ip).Status(http.StatusTooManyRequests)
	})

	t.Run("an operation refused for asking twice is not charged", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{"REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "2"})
		reset := `startPasswordReset(input: {email: "` + anonUnknownEmail + `"})`
		for range 4 {
			e.POST("/api/graphql").WithHeader("X-Forwarded-For", ip).
				WithJSON(GraphQLRequest{Query: `mutation { a: ` + reset + ` b: ` + reset + ` }`}).
				Expect().Status(http.StatusBadRequest)
		}
		for range 2 {
			gqlMailRequest(e, "startPasswordReset", ip).Status(http.StatusOK)
		}
		gqlMailRequest(e, "startPasswordReset", ip).Status(http.StatusTooManyRequests)
	})

	t.Run("log-only mode allows over-budget requests", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{
			"REEARTH_ANONMAILLIMIT_ENFORCE": "false", "REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "1",
		})
		for range 3 {
			gqlMailRequest(e, "startPasswordReset", ip).Status(http.StatusOK).JSON().Object().NotContainsKey("errors")
		}
	})

	t.Run("a per-minute budget of zero turns the limit off", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{"REEARTH_ANONMAILLIMIT_PERMINUTE": "0"})
		for range 8 {
			gqlMailRequest(e, "startPasswordReset", ip).Status(http.StatusOK).JSON().Object().NotContainsKey("errors")
		}
	})
}

func TestAnonMailLimit_REST(t *testing.T) {
	const ip, otherIP = "203.0.113.7", "203.0.113.8"
	post := func(e *httpexpect.Expect, path, ip string) *httpexpect.Response {
		return e.POST(path).WithHeader("X-Forwarded-For", ip).
			WithJSON(map[string]any{"email": anonUnknownEmail}).Expect()
	}
	for _, path := range []string{"/api/users/password-reset/start", "/api/users/verifications"} {
		t.Run(path, func(t *testing.T) {
			e := anonMailLimitServer(t, map[string]string{"REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "2"})
			for range 2 {
				post(e, path, ip).Status(http.StatusOK).JSON().Object().Value("success").Boolean().IsTrue()
			}
			post(e, path, ip).Status(http.StatusTooManyRequests).JSON().Object().
				Value("message").String().IsEqual("too many verification or password-reset requests; retry later")

			post(e, path, otherIP).Status(http.StatusOK)
		})
	}

	t.Run("GraphQL and REST share one budget per address", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{"REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "1"})
		post(e, "/api/users/verifications", ip).Status(http.StatusOK)
		gqlMailRequest(e, "createVerification", ip).Status(http.StatusTooManyRequests)
	})

	t.Run("both routes share one budget per address", func(t *testing.T) {
		e := anonMailLimitServer(t, map[string]string{"REEARTH_ANONMAILLIMIT_PERMINUTE": "1", "REEARTH_ANONMAILLIMIT_BURST": "1"})
		post(e, "/api/users/password-reset/start", ip).Status(http.StatusOK)
		post(e, "/api/users/verifications", ip).Status(http.StatusTooManyRequests)
	})
}
