package e2e

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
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

func (p *userinfoIdP) answer(status int, sub, email string, verified any) {
	p.status = status
	p.userinfo = map[string]any{"sub": sub, "email": email, "email_verified": verified, "name": "verified"}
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
	jwks := idp.srv.URL + "/jwks.json"
	e, r := StartServerNoDebug(t, &app.Config{
		Auth:                app.AuthConfigs{{ISS: idp.issuer(), AUD: []string{svcAudience}, JWKSURI: &jwks}},
		PolicyWebhookSecret: webhookSecret,
	}, useMongo, seedRoles)
	deliverPolicies(t, e, currentTosPayload(time.Now().Truncate(time.Second), -2*time.Minute))

	tests := []struct {
		name     string
		claims   jwt.MapClaims
		verified any
		status   int
		want     int
		message  string
		gqlCode  string
	}{
		{name: "userinfo says not verified", verified: "false", want: http.StatusForbidden, message: "email_not_verified", gqlCode: "EMAIL_NOT_VERIFIED"},
		{name: "the token gives another address", claims: jwt.MapClaims{"email": "other@e2e.com", "email_verified": true}, want: http.StatusForbidden, message: "email_mismatch", gqlCode: "EMAIL_MISMATCH"},
		{name: "the issuer refuses the token", status: http.StatusUnauthorized, want: http.StatusUnauthorized, message: "sign_in_again", gqlCode: "SIGN_IN_AGAIN"},
		{name: "the issuer fails", status: http.StatusServiceUnavailable, want: http.StatusInternalServerError, message: "internal server error", gqlCode: "INTERNAL"},
	}
	for n, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sub, email := fmt.Sprintf("%s-%d", verifiedSub, n), fmt.Sprintf("%d-%s", n, verifiedEmail)
			idp.answer(http.StatusOK, sub, email, false)
			token := idp.token(t, jwt.MapClaims{"sub": sub})
			e.POST("/api/users/signup-oidc").WithHeader("Authorization", "Bearer "+token).WithJSON(map[string]any{}).
				Expect().Status(http.StatusOK)
			uid := signedUp(t, r, email)
			accept := func(token string) *httpexpect.Response {
				return e.POST("/api/users/me/policies/accept").WithHeader("Authorization", "Bearer "+token).
					WithJSON(map[string]any{"policies": policyList("tos", tosCurrent)}).Expect()
			}

			idp.answer(max(tt.status, http.StatusOK), sub, email, tt.verified)
			claims := jwt.MapClaims{"sub": sub}
			maps.Copy(claims, tt.claims)
			refused := idp.token(t, claims)

			res := accept(refused).Status(tt.want)
			res.JSON().Object().HasValue("message", tt.message)
			if tt.want == http.StatusUnauthorized {
				res.Header("WWW-Authenticate").IsEqual(`Bearer error="invalid_token"`)
			}
			gqlErr := e.POST("/api/graphql").WithHeader("Authorization", "Bearer "+refused).
				WithJSON(GraphQLRequest{Query: acceptMutation, Variables: acceptInput("tos", tosCurrent)}).
				Expect().Status(http.StatusOK).JSON().Object().Value("errors").Array().Value(0).Object()
			if tt.want == http.StatusInternalServerError {
				gqlErr.HasValue("message", "internal")
			} else {
				gqlErr.HasValue("message", tt.message)
			}
			gqlErr.Value("path").Array().IsEqual([]any{"acceptPolicies"})
			gqlErr.Value("extensions").Object().HasValue("code", tt.gqlCode)
			assert.Empty(t, storedAcceptances(t, r, uid))

			idp.answer(http.StatusOK, sub, email, true)
			accept(token).Status(http.StatusOK)
			assert.Len(t, storedAcceptances(t, r, uid), 1)
		})
	}
}

func TestPolicyAcceptance_LimitsTriesThatReachTheIssuer(t *testing.T) {
	idp := newUserinfoIdP(t)
	idp.answer(http.StatusOK, verifiedSub, verifiedEmail, false)
	jwks := idp.srv.URL + "/jwks.json"
	e, _ := StartServerNoDebug(t, &app.Config{
		Auth:                app.AuthConfigs{{ISS: idp.issuer(), AUD: []string{svcAudience}, JWKSURI: &jwks}},
		PolicyWebhookSecret: webhookSecret,
	}, false, func(ctx context.Context, r *repo.Container) error {
		uid, wid := id.NewUserID(), id.NewWorkspaceID()
		if err := r.Workspace.Save(ctx, workspace.New().ID(wid).Name("verified").Personal(true).
			Members(map[id.UserID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).MustBuild()); err != nil {
			return err
		}
		return r.User.Save(ctx, user.New().ID(uid).Name("verified").Email(verifiedEmail).Workspace(wid).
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

	gqlErr := e.POST("/api/graphql").
		WithHeader("Authorization", "Bearer "+idp.token(t, jwt.MapClaims{"sub": verifiedSub})).
		WithJSON(GraphQLRequest{Query: acceptMutation, Variables: acceptInput("tos", tosCurrent)}).
		Expect().Status(http.StatusOK).JSON().Object().Value("errors").Array().Value(0).Object()
	gqlErr.HasValue("message", "too many email checks; retry later")
	gqlErr.Value("extensions").Object().HasValue("code", "RATE_LIMITED")
}
