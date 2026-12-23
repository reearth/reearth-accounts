package interactor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		conf := map[string]string{"issuer": i.url}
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
		"userinfo gives a look-alike address":         {userinfo: `{"sub":"samlp|org|u","email":"u@example.com\u017f","email_verified":true}`, want: interfaces.ErrEmailMismatch, asked: 1},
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
		"no token":           func(l *interfaces.Login) { *l = interfaces.Login{} },
		"issuer not allowed": func(l *interfaces.Login) { l.Issuer = "https://other.example.com" },
		"sub of another":     func(l *interfaces.Login) { l.Sub = "samlp|org|other" },
	} {
		l := login
		change(&l)
		assert.ErrorIs(t, f.acceptTos(l), interfaces.ErrEmailNotVerified, name)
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
