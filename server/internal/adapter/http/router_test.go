package http_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	adapterhttp "github.com/reearth/reearth-accounts/server/internal/adapter/http"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	gatewaymock "github.com/reearth/reearth-accounts/server/internal/usecase/gateway/mock"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/appx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type stubAuthConfigProvider struct{}

func (stubAuthConfigProvider) GetAuth0Domain() string      { return "" }
func (stubAuthConfigProvider) GetAuth0Audience() string    { return "" }
func (stubAuthConfigProvider) GetAuth0WebClientID() string { return "" }
func (stubAuthConfigProvider) GetAuthProvider() string     { return "auth0" }
func (stubAuthConfigProvider) GetCIPAPIKey() string        { return "" }
func (stubAuthConfigProvider) GetCIPAuthDomain() string    { return "" }
func (stubAuthConfigProvider) GetCIPProjectID() string     { return "" }
func (stubAuthConfigProvider) GetCIPTenantID() string      { return "" }

func cacheControlMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "private")
		return next(c)
	}
}

func noClients(_ echo.Context, _ *appx.AuthInfo) (*adapter.ClientCall, error) {
	return nil, nil
}

func newRESTEcho(cfg adapterhttp.RouterConfig) *echo.Echo {
	if cfg.ClientResolver == nil {
		cfg.ClientResolver = noClients
	}
	e := echo.New()
	adapterhttp.RegisterRESTRouter(e, cfg)
	return e
}

// noSigning is a signer for a test that must not sign a photo URL: any call
// fails the test.
func noSigning(t *testing.T) adapter.PhotoSigner {
	return photoSigner(t, gatewaymock.NewMockStorage(gomock.NewController(t)))
}

func photoSigner(t *testing.T, storage gateway.Storage) adapter.PhotoSigner {
	t.Helper()
	p, err := adapter.NewPhotoSigner(storage)
	require.NoError(t, err)
	return p
}

func TestRegisterRESTRouter_CacheControlHeader(t *testing.T) {
	e := newRESTEcho(adapterhttp.RouterConfig{
		AuthConfigProvider: stubAuthConfigProvider{},
		Photos:             noSigning(t),
		CacheControl:       cacheControlMiddleware,
	})

	req := httptest.NewRequest(http.MethodGet, "/api/auth/config", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "private", rec.Header().Get("Cache-Control"))
}

func TestRegisterRESTRouter_NoCacheControlWithoutMiddleware(t *testing.T) {
	e := newRESTEcho(adapterhttp.RouterConfig{
		AuthConfigProvider: stubAuthConfigProvider{},
		Photos:             noSigning(t),
		// CacheControl deliberately omitted
	})

	req := httptest.NewRequest(http.MethodGet, "/api/auth/config", nil)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get("Cache-Control"))
}

// TestServiceRoutes_AuthGate verifies that the routes the static keys used to
// guard refuse a former static key, and that sync-sso admits only a client with
// the sync_sso grant (ADR-0002 decision 10).
func TestServiceRoutes_AuthGate(t *testing.T) {
	clientCall := func(id string) *adapter.ClientCall {
		return &adapter.ClientCall{Client: &workspace.Client{ID: id, Name: id}}
	}
	clients := func(c echo.Context, _ *appx.AuthInfo) (*adapter.ClientCall, error) {
		switch c.Request().Header.Get(echo.HeaderAuthorization) {
		case "Bearer hook-token":
			return clientCall("hook"), nil
		case "Bearer other-token":
			return clientCall("other"), nil
		}
		return nil, nil
	}
	e := newRESTEcho(adapterhttp.RouterConfig{
		AuthConfigProvider: stubAuthConfigProvider{},
		Photos:             noSigning(t),
		AuthResolver: func(echo.Context, *appx.AuthInfo) (*user.User, *workspace.Operator, error) {
			return nil, nil, nil
		},
		ClientResolver: clients,
		SyncSSOAllowed: func(cc *adapter.ClientCall) bool { return cc.Client.ID == "hook" },
	})

	do := func(path, authHeader string) int {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		if authHeader != "" {
			req.Header.Set(echo.HeaderAuthorization, authHeader)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	for _, path := range []string{"/api/users/sync-sso", "/api/users/find-or-create", "/api/permissions/check"} {
		assert.Equal(t, http.StatusUnauthorized, do(path, ""), "%s: no credentials", path)
		assert.Equal(t, http.StatusUnauthorized, do(path, "Bearer former-static-key"), "%s: a static key is no longer accepted", path)
	}
	code := do("/api/users/sync-sso", "Bearer hook-token")
	assert.NotContains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, code, "a client with the sync_sso grant passes the gate")
	assert.Equal(t, http.StatusForbidden, do("/api/users/sync-sso", "Bearer other-token"), "sync-sso refuses a client without the grant")
	for _, path := range []string{"/api/users/find-or-create", "/api/permissions/check"} {
		assert.Equal(t, http.StatusForbidden, do(path, "Bearer hook-token"), "%s: closed to anonymous client calls", path)
	}
}
