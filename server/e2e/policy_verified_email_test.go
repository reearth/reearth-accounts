package e2e

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	jose "gopkg.in/go-jose/go-jose.v2"
)

const (
	verifiedSub   = "google-oauth2|verified-e2e"
	verifiedEmail = "verified@e2e.com"
)

type userinfoIdP struct {
	*svcIdP
	status   int
	userinfo map[string]any
}

func newUserinfoIdP(t *testing.T) *userinfoIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p := &userinfoIdP{svcIdP: &svcIdP{key: key}, status: http.StatusOK}
	mux := http.NewServeMux()
	mux.HandleFunc("/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.issuer(), "jwks_uri": p.srv.URL + "/jwks.json", "userinfo_endpoint": p.srv.URL + "/userinfo"})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(p.status)
		_ = json.NewEncoder(w).Encode(p.userinfo)
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func TestPolicyAcceptance_NeedsAVerifiedEmail(t *testing.T) {
	for _, useMongo := range []bool{false, true} {
		t.Run(fmt.Sprintf("mongo=%v", useMongo), func(t *testing.T) {
			testPolicyAcceptanceNeedsAVerifiedEmail(t, useMongo)
		})
	}
}

func testPolicyAcceptanceNeedsAVerifiedEmail(t *testing.T, useMongo bool) {
	idp := newUserinfoIdP(t)
	idp.userinfo = map[string]any{"sub": verifiedSub, "email": verifiedEmail, "email_verified": "false", "name": "verified"}
	jwks := idp.srv.URL + "/jwks.json"
	e, r := StartServerNoDebug(t, &app.Config{
		Auth:                app.AuthConfigs{{ISS: idp.issuer(), AUD: []string{svcAudience}, JWKSURI: &jwks}},
		PolicyWebhookSecret: webhookSecret,
	}, useMongo, seedRoles)
	deliverPolicies(t, e, currentTosPayload(time.Now().Truncate(time.Second), -2*time.Minute))
	token := idp.token(t, jwt.MapClaims{"sub": verifiedSub})

	e.POST("/api/users/signup-oidc").WithHeader("Authorization", "Bearer "+token).WithJSON(map[string]any{}).
		Expect().Status(http.StatusOK)
	uid := signedUp(t, r, verifiedEmail)

	accept := func(token string) *httpexpect.Response {
		return e.POST("/api/users/me/policies/accept").WithHeader("Authorization", "Bearer "+token).
			WithJSON(map[string]any{"policies": policyList("tos", tosCurrent)}).Expect()
	}
	acceptGQL := func(token string) *httpexpect.Object {
		return e.POST("/api/graphql").WithHeader("Authorization", "Bearer "+token).
			WithJSON(GraphQLRequest{Query: acceptMutation, Variables: acceptInput("tos", tosCurrent)}).
			Expect().Status(http.StatusOK).JSON().Object()
	}
	claims := func(email string, verified bool) string {
		return idp.token(t, jwt.MapClaims{"sub": verifiedSub, "email": email, "email_verified": verified})
	}

	accept(token).Status(http.StatusForbidden).JSON().Object().HasValue("message", "email_not_verified")
	acceptGQL(token).Value("errors").Array().Value(0).Object().HasValue("message", "email_not_verified")
	acceptGQL(claims("other@e2e.com", true)).Value("errors").Array().Value(0).Object().HasValue("message", "email_mismatch")
	accept(claims("other@e2e.com", true)).Status(http.StatusForbidden).JSON().Object().HasValue("message", "email_mismatch")

	idp.status = http.StatusUnauthorized
	res := accept(token).Status(http.StatusUnauthorized)
	res.JSON().Object().HasValue("message", "sign_in_again")
	res.Header("WWW-Authenticate").IsEqual(`Bearer error="invalid_token"`)
	idp.status = http.StatusServiceUnavailable
	accept(token).Status(http.StatusInternalServerError)
	acceptGQL(token).Value("errors").Array().Value(0).Object().HasValue("message", "internal")
	assert.Empty(t, storedAcceptances(t, r, uid))

	idp.status = http.StatusOK
	idp.userinfo["email_verified"] = true
	accept(token).Status(http.StatusOK)
	assert.Len(t, storedAcceptances(t, r, uid), 1)
}

func TestPolicyAcceptance_LimitsTriesThatReachTheIssuer(t *testing.T) {
	idp := newUserinfoIdP(t)
	idp.userinfo = map[string]any{"sub": verifiedSub, "email": verifiedEmail, "email_verified": false}
	jwks := idp.srv.URL + "/jwks.json"
	e, _ := StartServerNoDebug(t, &app.Config{
		Auth:                app.AuthConfigs{{ISS: idp.issuer(), AUD: []string{svcAudience}, JWKSURI: &jwks}},
		PolicyWebhookSecret: webhookSecret,
	}, false, func(ctx context.Context, r *repo.Container) error {
		return r.User.Save(ctx, user.New().NewID().Name("verified").Email(verifiedEmail).
			Auths([]user.Auth{user.AuthFrom(verifiedSub)}).MustBuild())
	})
	deliverPolicies(t, e, currentTosPayload(time.Now().Truncate(time.Second), -2*time.Minute))

	status := func() int {
		return e.POST("/api/users/me/policies/accept").
			WithHeader("Authorization", "Bearer "+idp.token(t, jwt.MapClaims{"sub": verifiedSub})).
			WithJSON(map[string]any{"policies": policyList("tos", tosCurrent)}).Expect().Raw().StatusCode
	}
	for range 5 {
		assert.Equal(t, http.StatusForbidden, status())
	}
	assert.Equal(t, http.StatusTooManyRequests, status())
}
