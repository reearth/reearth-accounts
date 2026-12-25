package http

import (
	"github.com/labstack/echo/v5"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/pkg/legal"
)

func AttachClient(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		req := c.Request()
		c.SetRequest(req.WithContext(adapter.AttachClient(req.Context(), ClientOf(c))))
		return next(c)
	}
}

func ClientOf(c echo.Context) legal.Client {
	req := c.Request()
	return legal.Client{Origin: req.Header.Get("Origin"), UserAgent: req.UserAgent()}
}
