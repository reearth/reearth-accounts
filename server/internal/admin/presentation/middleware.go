package presentation

import (
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
)

// requestLogFormat leaves out everything the caller writes: URI and query, user agent, IP, error text.
// ${id} reads the request's X-Request-ID, else the response's, so it is caller text unless RequestID runs first.
const requestLogFormat = `{"time":"${time_rfc3339_nano}","id":"${id}","method":"${method}","route":"${route}",` +
	`"status":${status},"latency":${latency},"bytes_in":${bytes_in},"bytes_out":${bytes_out}}` + "\n"

// AppMiddlewares holds application-level middleware for admin-api, applied to
// every route.
type AppMiddlewares struct {
	CacheControl  echo.MiddlewareFunc
	RequestLogger echo.MiddlewareFunc
}

// Middlewares returns all application middlewares as a slice.
func (m *AppMiddlewares) Middlewares() []echo.MiddlewareFunc {
	return []echo.MiddlewareFunc{
		m.CacheControl,
		m.RequestLogger,
	}
}

// NewAppMiddlewares is a Wire provider for the admin-api middleware bundle.
func NewAppMiddlewares() *AppMiddlewares {
	return &AppMiddlewares{
		CacheControl: cacheControlMiddleware,
		//nolint:staticcheck // RequestLogger() logs text to stderr via slog; Logger() keeps the JSON stdout format
		RequestLogger: middleware.LoggerWithConfig(middleware.LoggerConfig{Format: requestLogFormat}),
	}
}

// cacheControlMiddleware sets Cache-Control: private, no-store on every response.
// Cookie-authenticated admin routes return PII; without this header, shared
// caches and CDNs may serve one admin's response to another caller on the same
// path (RFC 7234 §3 — cookies do not make a response uncacheable by default).
func cacheControlMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "private, no-store")
		return next(c)
	}
}

// RequestID sets X-Request-ID on the response: the caller's when it is short
// and plain, otherwise a generated one.
func RequestID() echo.MiddlewareFunc {
	assign := middleware.RequestID()
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		assigned := assign(next)
		return func(c echo.Context) error {
			// Dropped from the request so neither echo nor the request log reads it.
			if h := c.Request().Header; !applog.PlainRequestID(h.Get(echo.HeaderXRequestID)) {
				h.Del(echo.HeaderXRequestID)
			}
			return assigned(c)
		}
	}
}
