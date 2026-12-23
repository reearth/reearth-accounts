package di

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/reearth/reearth-accounts/server/internal/admin/presentation"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppEchoServer_ClientIP(t *testing.T) {
	tests := []struct {
		name       string
		proxies    string
		remoteAddr string
		want       string
	}{
		{name: "no list ignores forwarding headers", remoteAddr: "198.51.100.7:4000", want: "198.51.100.7"},
		{name: "untrusted peer's forwarding headers are ignored", proxies: "10.0.0.0/8", remoteAddr: "198.51.100.7:4000", want: "198.51.100.7"},
		{name: "trusted proxy forwards the client", proxies: "10.0.0.0/8", remoteAddr: "10.1.2.3:4000", want: "1.2.3.4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SKIP_DOTENV", "1")
			t.Setenv("REEARTH_ACCOUNTS_TRUSTED_PROXIES", tt.proxies)
			s := NewAppEchoServer(LoadConfig(), &presentation.Handler{}, presentation.NewAppMiddlewares())
			s.echo.GET("/test/client-ip", func(c echo.Context) error {
				return c.String(http.StatusOK, c.RealIP())
			})

			req := httptest.NewRequest(http.MethodGet, "/test/client-ip", nil)
			req.RemoteAddr = tt.remoteAddr
			req.Header.Set("X-Forwarded-For", "1.2.3.4")
			req.Header.Set("X-Real-IP", "1.2.3.5")
			rec := httptest.NewRecorder()
			s.echo.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.want, rec.Body.String())
		})
	}
}

func serveWithRequestID(t *testing.T, requestID string) (requestLine, errorLog, responseID string) {
	t.Helper()
	t.Setenv("SKIP_DOTENV", "1")
	var errBuf bytes.Buffer
	log.SetOutput(&errBuf)
	t.Cleanup(func() { log.SetOutput(os.Stdout) })

	s := NewAppEchoServer(LoadConfig(), &presentation.Handler{}, presentation.NewAppMiddlewares())
	var reqBuf bytes.Buffer
	s.echo.Logger.SetOutput(&reqBuf)
	s.echo.GET("/test/fail", func(c echo.Context) error { return errors.New("made-up failure") })

	req := httptest.NewRequest(http.MethodGet, "/test/fail", nil)
	if requestID != "" {
		req.Header.Set(echo.HeaderXRequestID, requestID)
	}
	rec := httptest.NewRecorder()
	s.echo.ServeHTTP(rec, req)
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	return reqBuf.String(), errBuf.String(), rec.Header().Get(echo.HeaderXRequestID)
}

func TestAppEchoServer_LogsAndEchoesPlainRequestID(t *testing.T) {
	const id = "3f2b8c1e-6d4a-4e9b-a1c7-5b2f0e8d9a63"
	requestLine, errorLog, responseID := serveWithRequestID(t, id)
	assert.Equal(t, id, responseID)
	assert.Contains(t, requestLine, `"id":"`+id+`"`)
	assert.Contains(t, errorLog, id)
}

func TestAppEchoServer_ReplacesCallerTextRequestID(t *testing.T) {
	for name, tc := range map[string]struct{ value, banned string }{
		"email":     {"someone@example.com", "someone@example.com"},
		"oversized": {strings.Repeat("a", 10*1024), strings.Repeat("a", 65)},
		"65 chars":  {strings.Repeat("b", 65), strings.Repeat("b", 65)},
	} {
		t.Run(name, func(t *testing.T) {
			requestLine, errorLog, responseID := serveWithRequestID(t, tc.value)
			assert.Regexp(t, `^[0-9A-Za-z]{32}$`, responseID)
			assert.Contains(t, requestLine, `"id":"`+responseID+`"`)
			assert.Contains(t, errorLog, responseID)
			assert.NotContains(t, requestLine, tc.banned)
			assert.NotContains(t, errorLog, tc.banned)
		})
	}
}

func TestAppEchoServer_GeneratesRequestIDWhenNoneSent(t *testing.T) {
	requestLine, errorLog, responseID := serveWithRequestID(t, "")
	assert.Regexp(t, `^[0-9A-Za-z]{32}$`, responseID)
	assert.Contains(t, requestLine, `"id":"`+responseID+`"`)
	assert.Contains(t, errorLog, responseID)
}
