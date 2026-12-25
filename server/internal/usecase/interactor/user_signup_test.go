package interactor

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"golang.org/x/text/language"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	accountmemory "github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/util"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUser_Signup(t *testing.T) {
	user.DefaultPasswordEncoder = &user.NoopPasswordEncoder{}
	uid := id.NewUserID()
	tid := id.NewWorkspaceID()
	mocktime := time.Time{}
	mockcode := "CODECODE"

	tests := []struct {
		name             string
		signupSecret     string
		authSrvUIDomain  string
		createUserBefore *user.User
		args             interfaces.SignupParam
		wantUser         func(u *user.User) *user.User
		wantWorkspace    *workspace.Workspace
		wantMailTo       mail.Recipient
		wantMailSubject  string
		wantMailContent  string
		wantError        error
	}{
		{
			name:            "duplicate user alias",
			signupSecret:    "",
			authSrvUIDomain: "",
			createUserBefore: user.New().
				ID(uid).
				Workspace(tid).
				Name("NAME").
				Alias("NAME").
				Email("aaa@bbb.com").
				MustBuild(),
			args: interfaces.SignupParam{
				Email:       "other@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				UserID:      &uid,
				WorkspaceID: &tid,
			},
			wantUser:      nil,
			wantWorkspace: nil,
			wantError:     interfaces.ErrUserAlreadyExists,
		},
		{
			name:             "duplicate workspace alias - memory repo allows",
			signupSecret:     "",
			authSrvUIDomain:  "",
			createUserBefore: nil,
			args: interfaces.SignupParam{
				Email:       "unique@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				UserID:      &uid,
				WorkspaceID: &tid,
			},
			wantUser: func(u *user.User) *user.User {
				return user.New().
					ID(uid).
					Workspace(tid).
					Name("NAME").
					Alias("NAME").
					Auths(u.Auths()).
					Metadata(*u.Metadata()).
					Email("unique@bbb.com").
					PasswordPlainText("PAss00!!").
					Verification(user.VerificationFrom(mockcode, mocktime.Add(24*time.Hour), false)).
					MustBuild()
			},
			wantWorkspace: workspace.New().
				ID(tid).
				Name("NAME").
				Alias("NAME").
				Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, Disabled: false, InvitedBy: uid}}).
				Personal(true).
				MustBuild(),
			wantMailTo:      mail.ToUser(uid, "unique@bbb.com", "NAME"),
			wantMailSubject: "email verification",
			wantMailContent: "/?user-verification-token=CODECODE",
			wantError:       nil,
		},
		{
			name:            "without secret",
			signupSecret:    "",
			authSrvUIDomain: "https://reearth.io",
			args: interfaces.SignupParam{
				Email:       "aaa@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				UserID:      &uid,
				WorkspaceID: &tid,
			},
			wantUser: func(u *user.User) *user.User {
				return user.New().
					ID(uid).
					Workspace(tid).
					Name("NAME").
					Alias("NAME").
					Auths(u.Auths()).
					Metadata(*u.Metadata()).
					Email("aaa@bbb.com").
					PasswordPlainText("PAss00!!").
					Verification(user.VerificationFrom(mockcode, mocktime.Add(24*time.Hour), false)).
					MustBuild()
			},
			wantWorkspace: workspace.New().
				ID(tid).
				Name("NAME").
				Alias("NAME").
				Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, Disabled: false, InvitedBy: uid}}).
				Personal(true).
				MustBuild(),
			wantMailTo:      mail.ToUser(uid, "aaa@bbb.com", "NAME"),
			wantMailSubject: "email verification",
			wantMailContent: "https://reearth.io/?user-verification-token=CODECODE",
			wantError:       nil,
		},
		{
			name:            "existing but not valdiated user",
			signupSecret:    "",
			authSrvUIDomain: "",
			createUserBefore: user.New().
				ID(uid).
				Workspace(tid).
				Name("NAME").
				Email("aaa@bbb.com").
				MustBuild(),
			args: interfaces.SignupParam{
				Email:       "aaa@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				UserID:      &uid,
				WorkspaceID: &tid,
			},
			wantUser:      nil,
			wantWorkspace: nil,
			wantError:     interfaces.ErrUserAlreadyExists,
		},
		{
			name:            "existing and valdiated user",
			signupSecret:    "",
			authSrvUIDomain: "",
			createUserBefore: user.New().
				ID(uid).
				Workspace(tid).
				Email("aaa@bbb.com").
				Name("NAME").
				Verification(user.VerificationFrom(mockcode, mocktime, true)).
				MustBuild(),
			args: interfaces.SignupParam{
				Email:       "aaa@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				UserID:      &uid,
				WorkspaceID: &tid,
			},
			wantUser:      nil,
			wantWorkspace: nil,
			wantError:     interfaces.ErrUserAlreadyExists,
		},
		{
			name:            "without secret 2",
			signupSecret:    "",
			authSrvUIDomain: "",
			args: interfaces.SignupParam{
				Email:       "aaa@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				Secret:      lo.ToPtr("hogehoge"),
				UserID:      &uid,
				WorkspaceID: &tid,
			},
			wantUser: func(u *user.User) *user.User {
				return user.New().
					ID(uid).
					Workspace(tid).
					Name("NAME").
					Alias("NAME").
					Auths(u.Auths()).
					Metadata(*u.Metadata()).
					Email("aaa@bbb.com").
					PasswordPlainText("PAss00!!").
					Verification(user.VerificationFrom(mockcode, mocktime.Add(24*time.Hour), false)).
					MustBuild()
			},
			wantWorkspace: workspace.New().
				ID(tid).
				Name("NAME").
				Alias("NAME").
				Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, Disabled: false, InvitedBy: uid}}).
				Personal(true).
				MustBuild(),
			wantMailTo:      mail.ToUser(uid, "aaa@bbb.com", "NAME"),
			wantMailSubject: "email verification",
			wantMailContent: "/?user-verification-token=CODECODE",
			wantError:       nil,
		},
		{
			name:            "with secret",
			signupSecret:    "SECRET",
			authSrvUIDomain: "",
			args: interfaces.SignupParam{
				Email:       "aaa@bbb.com",
				Name:        "NAME",
				Password:    "PAss00!!",
				Secret:      lo.ToPtr("SECRET"),
				UserID:      &uid,
				WorkspaceID: &tid,
				Lang:        &language.Japanese,
				Theme:       user.ThemeDark.Ref(),
			},
			wantUser: func(u *user.User) *user.User {
				metadata := user.NewMetadata()
				metadata.LangFrom(language.Japanese.String())
				metadata.SetTheme(user.ThemeDark)

				return user.New().
					ID(uid).
					Workspace(tid).
					Name("NAME").
					Alias("NAME").
					Auths(u.Auths()).
					Email("aaa@bbb.com").
					PasswordPlainText("PAss00!!").
					Metadata(metadata).
					Verification(user.VerificationFrom(mockcode, mocktime.Add(24*time.Hour), false)).
					MustBuild()
			},
			wantWorkspace: workspace.New().
				ID(tid).
				Name("NAME").
				Alias("NAME").
				Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, Disabled: false, InvitedBy: uid}}).
				Personal(true).
				MustBuild(),
			wantMailTo:      mail.ToUser(uid, "aaa@bbb.com", "NAME"),
			wantMailSubject: "【Re:Earth】メールアドレスの確認",
			wantMailContent: "/?user-verification-token=CODECODE",
			wantError:       nil,
		},
		{
			name:            "invalid secret",
			signupSecret:    "SECRET",
			authSrvUIDomain: "",
			args: interfaces.SignupParam{
				Email:    "aaa@bbb.com",
				Name:     "NAME",
				Password: "PAss00!!",
				Secret:   lo.ToPtr("SECRET!"),
			},
			wantError: interfaces.ErrSignupInvalidSecret,
		},
		{
			name:            "invalid secret 2",
			signupSecret:    "SECRET",
			authSrvUIDomain: "",
			args: interfaces.SignupParam{
				Email:    "aaa@bbb.com",
				Name:     "NAME",
				Password: "PAss00!!",
			},
			wantError: interfaces.ErrSignupInvalidSecret,
		},
		{
			name: "invalid email",
			args: interfaces.SignupParam{
				Email:    "aaa",
				Name:     "NAME",
				Password: "PAss00!!",
			},
			wantError: user.ErrInvalidEmail,
		},
		{
			name: "invalid password",
			args: interfaces.SignupParam{
				Email:    "aaa@bbb.com",
				Name:     "NAME",
				Password: "PAss00",
			},
			wantError: user.ErrPasswordLength,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			// t.Parallel() cannot be used because Now and GenerateVerificationCode are mocked

			defer util.MockNow(mocktime)()
			defer user.MockGenerateVerificationCode(mockcode)()

			ctx := context.Background()
			r := accountmemory.New()

			// Create required roles for signup
			selfRole := role.New().NewID().Name(interfaces.RoleSelf).MustBuild()
			ownerRole := role.New().NewID().Name(role.RoleOwner.String()).MustBuild()
			assert.NoError(t, r.Role.Save(ctx, *selfRole))
			assert.NoError(t, r.Role.Save(ctx, *ownerRole))

			if tt.createUserBefore != nil {
				assert.NoError(t, r.User.Save(ctx, tt.createUserBefore))
			}

			m := &mailprovider.Mock{}
			g := &gateway.Container{Mail: m, MailRenderer: testMailRenderer}
			uc := NewUser(r, g, nil, tt.signupSecret, tt.authSrvUIDomain)
			u, err := uc.Signup(ctx, tt.args)

			if tt.wantUser != nil {
				expectedUser := tt.wantUser(u)
				assert.NotNil(t, u)
				assert.Equal(t, expectedUser.ID(), u.ID())
				assert.Equal(t, expectedUser.Name(), u.Name())
				assert.Equal(t, expectedUser.Alias(), u.Alias())
				assert.Equal(t, expectedUser.Email(), u.Email())
				assert.Equal(t, expectedUser.Workspace(), u.Workspace())
				assert.Equal(t, expectedUser.Auths(), u.Auths())
				assert.Equal(t, expectedUser.Metadata(), u.Metadata())
				assert.Equal(t, expectedUser.Verification(), u.Verification())
				assert.NotZero(t, u.UpdatedAt(), "updatedAt should be set")
			} else {
				assert.Nil(t, u)
			}

			var ws *workspace.Workspace
			if u != nil {
				ws, _ = r.Workspace.FindByID(ctx, u.Workspace())
			}
			if tt.wantWorkspace != nil {
				assert.NotNil(t, ws)
				assert.Equal(t, tt.wantWorkspace.ID(), ws.ID())
				assert.Equal(t, tt.wantWorkspace.Name(), ws.Name())
				assert.Equal(t, tt.wantWorkspace.Alias(), ws.Alias())
				assert.Equal(t, tt.wantWorkspace.Members(), ws.Members())
				assert.NotZero(t, ws.UpdatedAt(), "updatedAt should be set")
			} else {
				assert.Nil(t, ws)
			}

			assert.Equal(t, tt.wantError, err)

			mails := m.Envelopes()
			if tt.wantMailSubject == "" {
				assert.Empty(t, mails)
			} else {
				assert.Equal(t, 1, len(mails))
				assert.Equal(t, mail.KindVerification, mails[0].Message.Kind())
				assert.Equal(t, tt.wantMailSubject, mails[0].Message.Subject())
				assert.Equal(t, tt.wantMailTo, mails[0].To)
				assert.Contains(t, mails[0].Message.Text(), tt.wantMailContent)
			}
		})
	}
}

