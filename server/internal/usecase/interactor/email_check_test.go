package interactor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/legal"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	checkToken = "secret-access-token"
	checkSub   = "samlp|org|u"
)

type fakeIssuer struct {
	discovery         func(http.ResponseWriter)
	url               string
	discoveryRequests atomic.Int32
	userinfoRequests  atomic.Int32
}

func newFakeIssuer(t *testing.T, hasUserinfo bool, userinfo http.HandlerFunc) *fakeIssuer {
	t.Helper()
	i := &fakeIssuer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		i.discoveryRequests.Add(1)
		if i.discovery != nil {
			i.discovery(w)
			return
		}
		conf := map[string]string{"issuer": i.url, "jwks_uri": i.url + "/jwks"}
		if hasUserinfo {
			conf["userinfo_endpoint"] = i.url + "/me"
		}
		_ = json.NewEncoder(w).Encode(conf)
	})
	mux.HandleFunc("/me", func(w http.ResponseWriter, r *http.Request) {
		i.userinfoRequests.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+checkToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		userinfo(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	i.url = srv.URL
	return i
}

func answer(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func (f *acceptFixture) setUser(t *testing.T, sub string, v *user.Verification) {
	t.Helper()
	u := user.New().ID(f.uid).Name("u").Email("u@example.com").Workspace(id.NewWorkspaceID()).
		Auths([]user.Auth{user.AuthFrom(sub)}).Verification(v).MustBuild()
	require.NoError(t, f.repos.User.Save(context.Background(), u))
}

func newEmailCheckFixture(t *testing.T, iss *fakeIssuer) (*acceptFixture, interfaces.Login) {
	t.Helper()
	f := newAcceptFixture(t, "s")
	f.setUser(t, checkSub, nil)
	f.policy.emails = NewEmailCheck(EmailCheckConfig{AllowedISS: []string{iss.url}})
	applyTos(t, f.repos.PolicyVersion, f.clock, "1.0.0")
	return f, interfaces.Login{Issuer: iss.url, Sub: checkSub, Token: checkToken}
}

func (f *acceptFixture) acceptTos(login interfaces.Login) error {
	_, err := f.policy.Accept(context.Background(), []legal.RefInput{tosIn("1.0.0")}, testClient, login, f.op)
	return err
}

func TestPolicy_AcceptNeedsAnEmailTheProviderVerified(t *testing.T) {
	const verified = `{"sub":"samlp|org|u","email":"u@example.com","email_verified":true}`
	tests := map[string]struct {
		token      interfaces.Login
		noUserinfo bool
		status     int
		userinfo   string
		want       error
		internal   bool
		asked      int32
	}{
		"token verifies the address":                  {token: interfaces.Login{Email: "u@example.com", EmailVerified: lo.ToPtr(true)}},
		"token gives the address in another case":     {token: interfaces.Login{Email: "U@Example.com", EmailVerified: lo.ToPtr(true)}},
		"token says not verified":                     {token: interfaces.Login{Email: "u@example.com", EmailVerified: lo.ToPtr(false)}, want: interfaces.ErrEmailNotVerified},
		"token gives another address":                 {token: interfaces.Login{Email: "other@example.com", EmailVerified: lo.ToPtr(true)}, want: interfaces.ErrEmailMismatch},
		"token gives another address, not verified":   {token: interfaces.Login{Email: "other@example.com", EmailVerified: lo.ToPtr(false)}, want: interfaces.ErrEmailMismatch},
		"userinfo verifies the address":               {userinfo: verified, asked: 1},
		"userinfo without email_verified":             {userinfo: `{"sub":"samlp|org|u","email":"u@example.com"}`, asked: 1},
		"userinfo with a null email_verified":         {userinfo: `{"sub":"samlp|org|u","email":"u@example.com","email_verified":null}`, asked: 1},
		"userinfo with email_verified as text":        {userinfo: `{"sub":"samlp|org|u","email":"u@example.com","email_verified":"true"}`, asked: 1},
		"userinfo says not verified":                  {userinfo: `{"sub":"samlp|org|u","email":"u@example.com","email_verified":false}`, want: interfaces.ErrEmailNotVerified, asked: 1},
		"userinfo says not verified as text":          {userinfo: `{"sub":"samlp|org|u","email":"u@example.com","email_verified":"false"}`, want: interfaces.ErrEmailNotVerified, asked: 1},
		"userinfo with an unknown email_verified":     {userinfo: `{"sub":"samlp|org|u","email":"u@example.com","email_verified":{"a":1}}`, want: interfaces.ErrEmailNotVerified, asked: 1},
		"userinfo gives another address":              {userinfo: `{"sub":"samlp|org|u","email":"other@example.com","email_verified":true}`, want: interfaces.ErrEmailMismatch, asked: 1},
		"userinfo gives no address":                   {userinfo: `{"sub":"samlp|org|u","email_verified":true}`, want: interfaces.ErrEmailMismatch, asked: 1},
		"userinfo gives a look-alike address":         {userinfo: `{"sub":"samlp|org|u","email":"u@\u0435xample.com","email_verified":true}`, want: interfaces.ErrEmailMismatch, asked: 1},
		"userinfo address wins over the token's":      {token: interfaces.Login{Email: "u@example.com"}, userinfo: `{"sub":"samlp|org|u","email":"other@example.com","email_verified":true}`, want: interfaces.ErrEmailMismatch, asked: 1},
		"userinfo completes a token without a claim":  {token: interfaces.Login{Email: "u@example.com"}, userinfo: `{"sub":"samlp|org|u"}`, asked: 1},
		"userinfo does not hide a claim of the token": {token: interfaces.Login{EmailVerified: lo.ToPtr(false)}, userinfo: `{"sub":"samlp|org|u","email":"u@example.com"}`, want: interfaces.ErrEmailNotVerified, asked: 1},
		"userinfo for another sub":                    {userinfo: `{"sub":"samlp|org|other","email":"u@example.com","email_verified":true}`, internal: true, asked: 1},
		"userinfo without a sub":                      {userinfo: `{"email":"u@example.com","email_verified":true}`, internal: true, asked: 1},
		"userinfo with an error that repeats a token": {userinfo: `{"error":"bad ` + checkToken + `"}`, internal: true, asked: 1},
		"userinfo that is not JSON":                   {userinfo: checkToken, internal: true, asked: 1},
		"issuer refuses the token":                    {status: http.StatusUnauthorized, want: interfaces.ErrSignInAgain, asked: 1},
		"issuer refuses the token's scope":            {status: http.StatusForbidden, want: interfaces.ErrSignInAgain, asked: 1},
		"issuer is over its limit":                    {status: http.StatusTooManyRequests, internal: true, asked: 1},
		"issuer fails":                                {status: http.StatusBadGateway, internal: true, asked: 1},
		"no userinfo, token without email_verified":   {noUserinfo: true, token: interfaces.Login{Email: "u@example.com"}},
		"no userinfo, token without an address":       {noUserinfo: true, want: interfaces.ErrEmailMismatch},
		"no userinfo, token says not verified":        {noUserinfo: true, token: interfaces.Login{EmailVerified: lo.ToPtr(false), Email: "u@example.com"}, want: interfaces.ErrEmailNotVerified},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			logs := captureAnonMailLog(t)
			iss := newFakeIssuer(t, !tc.noUserinfo, answer(max(tc.status, http.StatusOK), tc.userinfo))
			f, login := newEmailCheckFixture(t, iss)
			login.Email, login.EmailVerified = tc.token.Email, tc.token.EmailVerified

			err := f.acceptTos(login)

			switch {
			case tc.internal:
				require.Error(t, err)
				assert.True(t, rerror.IsInternal(err), err)
			case tc.want != nil:
				assert.ErrorIs(t, err, tc.want)
			default:
				assert.NoError(t, err)
			}
			if err != nil {
				assert.Empty(t, f.records(t))
				assert.NotContains(t, err.Error(), checkToken)
			} else {
				assert.Len(t, f.records(t), 1)
			}
			assert.NotContains(t, logs.String(), checkToken)
			assert.Equal(t, tc.asked, iss.userinfoRequests.Load())

			u, err := f.repos.User.FindByID(context.Background(), f.uid)
			require.NoError(t, err)
			assert.Nil(t, u.Verification(), "the answer is not stored")
		})
	}
}

func TestPolicy_AcceptWithTheStoredFlag(t *testing.T) {
	iss := newFakeIssuer(t, true, answer(http.StatusInternalServerError, ""))
	f, login := newEmailCheckFixture(t, iss)
	f.setUser(t, checkSub, user.VerificationFrom("", time.Time{}, true))

	assert.NoError(t, f.acceptTos(login))
	assert.Zero(t, iss.discoveryRequests.Load())
}

func TestPolicy_AcceptWithAPasswordOfAccountsUsesOnlyTheStoredFlag(t *testing.T) {
	iss := newFakeIssuer(t, true, answer(http.StatusOK, `{"sub":"reearth|u","email":"u@example.com","email_verified":true}`))
	f, login := newEmailCheckFixture(t, iss)
	login.Sub = "reearth|u"

	for name, v := range map[string]*user.Verification{"no verification": nil, "link not used": user.NewVerification()} {
		f.setUser(t, login.Sub, v)
		for _, claims := range []interfaces.Login{{}, {Email: "u@example.com"}, {Email: "u@example.com", EmailVerified: lo.ToPtr(true)}} {
			login.Email, login.EmailVerified = claims.Email, claims.EmailVerified
			assert.ErrorIs(t, f.acceptTos(login), interfaces.ErrEmailNotVerified, name)
		}
	}
	assert.Empty(t, f.records(t))
	assert.Zero(t, iss.discoveryRequests.Load())

	f.setUser(t, login.Sub, user.VerificationFrom("", time.Time{}, true))
	assert.NoError(t, f.acceptTos(login))
}

func TestPolicy_AcceptRefusesALoginThatIsNotTheUsers(t *testing.T) {
	iss := newFakeIssuer(t, true, answer(http.StatusOK, `{"sub":"samlp|org|u","email":"u@example.com","email_verified":true}`))
	f, login := newEmailCheckFixture(t, iss)
	login.Email, login.EmailVerified = "u@example.com", lo.ToPtr(true)

	for name, change := range map[string]func(*interfaces.Login){
		"no login":           func(l *interfaces.Login) { *l = interfaces.Login{} },
		"no token":           func(l *interfaces.Login) { l.Token = "" },
		"issuer not allowed": func(l *interfaces.Login) { l.Issuer = "https://other.example.com" },
		"sub of another":     func(l *interfaces.Login) { l.Sub = "samlp|org|other" },
	} {
		l := login
		change(&l)
		assert.ErrorIs(t, f.acceptTos(l), interfaces.ErrSignInAgain, name)
	}
	assert.Empty(t, f.records(t))
	assert.Zero(t, iss.discoveryRequests.Load())
}

func TestPolicy_AcceptGivesUpOnASlowIssuer(t *testing.T) {
	release := make(chan struct{})
	iss := newFakeIssuer(t, true, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	t.Cleanup(func() { close(release) })
	f, login := newEmailCheckFixture(t, iss)
	assert.Equal(t, 3*time.Second, f.policy.emails.timeout)
	f.policy.emails.timeout = 50 * time.Millisecond

	start := time.Now()
	err := f.acceptTos(login)
	assert.True(t, rerror.IsInternal(err), err)
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.Empty(t, f.records(t))
}

func TestPolicy_AcceptWhenTheIssuerIsDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	f, login := newEmailCheckFixture(t, &fakeIssuer{url: srv.URL})

	err := f.acceptTos(login)
	assert.True(t, rerror.IsInternal(err), err)
	assert.Empty(t, f.records(t))
}

func TestPolicy_AcceptLimitsAndCachesIssuerCalls(t *testing.T) {
	iss := newFakeIssuer(t, true, answer(http.StatusOK, `{"sub":"samlp|org|u","email":"u@example.com","email_verified":false}`))
	f, login := newEmailCheckFixture(t, iss)
	left := 2
	f.policy.emails.config.AllowIssuerCall = func(_ context.Context, uid user.ID) bool {
		assert.Equal(t, f.uid, uid)
		left--
		return left >= 0
	}

	assert.ErrorIs(t, f.acceptTos(login), interfaces.ErrEmailNotVerified)
	assert.ErrorIs(t, f.acceptTos(login), interfaces.ErrEmailNotVerified)
	assert.ErrorIs(t, f.acceptTos(login), interfaces.ErrTooManyEmailChecks)
	assert.Equal(t, int32(1), iss.discoveryRequests.Load())
	assert.Equal(t, int32(2), iss.userinfoRequests.Load())

	login.Email, login.EmailVerified = "u@example.com", lo.ToPtr(true)
	assert.NoError(t, f.acceptTos(login), "the token decides without the issuer")
}

func TestPolicy_AcceptOfAHeldVersionMakesNoCheck(t *testing.T) {
	iss := newFakeIssuer(t, true, answer(http.StatusInternalServerError, ""))
	f, login := newEmailCheckFixture(t, iss)
	require.NoError(t, f.repos.PolicyAcceptance.InsertIfAbsent(context.Background(),
		[]legal.Acceptance{{AcceptedAt: f.clock, Client: testClient, Ref: tosRef("1.0.0"), UserID: f.uid}}))

	assert.NoError(t, f.acceptTos(login))
	assert.Zero(t, iss.discoveryRequests.Load())
}

func TestSignupAndFindOrCreate_ReadAnyEmailVerified(t *testing.T) {
	for _, v := range []string{`true`, `"true"`, `"yes"`, `1`, `null`, `{}`, `[]`} {
		iss := newFakeIssuer(t, true, answer(http.StatusOK, `{"sub":"samlp|org|u","email":"u@example.com","email_verified":`+v+`}`))
		uc := &User{allowedISS: []string{iss.url}}
		ui, err := uc.getUserInfoFromISS(context.Background(), iss.url, checkToken)
		require.NoError(t, err, v)
		assert.Equal(t, "u@example.com", ui.Email, v)
	}
}

func writeBody(body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { _, _ = w.Write([]byte(body)) }
}

func TestPolicy_AcceptBelievesOnlyTheIssuersOwnDiscoveryDocument(t *testing.T) {
	const verified = `{"sub":"samlp|org|u","email":"u@example.com","email_verified":true}`
	for name, body := range map[string]string{
		"empty object":                  `{}`,
		"null":                          `null`,
		"error document":                `{"error":"busy"}`,
		"another issuer":                `{"issuer":"https://other.example.com","jwks_uri":"https://other.example.com/jwks"}`,
		"another issuer with userinfo":  `{"issuer":"https://other.example.com","jwks_uri":"x","userinfo_endpoint":"ISS/me"}`,
		"error that names the issuer":   `{"issuer":"ISS","error":"busy"}`,
		"another path of the same host": `{"issuer":"ISS/tenant","jwks_uri":"ISS/jwks"}`,
	} {
		t.Run(name, func(t *testing.T) {
			iss := newFakeIssuer(t, true, answer(http.StatusOK, verified))
			f, login := newEmailCheckFixture(t, iss)
			login.Email = "u@example.com"
			iss.discovery = writeBody(strings.ReplaceAll(body, "ISS", iss.url))

			err := f.acceptTos(login)
			require.Error(t, err)
			assert.True(t, rerror.IsInternal(err), err)
			assert.Empty(t, f.records(t))
			assert.Zero(t, iss.userinfoRequests.Load())

			iss.discovery = nil
			assert.NoError(t, f.acceptTos(login), "a bad answer is not kept")
			assert.Equal(t, int32(2), iss.discoveryRequests.Load())
			assert.Equal(t, int32(1), iss.userinfoRequests.Load())
		})
	}
}

func TestPolicy_AcceptIgnoresATrailingSlashOfTheIssuer(t *testing.T) {
	iss := newFakeIssuer(t, true, answer(http.StatusOK, `{"sub":"samlp|org|u","email":"u@example.com","email_verified":true}`))
	f, login := newEmailCheckFixture(t, iss)
	iss.discovery = writeBody(`{"issuer":"` + iss.url + `/","jwks_uri":"x","userinfo_endpoint":"` + iss.url + `/me"}`)

	assert.NoError(t, f.acceptTos(login))
}

func TestPolicy_AcceptKeepsAnIssuerWithoutUserinfoForAShorterTime(t *testing.T) {
	for name, tc := range map[string]struct {
		hasUserinfo bool
		ttl         time.Duration
	}{
		"with userinfo":    {hasUserinfo: true, ttl: time.Hour},
		"without userinfo": {ttl: 5 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			iss := newFakeIssuer(t, tc.hasUserinfo, answer(http.StatusOK, `{"sub":"samlp|org|u","email":"u@example.com","email_verified":false}`))
			f, login := newEmailCheckFixture(t, iss)
			now := time.Now()
			f.policy.emails.now = func() time.Time { return now }

			_ = f.acceptTos(login)
			now = now.Add(tc.ttl - time.Second)
			_ = f.acceptTos(login)
			assert.Equal(t, int32(1), iss.discoveryRequests.Load())
			now = now.Add(time.Second)
			_ = f.acceptTos(login)
			assert.Equal(t, int32(2), iss.discoveryRequests.Load())
		})
	}
}

