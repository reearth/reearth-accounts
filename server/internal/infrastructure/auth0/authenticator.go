package auth0

import (
	"bytes"
	"context"
	"encoding/json"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
)

type Auth0 struct {
	domain       string
	client       *http.Client
	clientID     string
	clientSecret string
	// token and expireAt are protected by lock (read: RLock, write: Lock).
	token    string
	expireAt time.Time
	// lock guards token, expireAt, and the one-at-a-time token-refresh path.
	// Callers that only need to read the token must hold at least RLock.
	lock           sync.RWMutex
	current        func() time.Time
	disableLogging bool

	mfaStatusLock  sync.Mutex
	mfaStatusCache map[string]mfaStatusCacheEntry
}

// mfaStatusCacheTTL bounds how often GetMFAStatus hits the Auth0 Management
// API per user, since that quota is shared with UpdateUser and
// ResendVerificationEmail across the whole tenant.
const mfaStatusCacheTTL = 30 * time.Second

type mfaStatusCacheEntry struct {
	status    gateway.MFAStatus
	expiresAt time.Time
}

func currentTime() time.Time {
	return time.Now()
}

type response struct {
	ID            string `json:"user_id"`
	Name          string `json:"name"`
	UserName      string `json:"username"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	TicketURL     string `json:"ticket_url"`
	Token         string `json:"access_token"`
	Scope         string `json:"scope"`
	ExpiresIn     int64  `json:"expires_in"`
}

type enrollment struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (u response) Into() gateway.AuthenticatorUser {
	name := u.UserName
	if name == "" {
		name = u.Name
	}

	return gateway.AuthenticatorUser{
		ID:            u.ID,
		Name:          name,
		Email:         u.Email,
		EmailVerified: u.EmailVerified,
	}
}

const defaultHTTPTimeout = 5 * time.Second

func New(domain, clientID, clientSecret string, httpTimeout time.Duration) *Auth0 {
	if httpTimeout <= 0 {
		httpTimeout = defaultHTTPTimeout
	}
	return &Auth0{
		domain:       urlFromDomain(domain),
		client:       &http.Client{Timeout: httpTimeout},
		clientID:     clientID,
		clientSecret: clientSecret,
		current:      currentTime, // initialised here so nil checks are never needed
	}
}

// readToken returns the cached management-API bearer token under a read lock.
// Callers must call updateToken first to ensure the token is fresh.
func (a *Auth0) readToken() string {
	a.lock.RLock()
	defer a.lock.RUnlock()
	return a.token
}

func (a *Auth0) UpdateUser(ctx context.Context, p gateway.AuthenticatorUpdateUserParam) (data gateway.AuthenticatorUser, err error) {
	err = a.updateToken(ctx)
	if err != nil {
		return
	}

	payload := map[string]any{}
	if p.Email != nil {
		payload["email"] = *p.Email
	}
	if p.EmailVerified != nil {
		payload["email_verified"] = *p.EmailVerified
	}
	if p.Name != nil {
		payload["name"] = *p.Name
	}
	if p.Password != nil {
		payload["password"] = *p.Password
	}
	if len(payload) == 0 {
		err = rerror.NewE(i18n.T("nothing is updated"))
		return
	}

	var r response
	r, err = a.exec(ctx, http.MethodPatch, "api/v2/users/"+p.ID, a.readToken(), payload)
	if err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: update user", applog.Err(err))
		}
		err = rerror.NewE(i18n.T("failed to update user"))
		return
	}

	data = r.Into()
	return
}

func (a *Auth0) ResendVerificationEmail(ctx context.Context, t gateway.VerificationTarget) error {
	userID := t.Sub
	parts := strings.SplitN(userID, "|", 2)
	if len(parts) < 2 {
		return rerror.NewE(i18n.T("invalid Auth0 subject format"))
	}

	err := a.updateToken(ctx)
	if err != nil {
		return err
	}

	payload := map[string]any{
		"user_id":   userID,
		"client_id": a.clientID,
		"identity": map[string]string{
			"user_id":  parts[1],
			"provider": parts[0],
		},
	}

	_, err = a.exec(ctx, http.MethodPost, "api/v2/jobs/verification-email", a.readToken(), payload)
	if err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: resend verification email", applog.Err(err))
		}
		return rerror.NewE(i18n.T("failed to resend verification email"))
	}

	return nil
}

func (a *Auth0) DisableMFA(ctx context.Context, sub string) error {
	if err := a.updateToken(ctx); err != nil {
		return err
	}

	var enrollments []enrollment
	if err := a.execInto(ctx, http.MethodGet, "api/v2/users/"+sub+"/enrollments", a.readToken(), nil, &enrollments); err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: disable mfa: list enrollments", applog.Err(err))
		}
		return rerror.NewE(i18n.T("failed to list mfa enrollments"))
	}

	var confirmed []enrollment
	for _, e := range enrollments {
		if e.Status == "confirmed" {
			confirmed = append(confirmed, e)
		}
	}

	if len(confirmed) > 0 {
		errs := make([]error, len(confirmed))
		var wg sync.WaitGroup
		wg.Add(len(confirmed))
		for i, e := range confirmed {
			go func() {
				defer wg.Done()
				errs[i] = a.execInto(ctx, http.MethodDelete, "api/v2/guardian/enrollments/"+e.ID, a.readToken(), nil, nil)
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				if !a.disableLogging {
					applog.Error(ctx, "auth0: disable mfa: delete enrollment", applog.EnrollmentID(confirmed[i].ID), applog.Err(err))
				}
				return rerror.NewE(i18n.T("failed to delete mfa enrollment"))
			}
		}
	}

	if _, err := a.exec(ctx, http.MethodPatch, "api/v2/users/"+sub, a.readToken(), map[string]any{
		"app_metadata": map[string]any{"mfa_enabled": false},
	}); err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: disable mfa: update app_metadata", applog.Err(err))
		}
		return rerror.NewE(i18n.T("failed to update mfa status"))
	}

	a.setCachedMFAStatus(sub, gateway.MFAStatus{Enrolled: false})
	return nil
}

func (a *Auth0) EnableMFA(ctx context.Context, sub string) (string, error) {
	if err := a.updateToken(ctx); err != nil {
		return "", err
	}

	if _, err := a.exec(ctx, http.MethodPatch, "api/v2/users/"+sub, a.readToken(), map[string]any{
		"app_metadata": map[string]any{"mfa_enabled": true},
	}); err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: enable mfa: update app_metadata", applog.Err(err))
		}
		return "", rerror.NewE(i18n.T("failed to update mfa status"))
	}

	r, err := a.exec(ctx, http.MethodPost, "api/v2/guardian/enrollments/ticket", a.readToken(), map[string]any{
		"user_id":   sub,
		"send_mail": false,
	})
	if err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: enable mfa: create enrollment ticket", applog.Err(err))
		}
		return "", rerror.NewE(i18n.T("failed to create mfa enrollment ticket"))
	}

	// Enrollment stays "pending" until the user completes the ticket flow, so
	// the cached status (if any) is now stale rather than known-true.
	a.invalidateMFAStatusCache(sub)
	return r.TicketURL, nil
}

func (a *Auth0) GetMFAStatus(ctx context.Context, sub string) (gateway.MFAStatus, error) {
	if status, ok := a.cachedMFAStatus(sub); ok {
		return status, nil
	}

	if err := a.updateToken(ctx); err != nil {
		return gateway.MFAStatus{}, err
	}

	var enrollments []enrollment
	if err := a.execInto(ctx, http.MethodGet, "api/v2/users/"+sub+"/enrollments", a.readToken(), nil, &enrollments); err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: get mfa status", applog.Err(err))
		}
		return gateway.MFAStatus{}, rerror.NewE(i18n.T("failed to get mfa status"))
	}

	status := gateway.MFAStatus{}
	for _, e := range enrollments {
		if e.Status == "confirmed" {
			status.Enrolled = true
			break
		}
	}

	a.setCachedMFAStatus(sub, status)
	return status, nil
}

func (a *Auth0) GetUser(ctx context.Context, userID string) (gateway.AuthenticatorUser, error) {
	if err := a.updateToken(ctx); err != nil {
		return gateway.AuthenticatorUser{}, err
	}

	r, err := a.exec(ctx, http.MethodGet, "api/v2/users/"+userID, a.readToken(), nil)
	if err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: get user", applog.Err(err))
		}
		return gateway.AuthenticatorUser{}, rerror.NewE(i18n.T("failed to get user"))
	}

	return r.Into(), nil
}

func (a *Auth0) now() time.Time {
	return a.current()
}

func (a *Auth0) cachedMFAStatus(sub string) (gateway.MFAStatus, bool) {
	a.mfaStatusLock.Lock()
	defer a.mfaStatusLock.Unlock()

	entry, ok := a.mfaStatusCache[sub]
	if !ok || !a.now().Before(entry.expiresAt) {
		return gateway.MFAStatus{}, false
	}
	return entry.status, true
}

func (a *Auth0) setCachedMFAStatus(sub string, status gateway.MFAStatus) {
	a.mfaStatusLock.Lock()
	defer a.mfaStatusLock.Unlock()

	if a.mfaStatusCache == nil {
		a.mfaStatusCache = map[string]mfaStatusCacheEntry{}
	}
	a.mfaStatusCache[sub] = mfaStatusCacheEntry{status: status, expiresAt: a.now().Add(mfaStatusCacheTTL)}
}

func (a *Auth0) invalidateMFAStatusCache(sub string) {
	a.mfaStatusLock.Lock()
	defer a.mfaStatusLock.Unlock()

	delete(a.mfaStatusCache, sub)
}

func (a *Auth0) RegenerateMFARecoveryCode(ctx context.Context, sub string) (string, error) {
	if err := a.updateToken(ctx); err != nil {
		return "", err
	}

	var r struct {
		RecoveryCode string `json:"recovery_code"`
	}
	if err := a.execInto(ctx, http.MethodPost, "api/v2/users/"+sub+"/recovery-code-regeneration", a.readToken(), nil, &r); err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: regenerate mfa recovery code", applog.Err(err))
		}
		return "", rerror.NewE(i18n.T("failed to regenerate mfa recovery code"))
	}

	return r.RecoveryCode, nil
}

// needsFetchToken reports whether the token is absent or close to expiry.
// The caller must hold a.lock (at least for reading) before calling this.
func (a *Auth0) needsFetchToken() bool {
	if a == nil {
		return false
	}
	return a.expireAt.IsZero() || a.expireAt.Sub(a.current()) <= time.Hour
}

func (a *Auth0) updateToken(ctx context.Context) error {
	if a == nil {
		return nil
	}

	// Fast path: check under read lock to avoid write-lock contention on the
	// common case where the token is still valid.
	a.lock.RLock()
	needsRefresh := a.needsFetchToken()
	a.lock.RUnlock()
	if !needsRefresh {
		return nil
	}

	if a.clientID == "" || a.clientSecret == "" || a.domain == "" {
		return rerror.NewE(i18n.T("auth0 is not set up"))
	}

	// Slow path: acquire the write lock, double-check, and fetch a new token.
	// The write lock serialises concurrent refreshes so only one goroutine
	// hits the oauth/token endpoint at a time.
	a.lock.Lock()
	defer a.lock.Unlock()

	if !a.needsFetchToken() {
		return nil
	}

	r, err := a.exec(ctx, http.MethodPost, "oauth/token", "", map[string]string{
		"client_id":     a.clientID,
		"client_secret": a.clientSecret,
		"audience":      urlFromDomain(a.domain) + "api/v2/",
		"grant_type":    "client_credentials",
		"scope":         "read:users update:users create:guardian_enrollment_tickets delete:guardian_enrollments",
	})
	if err != nil {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: access token error", applog.Err(err))
		}
		return rerror.NewE(i18n.T("failed to auth"))
	}

	if r.Token == "" {
		if !a.disableLogging {
			applog.Error(ctx, "auth0: no token")
		}
		return rerror.NewE(i18n.T("failed to auth"))
	}
	a.token = r.Token
	a.expireAt = a.current().Add(time.Duration(r.ExpiresIn * int64(time.Second)))

	return nil
}

func (a *Auth0) exec(ctx context.Context, method, path, token string, b interface{}) (r response, err error) {
	if a == nil || a.domain == "" {
		err = rerror.NewE(i18n.T("auth0: domain is not set"))
		return
	}

	ctx, span := startSpan(ctx, method, path)
	status := 0
	defer func() {
		if err != nil {
			err = &requestError{cause: err, method: method, route: auth0Route(path), status: status}
		}
		endSpan(span, err)
	}()

	var body io.Reader = nil
	if b != nil {
		if b2, ok := b.([]byte); ok {
			body = bytes.NewReader(b2)
		} else {
			var b2 []byte
			b2, err = json.Marshal(b)
			if err != nil {
				return
			}
			body = bytes.NewReader(b2)
		}
	}

	var req *http.Request
	req, err = http.NewRequestWithContext(ctx, method, urlFromDomain(a.domain)+path, body)
	if err != nil {
		return
	}

	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return
	}
	status = resp.StatusCode
	span.SetAttributes(semconv.HTTPResponseStatusCode(status))

	defer func() {
		_ = resp.Body.Close()
	}()

	respb, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}

	if !a.disableLogging {
		applog.Info(ctx, "auth0: response", applog.Path(auth0Route(path)), applog.Status(resp.StatusCode))
	}

	if resp.StatusCode >= 300 {
		err = parseCodeError(respb)
		return
	}

	err = json.Unmarshal(respb, &r)
	return
}

// execInto is like exec but unmarshals the response into target (any type, including
// slices). Pass nil for target on endpoints that return 204 No Content.
func (a *Auth0) execInto(ctx context.Context, method, path, token string, b, target any) (err error) {
	if a == nil || a.domain == "" {
		return rerror.NewE(i18n.T("auth0: domain is not set"))
	}

	ctx, span := startSpan(ctx, method, path)
	status := 0
	defer func() {
		if err != nil {
			err = &requestError{cause: err, method: method, route: auth0Route(path), status: status}
		}
		endSpan(span, err)
	}()

	var body io.Reader
	if b != nil {
		b2, err := json.Marshal(b)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b2)
	}

	req, err := http.NewRequestWithContext(ctx, method, urlFromDomain(a.domain)+path, body)
	if err != nil {
		return err
	}

	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	status = resp.StatusCode
	span.SetAttributes(semconv.HTTPResponseStatusCode(status))

	if resp.StatusCode == http.StatusNoContent {
		return nil
	}

	respb, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if !a.disableLogging {
		applog.Info(ctx, "auth0: response", applog.Path(auth0Route(path)), applog.Status(resp.StatusCode))
	}

	if resp.StatusCode >= 300 {
		return parseCodeError(respb)
	}

	if target != nil {
		if err := json.Unmarshal(respb, target); err != nil {
			return err
		}
	}

	return nil
}

var tracer = otel.Tracer("github.com/reearth/reearth-accounts/server/internal/infrastructure/auth0")

// startSpan starts a client span for an Auth0 call. It names the route, not
// the URL, so the span never carries an Auth0 user ID.
func startSpan(ctx context.Context, method, path string) (context.Context, trace.Span) {
	route := auth0Route(path)
	return tracer.Start(ctx, "auth0 "+method+" "+route,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(
			semconv.HTTPRequestMethodKey.String(method),
			attribute.String("auth0.route", route),
		),
	)
}

// endSpan does not record the error text: Auth0 messages can quote user input.
func endSpan(span trace.Span, err error) {
	if err != nil {
		span.SetStatus(codes.Error, "auth0 request failed")
	}
	span.End()
}

// auth0Route replaces the user or enrollment ID in a Management API path with
// a placeholder, since Auth0 user IDs identify a person's account.
func auth0Route(path string) string {
	path = strings.TrimPrefix(path, "/")
	if strings.HasPrefix(path, usersPathPrefix) {
		return usersPathPrefix + "{id}"
	}
	if strings.HasPrefix(path, enrollmentsPathPrefix) && path != enrollmentsPathPrefix+"ticket" {
		return enrollmentsPathPrefix + "{id}"
	}
	return path
}

const (
	enrollmentsPathPrefix = "api/v2/guardian/enrollments/"
	usersPathPrefix       = "api/v2/users/"
)

func urlFromDomain(path string) string {
	if path == "" {
		return path
	}
	if !strings.HasPrefix(path, "http://") && !strings.HasPrefix(path, "https://") {
		path = "https://" + path
	}
	if path[len(path)-1] != '/' {
		path += "/"
	}
	return path
}