func TestUser_Signup_MailLanguage(t *testing.T) {
	user.DefaultPasswordEncoder = &user.NoopPasswordEncoder{}
	defer user.MockGenerateVerificationCode("CODECODE")()

	tests := []struct {
		name        string
		lang        *language.Tag
		wantSubject string
		wantText    string
	}{
		{"ja", &language.Japanese, "【Re:Earth】メールアドレスの確認", "メールアドレスを確認してください"},
		{"ja-JP", lo.ToPtr(language.MustParse("ja-JP")), "【Re:Earth】メールアドレスの確認", "メールアドレスを確認してください"},
		{"en", &language.English, "email verification", "Please verify your email address"},
		{"no lang", nil, "email verification", "Please verify your email address"},
		{"fr", &language.French, "email verification", "Please verify your email address"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := accountmemory.New()
			assert.NoError(t, r.Role.Save(ctx, *role.New().NewID().Name(interfaces.RoleSelf).MustBuild()))
			assert.NoError(t, r.Role.Save(ctx, *role.New().NewID().Name(role.RoleOwner.String()).MustBuild()))

			m := &mailprovider.Mock{}
			uc := NewUser(r, &gateway.Container{Mail: m, MailRenderer: testMailRenderer}, nil, "", "https://auth.example.com")
			_, err := uc.Signup(ctx, interfaces.SignupParam{
				Email:    "lang@example.com",
				Lang:     tt.lang,
				Name:     "NAME",
				Password: "PAss00!!",
			})
			assert.NoError(t, err)

			mails := m.Envelopes()
			if assert.Len(t, mails, 1) {
				assert.Equal(t, tt.wantSubject, mails[0].Message.Subject())
				assert.Contains(t, mails[0].Message.Text(), tt.wantText)
				assert.Contains(t, mails[0].Message.Text(), "https://auth.example.com/?user-verification-token=CODECODE")
				assert.Contains(t, mails[0].Message.HTML(), `href="https://auth.example.com/?user-verification-token=CODECODE"`)
			}
		})
	}
}