func TestPolicy_AcceptFollowsNoRedirect(t *testing.T) {
	const verified = `{"sub":"samlp|org|u","email":"u@example.com","email_verified":true}`
	other := newFakeIssuer(t, true, answer(http.StatusOK, verified))

	t.Run("discovery", func(t *testing.T) {
		iss := newFakeIssuer(t, true, answer(http.StatusOK, verified))
		f, login := newEmailCheckFixture(t, iss)
		other.discovery = writeBody(`{"issuer":"` + iss.url + `","jwks_uri":"x","userinfo_endpoint":"` + other.url + `/me"}`)
		iss.discovery = func(w http.ResponseWriter) {
			w.Header().Set("Location", other.url+"/.well-known/openid-configuration")
			w.WriteHeader(http.StatusFound)
		}
		err := f.acceptTos(login)
		assert.True(t, rerror.IsInternal(err), err)
		assert.Empty(t, f.records(t))
	})
	t.Run("userinfo", func(t *testing.T) {
		iss := newFakeIssuer(t, true, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.url+"/me", http.StatusTemporaryRedirect)
		})
		f, login := newEmailCheckFixture(t, iss)
		err := f.acceptTos(login)
		assert.True(t, rerror.IsInternal(err), err)
		assert.Empty(t, f.records(t))
	})
	assert.Zero(t, other.discoveryRequests.Load())
	assert.Zero(t, other.userinfoRequests.Load())
}

