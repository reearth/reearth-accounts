package e2e

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/jarcoal/httpmock"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearthx/rerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	signupMutation     = `mutation($input: SignupInput!) { signup(input: $input) { user { id } } }`
	signupOIDCMutation = `mutation($input: SignupOIDCInput!) { signupOIDC(input: $input) { user { id } } }`
)

func policyList(refs ...string) []map[string]string {
	return acceptInput(refs...)["input"].([]map[string]string)
}

func pendingOf(e *httpexpect.Expect, uid string) *httpexpect.Array {
	return e.POST("/api/graphql").
		WithHeader("X-Reearth-Debug-User", uid).
		WithJSON(GraphQLRequest{Query: `{ me { pendingPolicies { type } } }`}).
		Expect().Status(http.StatusOK).JSON().Object().
		Value("data").Object().Value("me").Object().Value("pendingPolicies").Array()
}

func signedUp(t *testing.T, r *repo.Container, email string) id.UserID {
	t.Helper()
	u, err := r.User.FindByEmail(context.Background(), email)
	require.NoError(t, err)
	return u.ID()
}

func assertNotSignedUp(t *testing.T, r *repo.Container, email string) {
	t.Helper()
	_, err := r.User.FindByEmail(context.Background(), email)
	assert.ErrorIs(t, err, rerror.ErrNotFound, email)
}

func TestPolicySignup_RecordsNothing(t *testing.T) {
	for _, useMongo := range []bool{false, true} {
		t.Run(fmt.Sprintf("mongo=%v", useMongo), func(t *testing.T) {
			testPolicySignupRecordsNothing(t, useMongo)
		})
	}
}

func testPolicySignupRecordsNothing(t *testing.T, useMongo bool) {
	key, cleanup := installRealJWT(t)
	defer cleanup()
	const sub, issuerEmail = "auth0|issuer-user", "issuer-user@example.com"
	httpmock.RegisterResponder(http.MethodGet, jwtTestIssuer+".well-known/openid-configuration",
		httpmock.NewJsonResponderOrPanic(http.StatusOK, map[string]string{
			"issuer":            jwtTestIssuer,
			"jwks_uri":          jwtTestJWKSURL,
			"userinfo_endpoint": jwtTestIssuer + "userinfo",
		}))
	httpmock.RegisterResponder(http.MethodGet, jwtTestIssuer+"userinfo",
		httpmock.NewJsonResponderOrPanic(http.StatusOK, map[string]string{"sub": sub, "email": issuerEmail, "name": "issuer-user"}))

	cfg := realAuthConfig()
	cfg.PolicyWebhookSecret = webhookSecret
	e, r := StartServer(t, cfg, useMongo, seedRoles)
	deliverPolicies(t, e, currentTosPayload(time.Now().Truncate(time.Second), -2*time.Minute))
	policies := policyList("tos", tosCurrent, "privacy", privacyCurrent)

	t.Run("GraphQL refuses a policy list", func(t *testing.T) {
		for query, in := range map[string]map[string]any{
			signupMutation:     {"email": "gql@example.com", "name": "gql", "password": "StrongPassw0rd!", "policies": policies},
			signupOIDCMutation: {"email": "gql@example.com", "name": "gql", "sub": "auth0|gql", "policies": policies},
		} {
			e.POST("/api/graphql").
				WithJSON(GraphQLRequest{Query: query, Variables: map[string]any{"input": in}}).
				Expect().Status(http.StatusUnprocessableEntity).JSON().Object().
				Value("errors").Array().Value(0).Object().Value("message").String().Contains("unknown field")
		}
		assertNotSignedUp(t, r, "gql@example.com")
	})

	t.Run("REST ignores a policy list", func(t *testing.T) {
		e.POST("/api/users/signup").
			WithJSON(map[string]any{"email": "rest@example.com", "name": "rest", "password": "StrongPassw0rd!", "policies": policies}).
			Expect().Status(http.StatusOK)
		e.POST("/api/users/signup-oidc").
			WithHeader("Authorization", "Bearer "+signTestToken(t, key, sub)).
			WithJSON(map[string]any{"policies": policies}).
			Expect().Status(http.StatusOK)

		for _, email := range []string{"rest@example.com", issuerEmail} {
			uid := signedUp(t, r, email)
			assert.Empty(t, storedAcceptances(t, r, uid), email)
			pendingOf(e, uid.String()).Length().IsEqual(2)
		}
	})
}

func TestSignup_RejectsAnIDAlreadyInUse(t *testing.T) {
	for _, useMongo := range []bool{false, true} {
		t.Run(fmt.Sprintf("mongo=%v", useMongo), func(t *testing.T) {
			testSignupRejectsAnIDAlreadyInUse(t, useMongo)
		})
	}
}

func testSignupRejectsAnIDAlreadyInUse(t *testing.T, useMongo bool) {
	ctx := context.Background()
	e, r := StartServer(t, &app.Config{}, useMongo, seedRoles)

	e.POST("/api/users/signup").
		WithJSON(map[string]any{"email": "existing@example.com", "name": "existing", "password": "StrongPassw0rd!"}).
		Expect().Status(http.StatusOK)
	existing := signedUp(t, r, "existing@example.com")

	gqlIn := func(email string) map[string]any {
		return map[string]any{"id": existing.String(), "email": email, "name": email}
	}
	in := gqlIn("gql@example.com")
	in["password"] = "StrongPassw0rd!"
	e.POST("/api/graphql").
		WithJSON(GraphQLRequest{Query: signupMutation, Variables: map[string]any{"input": in}}).
		Expect().Status(http.StatusOK).JSON().Object().Value("errors").Array().NotEmpty()

	in = gqlIn("oidc@example.com")
	in["sub"] = "auth0|oidc"
	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("X-Reearth-Debug-Auth-Sub", "auth0|oidc").
		WithHeader("X-Reearth-Debug-Auth-Iss", "https://issuer.example.com").
		WithHeader("X-Reearth-Debug-Auth-Token", "dummy").
		WithJSON(GraphQLRequest{Query: signupOIDCMutation, Variables: map[string]any{"input": in}}).
		Expect().Status(http.StatusOK).JSON().Object().Value("errors").Array().NotEmpty()

	e.POST("/api/users/signup").
		WithJSON(map[string]any{"id": existing.String(), "email": "rest@example.com", "name": "rest", "password": "StrongPassw0rd!"}).
		Expect().Status(http.StatusConflict)

	e.POST("/api/users/signup-oidc").
		WithJSON(map[string]any{"id": existing.String(), "email": "rest-oidc@example.com", "name": "rest-oidc", "sub": "auth0|rest-oidc"}).
		Expect().Status(http.StatusConflict)

	for _, email := range []string{"gql@example.com", "oidc@example.com", "rest@example.com", "rest-oidc@example.com"} {
		assertNotSignedUp(t, r, email)
	}
	ws, err := r.Workspace.FindByUser(ctx, existing)
	require.NoError(t, err)
	assert.Len(t, ws, 1)
	u, err := r.User.FindByID(ctx, existing)
	require.NoError(t, err)
	assert.Equal(t, "existing@example.com", u.Email())
}