func TestGetOpenIDConfiguration(t *testing.T) {
	tests := []struct {
		name       string
		handler    http.HandlerFunc
		iss        string
		wantErr    bool
		wantResult OpenIDConfiguration
	}{
		{
			name: "success",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"userinfo_endpoint":"https://example.com/userinfo"}`))
			},
			wantResult: OpenIDConfiguration{UserinfoEndpoint: "https://example.com/userinfo"},
		},
		{
			name: "non-200 response",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("internal server error"))
			},
			wantErr: true,
		},
		{
			name: "invalid JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("not valid json"))
			},
			wantErr: true,
		},
		{
			name:    "empty issuer",
			iss:     "",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			iss := tt.iss
			if tt.handler != nil {
				srv := httptest.NewServer(tt.handler)
				defer srv.Close()
				iss = srv.URL
			}

			result, err := getOpenIDConfiguration(context.Background(), iss)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantResult, result)
			}
		})
	}
}

func TestGetUserInfo(t *testing.T) {
	tests := []struct {
		name        string
		handler     http.HandlerFunc
		accessToken string
		wantErr     bool
		wantResult  UserInfo
	}{
		{
			name: "success",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sub":"sub123","email":"user@example.com","name":"Test User"}`))
			},
			accessToken: "token123",
			wantResult:  UserInfo{Sub: "sub123", Email: "user@example.com", Name: "Test User"},
		},
		{
			name: "authorization header forwarded",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer mytoken" {
					http.Error(w, "unauthorized", http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sub":"sub456","email":"other@example.com"}`))
			},
			accessToken: "mytoken",
			wantResult:  UserInfo{Sub: "sub456", Email: "other@example.com"},
		},
		{
			name: "non-200 response",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte("forbidden"))
			},
			accessToken: "token123",
			wantErr:     true,
		},
		{
			name: "invalid JSON",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("not valid json"))
			},
			accessToken: "token123",
			wantErr:     true,
		},
		{
			name: "error field in response",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"error":"access_denied"}`))
			},
			accessToken: "token123",
			wantErr:     true,
		},
		{
			name: "missing sub",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"email":"user@example.com"}`))
			},
			accessToken: "token123",
			wantErr:     true,
		},
		{
			name: "missing email",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"sub":"sub123"}`))
			},
			accessToken: "token123",
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			result, err := getUserInfo(context.Background(), srv.URL, tt.accessToken)

			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
				assert.Equal(t, tt.wantResult, result)
			}
		})
	}
}

func TestGetUserInfo_ErrorOmitsIssuerText(t *testing.T) {
	const email = "made.up@example.test"
	redirect := func(location string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", location)
			w.WriteHeader(http.StatusFound)
		}
	}
	for name, handler := range map[string]http.HandlerFunc{
		"error field": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"error":"no access for ` + email + `"}`))
		},
		"redirect that fails":            redirect("http://127.0.0.1:0/login?email=" + email),
		"redirect that cannot be parsed": redirect("http://[" + email),
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(handler)
			defer srv.Close()

			_, err := getUserInfo(context.Background(), srv.URL, "token")

			require.Error(t, err)
			assert.NotContains(t, err.Error(), email)
		})
	}
	t.Run("invalid URL", func(t *testing.T) {
		_, err := getUserInfo(context.Background(), "http://["+email, "token")

		require.Error(t, err)
		assert.NotContains(t, err.Error(), email)
	})
}

func TestIssToURL(t *testing.T) {
	assert.Nil(t, issToURL("", ""))
	assert.Equal(t, &url.URL{Scheme: "https", Host: "iss.com"}, issToURL("iss.com", ""))
	assert.Equal(t, &url.URL{Scheme: "https", Host: "iss.com"}, issToURL("https://iss.com", ""))
	assert.Equal(t, &url.URL{Scheme: "http", Host: "iss.com"}, issToURL("http://iss.com", ""))
	assert.Equal(t, &url.URL{Scheme: "https", Host: "iss.com", Path: ""}, issToURL("https://iss.com/", ""))
	assert.Equal(t, &url.URL{Scheme: "https", Host: "iss.com", Path: "/hoge"}, issToURL("https://iss.com/hoge", ""))
	assert.Equal(t, &url.URL{Scheme: "https", Host: "iss.com", Path: "/hoge/foobar"}, issToURL("https://iss.com/hoge", "foobar"))
}

func TestUser_getUserInfoFromISS_AllowlistValidation(t *testing.T) {
	tests := []struct {
		name        string
		allowedISS  []string
		iss         string
		accessToken string
		wantErrMsg  string
	}{
		{
			name:        "empty access token",
			allowedISS:  nil,
			iss:         "https://example.com",
			accessToken: "",
			wantErrMsg:  "invalid access token",
		},
		{
			name:        "empty iss",
			allowedISS:  nil,
			iss:         "",
			accessToken: "token",
			wantErrMsg:  "invalid issuer",
		},
		{
			name:        "iss not in allowlist",
			allowedISS:  []string{"https://trusted.example.com"},
			iss:         "https://evil.example.com",
			accessToken: "token",
			wantErrMsg:  "invalid issuer",
		},
		{
			name:        "second iss not in allowlist",
			allowedISS:  []string{"https://a.example.com", "https://b.example.com"},
			iss:         "https://c.example.com",
			accessToken: "token",
			wantErrMsg:  "invalid issuer",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &User{allowedISS: tt.allowedISS}
			_, err := u.getUserInfoFromISS(context.Background(), tt.iss, tt.accessToken)
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErrMsg)
		})
	}
}

