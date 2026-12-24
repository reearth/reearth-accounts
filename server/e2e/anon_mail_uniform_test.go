package e2e

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/mongox/mongotest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type repoBackend struct {
	name string
	open func(t *testing.T) func(t *testing.T) *repo.Container
}

var anonMailBackends = []repoBackend{
	{name: "memory", open: func(*testing.T) func(*testing.T) *repo.Container {
		return func(*testing.T) *repo.Container { return memory.New() }
	}},
	{name: "mongo", open: func(t *testing.T) func(*testing.T) *repo.Container {
		connect := mongotest.Connect(t)
		return func(t *testing.T) *repo.Container {
			r, err := mongorepo.New(context.Background(), connect(t), false, false, nil)
			require.NoError(t, err)
			return r
		}
	}},
}

const (
	anonPasswordEmail   = "password@anon-mail.e2e"
	anonSSOEmail        = "sso@anon-mail.e2e"
	anonUnknownEmail    = "nobody@anon-mail.e2e"
	anonUnverifiedEmail = "unverified@anon-mail.e2e"
	anonSAMLEmail       = "saml@anon-mail.e2e"
)

var (
	anonPasswordUser   = id.NewUserID()
	anonSSOUser        = id.NewUserID()
	anonUnverifiedUser = id.NewUserID()
	anonSAMLUser       = id.NewUserID()
)

