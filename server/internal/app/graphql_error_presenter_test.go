package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/ratelimit"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
)

// TestGraphQLErrors_DevMatchesRelease pins the error body a caller gets, and
// requires a dev server to give the same body as a release build.
func TestGraphQLErrors_DevMatchesRelease(t *testing.T) {
	client := &adapter.ClientCall{Issuer: "https://idp.example/", Client: &workspace.Client{ID: "svc", Name: "svc"}}

	cases := []struct {
		name       string
		query      string
		clientCall bool
		status     int
		body       string
	}{
		{
			name:       "client gate refusal",
			query:      `{ me { id } }`,
			clientCall: true,
			status:     http.StatusForbidden,
			body:       `{"errors":[{"message":"this operation is not open to client tokens","extensions":{"code":"FORBIDDEN"}}],"data":null}`,
		},
		{
			name:   "user lookup limit",
			query:  `{ a: findUserByAlias(alias: "x") { id } b: findUserByAlias(alias: "y") { id } }`,
			status: http.StatusTooManyRequests,
			body:   `{"errors":[{"message":"too many user lookups; retry later","extensions":{"code":"RATE_LIMITED"}}],"data":null}`,
		},
		{
			name:   "validation error",
			query:  `{ nope }`,
			status: http.StatusUnprocessableEntity,
			body:   `{"errors":[{"message":"Cannot query field \"nope\" on type \"Query\". Did you mean \"node\" or \"nodes\"?","locations":[{"line":1,"column":3}],"extensions":{"code":"GRAPHQL_VALIDATION_FAILED"}}],"data":null}`,
		},
		{
			name:   "internal error",
			query:  `{ findUserByAlias(alias: "x") { id } }`,
			status: http.StatusOK,
			body:   `{"errors":[{"message":"internal system error","path":["findUserByAlias"]}],"data":{"findUserByAlias":null}}`,
		},
	}

	for _, dev := range []bool{false, true} {
		for _, tc := range cases {
			t.Run(map[bool]string{false: "release", true: "dev"}[dev]+"/"+tc.name, func(t *testing.T) {
				lookups := ratelimit.New(ratelimit.Config{Enforce: true, PerMinute: 1, Burst: 1})
				h := GraphqlAPI(&Config{}, adapter.PhotoSigner{}, adapter.LoginTimeSource{}, lookups, dev)

				body, _ := json.Marshal(map[string]string{"query": tc.query})
				req := httptest.NewRequest(http.MethodPost, "/api/graphql", strings.NewReader(string(body)))
				req.Header.Set("Content-Type", "application/json")
				req = req.WithContext(adapter.AttachUsecases(req.Context(), &interfaces.Container{}))
				if tc.clientCall {
					req = req.WithContext(client.Attach(req.Context()))
				}
				rec := httptest.NewRecorder()
				_ = h(echo.New().NewContext(req, rec))

				assert.Equal(t, tc.status, rec.Code)
				assert.Equal(t, tc.body, rec.Body.String())
			})
		}
	}
}