func TestUser_getUserInfoFromISS_AllowlistPermits(t *testing.T) {
	tests := []struct {
		name       string
		allowedISS []string
		iss        string
	}{
		{
			name:       "empty allowlist permits any iss",
			allowedISS: nil,
			iss:        "https://any.example.com",
		},
		{
			name:       "iss present in single-entry allowlist",
			allowedISS: []string{"https://trusted.example.com"},
			iss:        "https://trusted.example.com",
		},
		{
			name:       "iss present in multi-entry allowlist",
			allowedISS: []string{"https://a.example.com", "https://b.example.com"},
			iss:        "https://b.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			u := &User{allowedISS: tt.allowedISS}
			// The ISS passes the allowlist check; error comes from the unreachable host,
			// not from the "invalid issuer" guard.
			_, err := u.getUserInfoFromISS(context.Background(), tt.iss, "token")
			assert.Error(t, err)
			assert.NotContains(t, err.Error(), "invalid issuer")
		})
	}
}

func TestUser_getUserInfoFromISS_MockServer(t *testing.T) {
	var serverURL string

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(OpenIDConfiguration{
			UserinfoEndpoint: serverURL + "/userinfo",
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer mytoken", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(UserInfo{
			Sub:   "sub123",
			Name:  "Test User",
			Email: "test@example.com",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	serverURL = srv.URL

	u := &User{allowedISS: []string{srv.URL}}
	info, err := u.getUserInfoFromISS(context.Background(), srv.URL, "mytoken")

	assert.NoError(t, err)
	assert.Equal(t, "sub123", info.Sub)
	assert.Equal(t, "test@example.com", info.Email)
	assert.Equal(t, "Test User", info.Name)
}

func TestUser_getUserInfoFromISS_ContextDeadlinePropagated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	u := &User{}
	_, err := u.getUserInfoFromISS(ctx, srv.URL, "token")

	assert.Error(t, err)
}

func TestUser_SignupOIDC_AllowlistRejectsUnknownISS(t *testing.T) {
	ctx := context.Background()
	r := accountmemory.New()

	uc := NewUser(r, nil, nil, "", "", WithAllowedISS("https://trusted.example.com"))

	_, err := uc.SignupOIDC(ctx, interfaces.SignupOIDCParam{
		Issuer:      "https://evil.example.com",
		AccessToken: "sometoken",
		// Sub and Email intentionally empty to trigger getUserInfoFromISS
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid issuer")
}

func TestUser_SignupOIDC_AllowlistPermitsKnownISS(t *testing.T) {
	var serverURL string

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(OpenIDConfiguration{
			UserinfoEndpoint: serverURL + "/userinfo",
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(UserInfo{
			Sub:   "sub-signup",
			Email: "oidcuser@example.com",
			Name:  "OIDC User",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()
	serverURL = srv.URL

	ctx := context.Background()
	r := accountmemory.New()

	selfRole := role.New().NewID().Name(interfaces.RoleSelf).MustBuild()
	ownerRole := role.New().NewID().Name(role.RoleOwner.String()).MustBuild()
	assert.NoError(t, r.Role.Save(ctx, *selfRole))
	assert.NoError(t, r.Role.Save(ctx, *ownerRole))

	uc := NewUser(r, nil, nil, "", "", WithAllowedISS(srv.URL))

	u, err := uc.SignupOIDC(ctx, interfaces.SignupOIDCParam{
		Issuer:      srv.URL,
		AccessToken: "token",
	})

	assert.NoError(t, err)
	assert.NotNil(t, u)
	assert.Equal(t, "oidcuser@example.com", u.Email())
}

func TestUser_FindOrCreate_AllowlistRejectsUnknownISS(t *testing.T) {
	ctx := context.Background()
	r := accountmemory.New()

	uc := NewUser(r, nil, nil, "", "", WithAllowedISS("https://trusted.example.com")).(*User)

	_, err := uc.FindOrCreate(ctx, interfaces.UserFindOrCreateParam{
		Sub:   "sub123",
		ISS:   "https://evil.example.com",
		Token: "sometoken",
	})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "invalid issuer")
}

// mockAuthenticator is a test helper that implements the Authenticator interface
type mockAuthenticator struct {
	email                         string
	emailVerified                 bool
	getUserError                  error
	resendVerificationEmailCalled bool
	resendVerificationEmailUserID string
	resendVerificationAccountUser id.UserID
	resendVerificationLang        language.Tag
	resendVerificationEmailError  error
	updateUserCalled              bool
	updateUserParam               gateway.AuthenticatorUpdateUserParam
	updateUserError               error
}

func (m *mockAuthenticator) UpdateUser(ctx context.Context, p gateway.AuthenticatorUpdateUserParam) (gateway.AuthenticatorUser, error) {
	m.updateUserCalled = true
	m.updateUserParam = p
	if m.updateUserError != nil {
		return gateway.AuthenticatorUser{}, m.updateUserError
	}
	return gateway.AuthenticatorUser{
		ID:            p.ID,
		Name:          lo.FromPtr(p.Name),
		Email:         lo.FromPtr(p.Email),
		EmailVerified: true,
	}, nil
}

func (m *mockAuthenticator) DisableMFA(_ context.Context, _ string) error { return nil }

func (m *mockAuthenticator) EnableMFA(_ context.Context, _ string) (string, error) { return "", nil }

func (m *mockAuthenticator) GetMFAStatus(_ context.Context, _ string) (gateway.MFAStatus, error) {
	return gateway.MFAStatus{}, nil
}

func (m *mockAuthenticator) GetUser(_ context.Context, _ string) (gateway.AuthenticatorUser, error) {
	if m.getUserError != nil {
		return gateway.AuthenticatorUser{}, m.getUserError
	}
	return gateway.AuthenticatorUser{Email: m.email, EmailVerified: m.emailVerified}, nil
}

func (m *mockAuthenticator) RegenerateMFARecoveryCode(_ context.Context, _ string) (string, error) {
	return "", nil
}

func (m *mockAuthenticator) ResendVerificationEmail(ctx context.Context, target gateway.VerificationTarget) error {
	m.resendVerificationEmailCalled = true
	m.resendVerificationEmailUserID = target.Sub
	m.resendVerificationAccountUser = target.UserID
	m.resendVerificationLang = target.Lang
	return m.resendVerificationEmailError
}

func TestUser_CreateVerification(t *testing.T) {
	user.DefaultPasswordEncoder = &user.NoopPasswordEncoder{}
	uid2 := id.NewUserID()
	uid3 := id.NewUserID()
	tid := id.NewWorkspaceID()
	mocktime := time.Time{}
	mockcode := "CODECODE"

	tests := []struct {
		name                              string
		createUserBefore                  func() *user.User
		email                             string
		authenticatorError                error
		wantError                         error
		wantAuthenticatorCalled           bool
		wantAuthenticatorCalledWithUserID string
	}{
		{
			name: "user without auth0",
			createUserBefore: func() *user.User {
				return user.New().
					ID(id.NewUserID()).
					Workspace(id.NewWorkspaceID()).
					Email("aaa@bbb.com").
					Name("NAME").
					Verification(user.VerificationFrom(mockcode, mocktime, false)).
					MustBuild()
			},
			email:                   "aaa@bbb.com",
			wantError:               nil,
			wantAuthenticatorCalled: false,
		},
		{
			name: "user with auth0",
			createUserBefore: func() *user.User {
				return user.New().
					ID(uid2).
					Workspace(tid).
					Email("auth0user@bbb.com").
					Name("AUTH0USER").
					Auths([]user.Auth{{Provider: "auth0", Sub: "auth0|123456"}}).
					Verification(user.VerificationFrom(mockcode, mocktime, false)).
					MustBuild()
			},
			email:                             "auth0user@bbb.com",
			wantError:                         nil,
			wantAuthenticatorCalled:           true,
			wantAuthenticatorCalledWithUserID: "auth0|123456",
		},
		{
			name: "user with auth0 and reearth",
			createUserBefore: func() *user.User {
				return user.New().
					ID(uid3).
					Workspace(tid).
					Email("mixeduser@bbb.com").
					Name("MIXEDUSER").
					Auths([]user.Auth{
						{Provider: "reearth", Sub: "reearth|abc"},
						{Provider: "auth0", Sub: "auth0|789"},
					}).
					Verification(user.VerificationFrom(mockcode, mocktime, false)).
					MustBuild()
			},
			email:                             "mixeduser@bbb.com",
			wantError:                         nil,
			wantAuthenticatorCalled:           true,
			wantAuthenticatorCalledWithUserID: "auth0|789",
		},
		{
			name: "verified user with auth0 - should skip",
			createUserBefore: func() *user.User {
				return user.New().
					ID(uid2).
					Workspace(tid).
					Email("verified@bbb.com").
					Name("VERIFIED").
					Auths([]user.Auth{{Provider: "auth0", Sub: "auth0|verified"}}).
					Verification(user.VerificationFrom(mockcode, mocktime, true)).
					MustBuild()
			},
			email:                   "verified@bbb.com",
			wantError:               nil,
			wantAuthenticatorCalled: false,
		},
		{
			name: "authenticator returns error",
			createUserBefore: func() *user.User {
				return user.New().
					ID(uid2).
					Workspace(tid).
					Email("erroruser@bbb.com").
					Name("ERRORUSER").
					Auths([]user.Auth{{Provider: "auth0", Sub: "auth0|error"}}).
					Verification(user.VerificationFrom(mockcode, mocktime, false)).
					MustBuild()
			},
			email:                             "erroruser@bbb.com",
			authenticatorError:                rerror.NewE(i18n.T("failed to resend verification email")),
			wantAuthenticatorCalled:           true,
			wantAuthenticatorCalledWithUserID: "auth0|error",
		},
		{
			name: "verified user",
			createUserBefore: func() *user.User {
				return user.New().
					ID(id.NewUserID()).
					Workspace(id.NewWorkspaceID()).
					Email("aaa@bbb.com").
					Name("NAME").
					Verification(user.VerificationFrom(mockcode, mocktime, true)).
					MustBuild()
			},
			email:                   "aaa@bbb.com",
			wantError:               nil,
			wantAuthenticatorCalled: false,
		},
		{
			name: "verification not expired - should return nil without creating new verification",
			createUserBefore: func() *user.User {
				return user.New().
					ID(id.NewUserID()).
					Workspace(id.NewWorkspaceID()).
					Email("notexpired@bbb.com").
					Name("NOTEXPIRED").
					Verification(user.VerificationFrom(mockcode, time.Now().Add(1*time.Hour), false)).
					MustBuild()
			},
			email:                   "notexpired@bbb.com",
			wantError:               nil,
			wantAuthenticatorCalled: false,
		},
		{
			name:                    "unknown email",
			email:                   "ccc@bbb.com",
			wantAuthenticatorCalled: false,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			r := accountmemory.New()

			if tt.createUserBefore != nil {
				assert.NoError(t, r.User.Save(ctx, tt.createUserBefore()))
			}

			m := &mailprovider.Mock{}
			auth := &mockAuthenticator{
				resendVerificationEmailError: tt.authenticatorError,
			}
			g := &gateway.Container{
				Mail:           m,
				MailRenderer:   testMailRenderer,
				Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: auth},
			}
			uc := NewUser(r, g, nil, "", "")

			assert.NoError(t, uc.CreateVerification(ctx, tt.email))

			if tt.createUserBefore != nil {
				user, err := r.User.FindByEmail(ctx, tt.email)
				assert.NoError(t, err)
				assert.NotNil(t, user.Verification())
			}

			assert.Equal(t, tt.wantAuthenticatorCalled, auth.resendVerificationEmailCalled, "authenticator call mismatch")
			if tt.wantAuthenticatorCalled {
				assert.Equal(t, tt.wantAuthenticatorCalledWithUserID, auth.resendVerificationEmailUserID, "authenticator userID mismatch")
				saved, err := r.User.FindByEmail(ctx, tt.email)
				assert.NoError(t, err)
				assert.Equal(t, saved.ID(), auth.resendVerificationAccountUser, "accounts user ID mismatch")
				assert.Equal(t, saved.Metadata().Lang(), auth.resendVerificationLang, "user lang mismatch")
			}
		})
	}
}

func TestUser_CreateVerification_IdPErrorDoesNotRollBackVerification(t *testing.T) {
	user.DefaultPasswordEncoder = &user.NoopPasswordEncoder{}
	mocktime := time.Time{}
	mockcode := "CODECODE"

	ctx := context.Background()
	r := accountmemory.New()

	u := user.New().
		ID(id.NewUserID()).
		Workspace(id.NewWorkspaceID()).
		Email("idperr@bbb.com").
		Name("IDPERR").
		Auths([]user.Auth{{Provider: "auth0", Sub: "auth0|idperr"}}).
		Verification(user.VerificationFrom(mockcode, mocktime, false)).
		MustBuild()
	assert.NoError(t, r.User.Save(ctx, u))

	idpErr := rerror.NewE(i18n.T("idp unavailable"))
	auth := &mockAuthenticator{resendVerificationEmailError: idpErr}
	g := &gateway.Container{
		Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: auth},
	}
	uc := NewUser(r, g, nil, "", "")

	assert.NoError(t, uc.CreateVerification(ctx, "idperr@bbb.com"), "an IdP failure must not reveal that the account exists")

	saved, fetchErr := r.User.FindByEmail(ctx, "idperr@bbb.com")
	assert.NoError(t, fetchErr)
	assert.NotNil(t, saved.Verification())
	assert.NotEqual(t, mockcode, saved.Verification().Code(), "verification code must be refreshed in DB")
}

func TestUser_SyncSSOUser(t *testing.T) {
	uid := id.NewUserID()
	wid := id.NewWorkspaceID()
	const sub = "samlp|org123|idp456"

	setupRoles := func(ctx context.Context, r *repo.Container) {
		selfRole := role.New().NewID().Name(interfaces.RoleSelf).MustBuild()
		ownerRole := role.New().NewID().Name(role.RoleOwner.String()).MustBuild()
		_ = r.Role.Save(ctx, *selfRole)
		_ = r.Role.Save(ctx, *ownerRole)
	}

	t.Run("creates new user", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		uc := NewUser(r, nil, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email:       "sso@example.com",
			Name:        "SSO User",
			Sub:         sub,
			UserID:      &uid,
			WorkspaceID: &wid,
		})

		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.Equal(t, "sso@example.com", u.Email())
		assert.Equal(t, "SSO User", u.Name())
	})

	t.Run("idempotent: returns existing user when sub already registered", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		uc := NewUser(r, nil, nil, "", "")
		first, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email:       "sso@example.com",
			Name:        "SSO User",
			Sub:         sub,
			UserID:      &uid,
			WorkspaceID: &wid,
		})
		assert.NoError(t, err)

		second, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso@example.com",
			Name:  "SSO User",
			Sub:   sub,
		})
		assert.NoError(t, err)
		assert.NotNil(t, second)
		assert.Equal(t, first.ID(), second.ID())
	})

	t.Run("returns error when email already used by different user", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		existing := user.New().NewID().Workspace(wid).Name("Existing").Email("taken@example.com").MustBuild()
		assert.NoError(t, r.User.Save(ctx, existing))

		uc := NewUser(r, nil, nil, "", "")
		_, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "taken@example.com",
			Name:  "SSO User",
			Sub:   "samlp|org123|other",
		})

		assert.ErrorIs(t, err, interfaces.ErrUserAlreadyExists)
	})

	t.Run("supports optional lang and theme", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		uc := NewUser(r, nil, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso2@example.com",
			Name:  "SSO User 2",
			Sub:   "samlp|org123|idp789",
			Lang:  lo.ToPtr(language.Japanese),
			Theme: user.ThemeDark.Ref(),
		})

		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.Equal(t, "sso2@example.com", u.Email())
	})

	t.Run("sends ResendVerificationEmail when Auth0 email_verified is false", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{emailVerified: false}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso3@example.com",
			Name:  "SSO User 3",
			Sub:   "samlp|org123|idp999",
		})

		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.True(t, auth0Mock.resendVerificationEmailCalled)
	})

	t.Run("skips ResendVerificationEmail when Auth0 email_verified is true", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{email: "sso-verified@example.com", emailVerified: true}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso-verified@example.com",
			Name:  "SSO Verified",
			Sub:   "samlp|org123|already-verified",
		})

		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.False(t, auth0Mock.resendVerificationEmailCalled, "email must not be sent when already verified in Auth0")
	})

	t.Run("calls auth0 ResendVerificationEmail for new user", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso4@example.com",
			Lang:  &language.Japanese,
			Name:  "SSO User 4",
			Sub:   "samlp|org123|idp111",
		})

		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.True(t, auth0Mock.resendVerificationEmailCalled)
		assert.Equal(t, "samlp|org123|idp111", auth0Mock.resendVerificationEmailUserID)
		assert.Equal(t, u.ID(), auth0Mock.resendVerificationAccountUser)
		assert.Equal(t, language.Japanese, auth0Mock.resendVerificationLang)
	})

	t.Run("succeeds even when auth0 ResendVerificationEmail fails (best-effort)", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{resendVerificationEmailError: rerror.NewE(i18n.T("failed to resend verification email"))}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso-fail@example.com",
			Name:  "SSO Fail",
			Sub:   "samlp|org123|idp-fail",
		})

		// User is persisted; the email failure is best-effort and must not surface as an error.
		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.True(t, auth0Mock.resendVerificationEmailCalled)
	})

	t.Run("skips auth0 call when no gateway configured", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		uc := NewUser(r, nil, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "sso5@example.com",
			Name:  "SSO User 5",
			Sub:   "samlp|org123|idp222",
		})

		assert.NoError(t, err)
		assert.NotNil(t, u)
		// No Auth0 gateway: email not sent, user stays unverified (will retry when gateway is present).
		assert.False(t, u.Verification().IsVerified())
	})

	t.Run("two users with user-prefixed placeholder names both succeed", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		uid1, wid1 := id.NewUserID(), id.NewWorkspaceID()
		uid2, wid2 := id.NewUserID(), id.NewWorkspaceID()
		name1 := "user-" + id.NewUserID().String()
		name2 := "user-" + id.NewUserID().String()

		uc := NewUser(r, nil, nil, "", "")
		u1, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email:       "alice@example.com",
			Name:        name1,
			Sub:         "samlp|org|alice",
			UserID:      &uid1,
			WorkspaceID: &wid1,
		})
		assert.NoError(t, err)
		assert.NotNil(t, u1)

		u2, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email:       "bob@example.com",
			Name:        name2,
			Sub:         "oidc|org|bob", // distinct provider prefix avoids in-memory ContainAuth collision
			UserID:      &uid2,
			WorkspaceID: &wid2,
		})
		assert.NoError(t, err)
		assert.NotNil(t, u2)

		assert.NotEqual(t, u1.ID(), u2.ID())
		assert.True(t, strings.HasPrefix(u1.Name(), "user-"))
		assert.True(t, strings.HasPrefix(u2.Name(), "user-"))
		assert.NotEqual(t, u1.Name(), u2.Name(), "each user must get a distinct placeholder name to avoid workspace alias collisions")
	})

	t.Run("skips resend within 24h window when Auth0 email_verified is still false", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{emailVerified: false}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		// First call: creates the user and sends the email, stamps a 24-h window.
		_, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "returning@example.com",
			Name:  "Returning User",
			Sub:   "samlp|org123|returning",
		})
		assert.NoError(t, err)
		assert.True(t, auth0Mock.resendVerificationEmailCalled)

		// Reset the mock — email_verified still false (user hasn't clicked the link).
		auth0Mock.resendVerificationEmailCalled = false

		// Second call within the 24-h window: Auth0 still unverified → must NOT resend.
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "returning@example.com",
			Name:  "Returning User",
			Sub:   "samlp|org123|returning",
		})
		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.False(t, auth0Mock.resendVerificationEmailCalled, "must not resend within the 24-h window to avoid spamming and Auth0 rate-limits")
	})

	t.Run("retries resend when verification window has expired", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{emailVerified: false}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		_, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "expired@example.com",
			Name:  "Expired User",
			Sub:   "samlp|org123|expired",
		})
		assert.NoError(t, err)
		assert.True(t, auth0Mock.resendVerificationEmailCalled)

		// Simulate the 24-h window expiring by backdating the stored verification.
		u, findErr := r.User.FindBySub(ctx, "samlp|org123|expired")
		assert.NoError(t, findErr)
		u.SetVerification(user.VerificationFrom("code", time.Now().Add(-25*time.Hour), false))
		assert.NoError(t, r.User.Save(ctx, u))

		auth0Mock.resendVerificationEmailCalled = false

		// Call after expiry: Auth0 still unverified → must resend.
		u, err = uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "expired@example.com",
			Name:  "Expired User",
			Sub:   "samlp|org123|expired",
		})
		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.True(t, auth0Mock.resendVerificationEmailCalled, "must resend once the 24-h window expires")
	})

	t.Run("marks the user verified only for the email Auth0 verified", func(t *testing.T) {
		const sub = "samlp|org123|compare"
		for _, tt := range []struct {
			name, auth0Email string
			verified         *user.Verification
			want             bool
		}{
			{name: "same email", auth0Email: "sam@example.com", want: true},
			{name: "same email in other letter case", auth0Email: "Sam@Example.com", want: true},
			{name: "a letter that only Unicode folds to the same", auth0Email: "\u017fam@example.com"},
			{name: "another email", auth0Email: "other@example.com"},
			{name: "no email"},
			{name: "a verified user stays verified", auth0Email: "other@example.com", verified: user.VerificationFrom("code", time.Now(), true), want: true},
		} {
			t.Run(tt.name, func(t *testing.T) {
				ctx := context.Background()
				r := accountmemory.New()
				uid := id.NewUserID()
				require.NoError(t, r.User.Save(ctx, user.New().ID(uid).Workspace(wid).Name("SSO").Email("sam@example.com").
					Auths([]user.Auth{user.AuthFrom(sub)}).Verification(tt.verified).MustBuild()))
				auth0Mock := &mockAuthenticator{email: tt.auth0Email, emailVerified: true}
				g := &gateway.Container{Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: auth0Mock}}

				u, err := NewUser(r, g, nil, "", "").SyncSSOUser(ctx, interfaces.SyncSSOUserParam{Email: "sam@example.com", Name: "SSO", Sub: sub})
				require.NoError(t, err)
				assert.Equal(t, uid, u.ID())
				saved, err := r.User.FindByID(ctx, uid)
				require.NoError(t, err)
				assert.Equal(t, tt.want, saved.Verification().IsVerified())
				assert.False(t, auth0Mock.resendVerificationEmailCalled)
			})
		}
	})

	t.Run("persists verified state and skips Auth0 calls on subsequent logins", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		auth0Mock := &mockAuthenticator{email: "clicked@example.com", emailVerified: false}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		_, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "clicked@example.com",
			Name:  "Clicked User",
			Sub:   "samlp|org123|clicked",
		})
		assert.NoError(t, err)
		assert.True(t, auth0Mock.resendVerificationEmailCalled)

		// Simulate user clicking the verification link — Auth0 now reports verified.
		auth0Mock.emailVerified = true
		auth0Mock.resendVerificationEmailCalled = false

		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "clicked@example.com",
			Name:  "Clicked User",
			Sub:   "samlp|org123|clicked",
		})
		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.False(t, auth0Mock.resendVerificationEmailCalled)
		assert.True(t, u.Verification().IsVerified(), "verified state must be persisted to DB")

		// Third login: local DB has verified=true — no Auth0 calls at all.
		auth0Mock.emailVerified = false // would trigger email if called
		auth0Mock.resendVerificationEmailCalled = false

		u, err = uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "clicked@example.com",
			Name:  "Clicked User",
			Sub:   "samlp|org123|clicked",
		})
		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.True(t, u.Verification().IsVerified())
		assert.False(t, auth0Mock.resendVerificationEmailCalled, "no Auth0 calls once verified is cached in DB")
	})

	t.Run("retries ResendVerificationEmail on next login after transient failure", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		// First call: email send fails.
		auth0Mock := &mockAuthenticator{resendVerificationEmailError: rerror.NewE(i18n.T("transient error"))}
		g := &gateway.Container{
			Authenticators: map[gateway.Provider]gateway.Authenticator{
				gateway.ProviderAuth0: auth0Mock,
			},
		}

		uc := NewUser(r, g, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "retry@example.com",
			Name:  "Retry User",
			Sub:   "samlp|org123|retry",
		})
		assert.NoError(t, err)
		assert.NotNil(t, u)

		// Second call (next login): email now succeeds — must retry automatically.
		auth0Mock.resendVerificationEmailError = nil
		auth0Mock.resendVerificationEmailCalled = false

		u, err = uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email: "retry@example.com",
			Name:  "Retry User",
			Sub:   "samlp|org123|retry",
		})
		assert.NoError(t, err)
		assert.NotNil(t, u)
		assert.True(t, auth0Mock.resendVerificationEmailCalled, "ResendVerificationEmail must be retried on the next login")
	})

	t.Run("rejects an existing workspace id", func(t *testing.T) {
		ctx := context.Background()
		r := accountmemory.New()
		setupRoles(ctx, r)

		victimOwner := id.NewUserID()
		existingWSID := id.NewWorkspaceID()
		existingWS := workspace.New().
			ID(existingWSID).
			Name("victim").
			Alias("victim").
			Members(map[user.ID]workspace.Member{victimOwner: {Role: role.RoleOwner, InvitedBy: victimOwner}}).
			Personal(true).
			MustBuild()
		assert.NoError(t, r.Workspace.Save(ctx, existingWS))

		uc := NewUser(r, nil, nil, "", "")
		u, err := uc.SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
			Email:       "attacker@example.com",
			Name:        "attacker",
			Sub:         "samlp|org123|attacker",
			WorkspaceID: &existingWSID,
		})

		assert.Nil(t, u)
		assert.Equal(t, interfaces.ErrWorkspaceAlreadyExists, err)

		got, ferr := r.Workspace.FindByID(ctx, existingWSID)
		assert.NoError(t, ferr)
		assert.Equal(t, existingWS.Members(), got.Members())
	})
}