func TestUserinfoEndpointOf_NeedsHTTPS(t *testing.T) {
	tests := []struct {
		iss, endpoint string
		ok            bool
	}{
		{iss: "https://idp.example.com", endpoint: "https://api.example.net/me", ok: true},
		{iss: "https://idp.example.com", endpoint: "http://idp.example.com/me"},
		{iss: "https://idp.example.com", endpoint: "//idp.example.com/me"},
		{iss: "https://idp.example.com", endpoint: "/me"},
		{iss: "https://idp.example.com", endpoint: "https:///me"},
		{iss: "http://localhost:8080", endpoint: "http://localhost:8080/me", ok: true},
		{iss: "http://localhost:8080", endpoint: "https://localhost/me", ok: true},
		{iss: "http://localhost:8080", endpoint: "ftp://localhost/me"},
	}
	for _, tt := range tests {
		_, err := OpenIDConfiguration{Issuer: tt.iss, UserinfoEndpoint: tt.endpoint}.userinfoEndpointOf(tt.iss)
		assert.Equal(t, tt.ok, err == nil, "%s from %s", tt.endpoint, tt.iss)
	}
}

func TestPolicy_AcceptLogsAMissingAddressApartFromAMismatch(t *testing.T) {
	const line = "issuer gave no email address"
	for body, want := range map[string]bool{
		`{"sub":"samlp|org|u"}`:                             true,
		`{"sub":"samlp|org|u","email":"other@example.com"}`: false,
	} {
		logs := captureAnonMailLog(t)
		f, login := newEmailCheckFixture(t, newFakeIssuer(t, true, answer(http.StatusOK, body)))
		assert.ErrorIs(t, f.acceptTos(login), interfaces.ErrEmailMismatch)
		assert.Equal(t, want, strings.Contains(logs.String(), line), body)
		assert.NotContains(t, logs.String(), "@example.com")
		if want {
			assert.Contains(t, logs.String(), f.uid.String())
		}
	}
}

func TestSameEmail(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"u@example.com", "U@Example.COM", true},
		{"", "", false},
		{"", "u@example.com", false},
		{"k@example.com", "\u212a@example.com", false},
		{"s@example.com", "\u017f@example.com", false},
		{"\u03c3@example.com", "\u03c2@example.com", false},
		{"\u00b5@example.com", "\u03bc@example.com", false},
		{"\u00e9@example.com", "\u00c9@example.com", false},
		{"\u00e9@example.com", "\u00e9@Example.com", true},
		{"[@example.com", "{@example.com", false},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, sameEmail(tt.a, tt.b), "%q %q", tt.a, tt.b)
	}
}
