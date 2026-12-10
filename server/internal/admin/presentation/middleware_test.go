package presentation

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/stretchr/testify/assert"
)

func TestCacheControlMiddleware(t *testing.T) {
	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	rec := httptest.NewRecorder()
	c := e.NewContext(req, rec)

	handler := cacheControlMiddleware(func(c echo.Context) error {
		return c.String(http.StatusOK, "ok")
	})

	assert.NoError(t, handler(c))
	assert.Equal(t, "private, no-store", rec.Header().Get("Cache-Control"))
}

func TestNewAppMiddlewares_CacheControlSet(t *testing.T) {
	m := NewAppMiddlewares()
	assert.NotNil(t, m.CacheControl)
	assert.NotNil(t, m.RequestLogger)
	assert.Len(t, m.Middlewares(), 2)
}

func TestRequestLoggerOmitsCallerText(t *testing.T) {
	var buf bytes.Buffer
	e := echo.New()
	e.Logger.SetOutput(&buf)
	e.Use(middleware.RequestID(), NewAppMiddlewares().RequestLogger)
	e.GET("/api/v1/users", func(c echo.Context) error {
		return echo.NewHTTPError(http.StatusBadRequest, "no user someone@example.com")
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users?q=someone@example.com", nil)
	req.Header.Set(echo.HeaderXRequestID, "caller-chosen-id")
	req.Header.Set("User-Agent", "agent-of-someone")
	e.ServeHTTP(httptest.NewRecorder(), req)

	out := buf.String()
	assert.Contains(t, out, `"route":"/api/v1/users"`)
	assert.Contains(t, out, `"status":400`)
	for _, banned := range []string{"someone@example.com", "caller-chosen-id", "agent-of-someone", "remote_ip", "user_agent"} {
		assert.NotContains(t, out, banned)
	}
}