func TestSignupPaths_MissingRolesLeaveNothingBehind(t *testing.T) {
	const email = "missing-roles@example.com"

	tests := []struct {
		name   string
		seed   func(ctx context.Context, t *testing.T, r *repo.Container) workspace.ID
		signup func(ctx context.Context, r *repo.Container, wsID workspace.ID) error
	}{
		{
			name: "Signup",
			signup: func(ctx context.Context, r *repo.Container, _ workspace.ID) error {
				_, err := NewUser(r, nil, nil, "", "").Signup(ctx, interfaces.SignupParam{
					Email:    email,
					Name:     "missing roles",
					Password: "PAss00!!",
				})
				return err
			},
		},
		{
			name: "SignupOIDC",
			signup: func(ctx context.Context, r *repo.Container, _ workspace.ID) error {
				_, err := NewUser(r, nil, nil, "", "").SignupOIDC(ctx, interfaces.SignupOIDCParam{
					Sub:   "oidc|missing-roles",
					Email: email,
					Name:  "missing roles",
				})
				return err
			},
		},
		{
			name: "SyncSSOUser",
			signup: func(ctx context.Context, r *repo.Container, _ workspace.ID) error {
				_, err := NewUser(r, nil, nil, "", "").SyncSSOUser(ctx, interfaces.SyncSSOUserParam{
					Sub:   "samlp|missing-roles",
					Email: email,
					Name:  "missing roles",
				})
				return err
			},
		},
		{
			name: "ProvisionScimUser",
			seed: func(ctx context.Context, t *testing.T, r *repo.Container) workspace.ID {
				ownerID := user.NewID()
				owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
				require.NoError(t, r.User.Save(ctx, owner))
				ws := newScimEnabledWorkspace(ownerID)
				require.NoError(t, r.Workspace.Save(ctx, ws))
				return ws.ID()
			},
			signup: func(ctx context.Context, r *repo.Container, wsID workspace.ID) error {
				_, err := NewScim(r, nil).ProvisionScimUser(ctx, interfaces.ProvisionScimUserParam{
					Email:       email,
					ExternalID:  "ext-missing-roles",
					Name:        "missing roles",
					Role:        role.RoleWriter,
					WorkspaceID: wsID,
				})
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			r := accountmemory.New()
			var wsID workspace.ID
			if tt.seed != nil {
				wsID = tt.seed(ctx, t, r)
			}
			workspacesBefore := countWorkspaces(ctx, t, r)

			err := tt.signup(ctx, r, wsID)
			require.ErrorIs(t, err, rerror.ErrNotFound, "signup must fail while the built-in roles are missing")

			_, err = r.User.FindByEmail(ctx, email)
			assert.ErrorIs(t, err, rerror.ErrNotFound, "a failed signup must not leave the user behind")
			assert.Equal(t, workspacesBefore, countWorkspaces(ctx, t, r), "a failed signup must not leave a workspace behind")

			err = tt.signup(ctx, r, wsID)
			assert.ErrorIs(t, err, rerror.ErrNotFound, "a retry must fail for the same reason, not as a duplicate")
		})
	}
}

