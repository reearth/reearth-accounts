package http

import (
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	httpinternal "github.com/reearth/reearth-accounts/server/internal/adapter/http/internal"
	"github.com/reearth/reearth-accounts/server/internal/adapter/ratelimit"
)

// UserLookupLimit charges one lookup per request against the viewer's budget.
func UserLookupLimit(l *ratelimit.Limiter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			viewer := ratelimit.ViewerKey(adapter.ClientCallOf(c.Request().Context()), httpinternal.User(c), c.RealIP())
			if !l.Allow(c.Request().Context(), viewer, c.Path(), 1) {
				return httpinternal.NewError(http.StatusTooManyRequests, "too many user lookups; retry later", nil)
			}
			return next(c)
		}
	}
}

// AnonMailLimit charges one request against the client IP's budget, whether
// or not the request carries a token.
func AnonMailLimit(l *ratelimit.Limiter) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !l.Allow(c.Request().Context(), ratelimit.IPKey(c.RealIP()), c.Path(), 1) {
				return httpinternal.NewError(http.StatusTooManyRequests, "too many verification or password-reset requests; retry later", nil)
			}
			return next(c)
		}
	}
}
