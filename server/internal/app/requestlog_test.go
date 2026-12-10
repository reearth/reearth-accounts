package app

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
)

func serveLogged(t *testing.T, header, value string) (string, *httptest.ResponseRecorder) {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stdout) })

	e := echo.New()
	e.Use(RequestLogger())
	e.GET("/ping", func(c echo.Context) error { return c.NoContent(http.StatusNoContent) })

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set(header, value)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return buf.String(), rec
}

func TestRequestLoggerReplacesCallerTextRequestID(t *testing.T) {
	for name, tc := range map[string]struct{ header, value, logged string }{
		"email":       {echo.HeaderXRequestID, "someone@example.com", "someone@example.com"},
		"oversized":   {echo.HeaderXRequestID, strings.Repeat("a", 10*1024), strings.Repeat("a", 65)},
		"traceparent": {"traceparent", "00-someone@example.com-00f067aa0ba902b7-01", "someone@example.com"},
		"spaces":      {echo.HeaderXRequestID, "Bearer abc def", "Bearer abc def"},
		"65 chars":    {echo.HeaderXRequestID, strings.Repeat("b", 65), strings.Repeat("b", 65)},
	} {
		t.Run(name, func(t *testing.T) {
			out, rec := serveLogged(t, tc.header, tc.value)
			assert.Contains(t, out, "request_id")
			assert.NotContains(t, out, tc.logged)
			id := rec.Header().Get(echo.HeaderXRequestID)
			assert.Regexp(t, `^[0-9a-f]{32}$`, id)
			assert.Contains(t, out, id)
		})
	}
}

func TestRequestLoggerKeepsPlainRequestID(t *testing.T) {
	for name, tc := range map[string]struct{ header, value string }{
		"ulid":        {echo.HeaderXRequestID, "01JD8Z6Q2M4X9V7T3K5R0B1C2D"},
		"uuid":        {echo.HeaderXRequestID, "3f2b8c1e-6d4a-4e9b-a1c7-5b2f0e8d9a63"},
		"traceparent": {"traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		"64 chars":    {echo.HeaderXRequestID, strings.Repeat("b", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			out, _ := serveLogged(t, tc.header, tc.value)
			assert.Contains(t, out, tc.value)
		})
	}
}