func countWorkspaces(ctx context.Context, t *testing.T, r *repo.Container) int {
	t.Helper()
	ws, _, err := r.Workspace.FindAll(ctx, nil, nil, workspace.StatusAll, nil, false)
	require.NoError(t, err)
	return len(ws)
}

// TestUser_Signup_RejectsExistingWorkspaceID guards against workspace takeover:
// signup must not accept a client-supplied workspace_id that already belongs to
// an existing workspace (which an upsert would otherwise overwrite).
func TestUser_Signup_RejectsExistingWorkspaceID(t *testing.T) {
	user.DefaultPasswordEncoder = &user.NoopPasswordEncoder{}
	ctx := context.Background()
	r := accountmemory.New()

	selfRole := role.New().NewID().Name(interfaces.RoleSelf).MustBuild()
	ownerRole := role.New().NewID().Name(role.RoleOwner.String()).MustBuild()
	assert.NoError(t, r.Role.Save(ctx, *selfRole))
	assert.NoError(t, r.Role.Save(ctx, *ownerRole))

	// A workspace that already belongs to someone else (the victim).
	victimOwner := id.NewUserID()
	existingWSID := id.NewWorkspaceID()
	existingWS := workspace.New().
		ID(existingWSID).
		Name("victim").
		Alias("victim").
		Members(map[user.ID]workspace.Member{victimOwner: {Role: role.RoleOwner, InvitedBy: victimOwner}}).
		Personal(true).
		MustBuild()
	assert.NoError(t, r.Workspace.Save(ctx, existingWS))

	g := &gateway.Container{Mail: &mailprovider.Mock{}, MailRenderer: testMailRenderer}
	uc := NewUser(r, g, nil, "", "")

	// An attacker signs up supplying the victim's workspace id.
	u, err := uc.Signup(ctx, interfaces.SignupParam{
		Email:       "attacker@example.com",
		Name:        "attacker",
		Password:    "PAss00!!",
		WorkspaceID: &existingWSID,
	})

	assert.Nil(t, u)
	assert.Equal(t, interfaces.ErrWorkspaceAlreadyExists, err)

	// The victim's workspace must be untouched.
	got, ferr := r.Workspace.FindByID(ctx, existingWSID)
	assert.NoError(t, ferr)
	assert.Equal(t, existingWS.Members(), got.Members())
}