func seedAnonMailUsers(ctx context.Context, r *repo.Container) error {
	verified := user.VerificationFrom("code", time.Now().Add(time.Hour), true)
	expired := user.VerificationFrom("code", time.Time{}, false)
	for _, u := range []*user.User{
		user.New().ID(anonPasswordUser).Workspace(id.NewWorkspaceID()).Name("password").Email(anonPasswordEmail).
			Auths([]user.Auth{*user.ReearthSub(anonPasswordUser.String())}).Verification(verified).MustBuild(),
		user.New().ID(anonSSOUser).Workspace(id.NewWorkspaceID()).Name("sso").Email(anonSSOEmail).
			Auths([]user.Auth{{Provider: user.ProviderAuth0, Sub: "auth0|anon-sso"}}).Verification(verified).MustBuild(),
		user.New().ID(anonUnverifiedUser).Workspace(id.NewWorkspaceID()).Name("unverified").Email(anonUnverifiedEmail).
			Auths([]user.Auth{{Provider: user.ProviderAuth0, Sub: "auth0|anon-unverified"}}).Verification(expired).MustBuild(),
		user.New().ID(anonSAMLUser).Workspace(id.NewWorkspaceID()).Name("saml").Email(anonSAMLEmail).
			Auths([]user.Auth{user.AuthFrom("samlp|org|anon")}).MustBuild(),
	} {
		if err := r.User.Save(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

type resendRecorder struct {
	err   error
	lock  sync.Mutex
	users []id.UserID
}

func (a *resendRecorder) ResendVerificationEmail(_ context.Context, t gateway.VerificationTarget) error {
	a.lock.Lock()
	defer a.lock.Unlock()
	a.users = append(a.users, t.UserID)
	return a.err
}

func (a *resendRecorder) resends() []id.UserID {
	a.lock.Lock()
	defer a.lock.Unlock()
	return append([]id.UserID{}, a.users...)
}

func (*resendRecorder) DisableMFA(context.Context, string) error { return nil }
func (*resendRecorder) EnableMFA(context.Context, string) (string, error) {
	return "", nil
}
func (*resendRecorder) GetMFAStatus(context.Context, string) (gateway.MFAStatus, error) {
	return gateway.MFAStatus{}, nil
}
func (*resendRecorder) GetUser(context.Context, string) (gateway.AuthenticatorUser, error) {
	return gateway.AuthenticatorUser{}, nil
}
func (*resendRecorder) RegenerateMFARecoveryCode(context.Context, string) (string, error) {
	return "", nil
}
func (*resendRecorder) UpdateUser(context.Context, gateway.AuthenticatorUpdateUserParam) (gateway.AuthenticatorUser, error) {
	return gateway.AuthenticatorUser{}, nil
}

type anonMailOp struct {
	field    string
	restPath string
}

type anonMailCase struct {
	name     string
	email    string
	failing  bool
	mailedTo map[string]id.UserID
	resentTo map[string]id.UserID
}

func TestAnonMailRequests_SameAnswerForEveryEmail(t *testing.T) {
	ops := []anonMailOp{
		{field: "startPasswordReset", restPath: "/api/users/password-reset/start"},
		{field: "createVerification", restPath: "/api/users/verifications"},
	}
	cases := []anonMailCase{
		{name: "unknown email", email: anonUnknownEmail},
		{name: "verified SSO-only account", email: anonSSOEmail},
		{
			name:     "verified password account",
			email:    anonPasswordEmail,
			mailedTo: map[string]id.UserID{"startPasswordReset": anonPasswordUser},
		},
		{
			name:     "unverified Auth0 account",
			email:    anonUnverifiedEmail,
			resentTo: map[string]id.UserID{"createVerification": anonUnverifiedUser},
		},
		{
			name:     "SAML account without a verification",
			email:    anonSAMLEmail,
			resentTo: map[string]id.UserID{"createVerification": anonSAMLUser},
		},
		{
			name:     "password account with the mailer failing",
			email:    anonPasswordEmail,
			failing:  true,
			mailedTo: map[string]id.UserID{"startPasswordReset": anonPasswordUser},
		},
		{
			name:     "unverified Auth0 account with the IdP failing",
			email:    anonUnverifiedEmail,
			failing:  true,
			resentTo: map[string]id.UserID{"createVerification": anonUnverifiedUser},
		},
	}

	for _, b := range anonMailBackends {
		t.Run(b.name, func(t *testing.T) {
			newRepos := b.open(t)
			logs := captureLogs(t)
			for _, op := range ops {
				for _, surface := range []string{"GraphQL", "REST"} {
					t.Run(op.field+" over "+surface, func(t *testing.T) {
						var unknown string
						for _, c := range cases {
							t.Run(c.name, func(t *testing.T) {
								status, body, mails, resends := runAnonMailCase(t, newRepos(t), op, surface, c)
								if c.email == anonUnknownEmail {
									unknown = body
									assert.Equal(t, http.StatusOK, status, body)
									assertSucceeded(t, op, surface, body)
								} else {
									require.NotEmpty(t, unknown, "the unknown-email case must run first")
									assert.Equal(t, http.StatusOK, status, body)
									assert.Equal(t, unknown, body)
								}
								assertSentTo(t, mails, c.mailedTo, op.field)
								assertSentTo(t, resends, c.resentTo, op.field)
							})
						}
					})
				}
			}
			for _, email := range []string{anonPasswordEmail, anonSSOEmail, anonUnknownEmail, anonUnverifiedEmail, anonSAMLEmail} {
				assert.NotContains(t, logs.String(), email, "logs must not carry the requested email")
			}
		})
	}
}

func runAnonMailCase(t *testing.T, r *repo.Container, op anonMailOp, surface string, c anonMailCase) (int, string, []id.UserID, []id.UserID) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, seedAnonMailUsers(ctx, r))

	m := &mailprovider.Mock{}
	idp := &resendRecorder{}
	if c.failing {
		m.Err = errors.New("mail provider unavailable")
		idp.err = errors.New("idp unavailable")
	}
	e := StartServerWithGateway(t, &app.Config{}, r, &gateway.Container{
		Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: idp},
		Mail:           m,
	})

	var res *http.Response
	var body string
	if surface == "GraphQL" {
		resp := e.POST("/api/graphql").
			WithJSON(GraphQLRequest{
				Query:     `mutation($email: String!) { ` + op.field + `(input: {email: $email}) }`,
				Variables: map[string]any{"email": c.email},
			}).
			Expect()
		res, body = resp.Raw(), resp.Body().Raw()
	} else {
		resp := e.POST(op.restPath).WithJSON(map[string]any{"email": c.email}).Expect()
		res, body = resp.Raw(), resp.Body().Raw()
	}

	var mailed []id.UserID
	for _, env := range m.Envelopes() {
		if uid := env.To.UserID(); uid != nil && env.Message.Kind() == mail.KindPasswordReset {
			mailed = append(mailed, *uid)
		}
	}
	return res.StatusCode, strings.TrimSpace(body), mailed, idp.resends()
}

func assertSucceeded(t *testing.T, op anonMailOp, surface, body string) {
	t.Helper()
	if surface == "GraphQL" {
		assert.JSONEq(t, `{"data":{"`+op.field+`":true}}`, body)
		return
	}
	assert.JSONEq(t, `{"success":true}`, body)
}

func assertSentTo(t *testing.T, got []id.UserID, wantByOp map[string]id.UserID, op string) {
	t.Helper()
	want, ok := wantByOp[op]
	if !ok {
		assert.Empty(t, got)
		return
	}
	assert.Equal(t, []id.UserID{want}, got)
}
