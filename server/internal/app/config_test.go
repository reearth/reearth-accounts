package app

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearthx/appx"
	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"
)

func TestReadConfig_MFARecoveryMaxAuthAge(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")

	t.Setenv("REEARTH_ACCOUNTS_MFA_RECOVERY_MAX_AUTH_AGE", "5m")
	c, err := ReadConfig(false)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Minute, c.MFARecoveryMaxAuthAge)

	t.Setenv("REEARTH_ACCOUNTS_MFA_RECOVERY_MAX_AUTH_AGE", "-1m")
	_, err = ReadConfig(false)
	assert.EqualError(t, err, "REEARTH_ACCOUNTS_MFA_RECOVERY_MAX_AUTH_AGE must not be negative, got -1m0s")
}

func TestReadConfig_AuthTimeClaim(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")

	t.Setenv("REEARTH_ACCOUNTS_AUTH_TIME_CLAIM", "https://example.com/auth_time")
	c, err := ReadConfig(false)
	require.NoError(t, err)
	assert.Equal(t, "https://example.com/auth_time", c.AuthTimeClaim)

	t.Setenv("REEARTH_ACCOUNTS_AUTH_TIME_CLAIM", " iat ")
	_, err = ReadConfig(false)
	assert.EqualError(t, err, `REEARTH_ACCOUNTS_AUTH_TIME_CLAIM: login time claim must not be the reserved claim "iat", which does not record when the user logged in`)
}

func TestReadConfig_Mailer(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")
	t.Setenv("REEARTH_DEV", "false")

	c, err := ReadConfig(false)
	require.NoError(t, err)
	assert.Equal(t, mailprovider.ModeDrop, c.MailSettings.Mode)

	t.Setenv("REEARTH_DEV", "true")
	c, err = ReadConfig(false)
	require.NoError(t, err)
	assert.Equal(t, mailprovider.ModeDevPrint, c.MailSettings.Mode)

	require.NoError(t, os.Unsetenv("REEARTH_DEV"))
	c, err = ReadConfig(true)
	require.NoError(t, err)
	assert.True(t, c.Dev)
	assert.Equal(t, mailprovider.ModeDrop, c.MailSettings.Mode, "a debug build alone must not print mail bodies")

	t.Setenv("REEARTH_DEV", "true")
	c, err = ReadConfig(true)
	require.NoError(t, err)
	assert.Equal(t, mailprovider.ModeDevPrint, c.MailSettings.Mode)

	t.Setenv("REEARTH_ACCOUNTS_MAILER", "sendgrid")
	t.Setenv("REEARTH_ACCOUNTS_MAILER_FROM_EMAIL", "noreply@example.com")
	t.Setenv("REEARTH_ACCOUNTS_SENDGRID_API_KEY", "sg-key")
	c, err = ReadConfig(false)
	require.NoError(t, err)
	assert.Equal(t, mailprovider.ModeProvider, c.MailSettings.Mode)

	t.Setenv("REEARTH_ACCOUNTS_SENDGRID_API_KEY", "")
	_, err = ReadConfig(false)
	assert.ErrorContains(t, err, "REEARTH_ACCOUNTS_SENDGRID_API_KEY")

	t.Setenv("REEARTH_ACCOUNTS_MAILER", "smtp")
	_, err = ReadConfig(false)
	assert.ErrorContains(t, err, "REEARTH_ACCOUNTS_MAILER")
}

func TestReadConfig_MailContent(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")
	names := []string{
		"REEARTH_ACCOUNTS_MAIL_SERVICE_NAME",
		"REEARTH_ACCOUNTS_MAIL_SUPPORT_EMAIL",
		"REEARTH_ACCOUNTS_MAIL_COMMUNITY_NAME",
		"REEARTH_ACCOUNTS_MAIL_COMMUNITY_URL",
	}
	render := func(t *testing.T, env map[string]string) (string, error) {
		t.Helper()
		for _, n := range names {
			t.Setenv(n, "")
			require.NoError(t, os.Unsetenv(n))
		}
		for n, v := range env {
			t.Setenv(n, v)
		}
		c, err := ReadConfig(false)
		if err != nil {
			return "", err
		}
		m, err := c.MailRenderer.Render(language.English, mail.VerificationData{UserName: "u", ActionURL: "https://example.com/"})
		require.NoError(t, err)
		return m.HTML(), nil
	}

	html, err := render(t, nil)
	require.NoError(t, err)
	want, err := mail.MustNewRenderer(mail.DefaultSettings()).Render(language.English, mail.VerificationData{UserName: "u", ActionURL: "https://example.com/"})
	require.NoError(t, err)
	assert.Equal(t, want.HTML(), html, "an unset setting keeps its default")

	html, err = render(t, map[string]string{names[0]: "Maps", names[1]: "help@example.com", names[2]: "Forum", names[3]: "https://forum.example.com/"})
	require.NoError(t, err)
	for _, s := range []string{"Maps", "help@example.com", "Forum", "https://forum.example.com/"} {
		assert.Contains(t, html, s)
	}

	html, err = render(t, map[string]string{names[1]: "", names[3]: ""})
	require.NoError(t, err)
	assert.NotContains(t, html, "mailto:", "a setting that is set but empty leaves its paragraph out")
	assert.NotContains(t, html, "Discord")

	for n, v := range map[string]string{names[0]: "", names[1]: "nobody", names[2]: "", names[3]: "javascript:alert(1)"} {
		_, err = render(t, map[string]string{n: v})
		assert.ErrorContains(t, err, n)
	}
}

func TestInitGateways_MailRendererFromConfig(t *testing.T) {
	r := mail.MustNewRenderer(mail.DefaultSettings())
	g := initGateways(context.Background(), &Config{MailRenderer: r, StorageIsLocal: true})
	assert.Same(t, r, g.MailRenderer)
}

func TestConfig_Print_MasksSecrets(t *testing.T) {
	mailerEnv := mailprovider.Env{Provider: "sendgrid", FromEmail: "noreply@example.com", SendGridAPIKey: "sendgrid-api-key-value\n", CloudflareAccountID: "cf-account", CloudflareAPIToken: " cloudflare-token-value\n"}
	mailSettings, err := mailprovider.Parse(mailerEnv, false)
	require.NoError(t, err)
	c := Config{
		Mailer:              mailerEnv,
		MailSettings:        mailSettings,
		DB:                  "mongodb://user:pass@localhost/db",
		RestAPIKey:          "rest-api-key-value",
		SwaggerBasicPass:    "swagger-pass-value",
		SignupSecret:        "signup-secret-value",
		SyncSSOAPIKey:       "sync-sso-api-key-value",
		PolicyWebhookSecret: "policy-webhook-secret-value",
		MaintenanceKey:      "maintenance-key-value",
		Auth0: Auth0Config{
			ClientSecret: "auth0-client-secret-value",
		},
	}

	cfEnv := mailerEnv
	cfEnv.Provider = "cloudflare"
	cfSettings, err := mailprovider.Parse(cfEnv, false)
	require.NoError(t, err)
	cf := c
	cf.Mailer = cfEnv
	cf.MailSettings = cfSettings

	got := c.Print() + cf.Print()

	for _, secret := range []string{
		"mongodb://user:pass@localhost/db",
		"rest-api-key-value",
		"swagger-pass-value",
		"signup-secret-value",
		"sync-sso-api-key-value",
		"auth0-client-secret-value",
		"sendgrid-api-key-value",
		"policy-webhook-secret-value",
		"cloudflare-token-value",
		"maintenance-key-value",
	} {
		assert.NotContains(t, got, secret)
	}
}

func TestCIPConfig_AuthConfig(t *testing.T) {
	// Unset project => nil (no provider added)
	assert.Nil(t, CIPConfig{}.AuthConfig())

	got := CIPConfig{ProjectID: "my-proj"}.AuthConfig()
	assert.Equal(t, &AuthConfig{
		ISS: "https://securetoken.google.com/my-proj",
		AUD: []string{"my-proj"},
	}, got)
}

func TestConfig_Auths_NoCIP_Unchanged(t *testing.T) {
	// Golden: with no CIP config, an Auth0-only Config produces exactly the
	// single Auth0 provider it produced before CIP existed.
	c := Config{
		Auth0: Auth0Config{Domain: "example.auth0.com", Audience: "aud"},
	}
	assert.Equal(t, []appx.JWTProvider{
		{ISS: "https://example.auth0.com/", AUD: []string{"aud"}},
	}, c.Auths())
}

func TestConfig_Auths_MultiIssuer_Auth0AndCIP(t *testing.T) {
	c := Config{
		Auth0: Auth0Config{Domain: "example.auth0.com", Audience: "aud"},
		CIP:   CIPConfig{ProjectID: "my-proj"},
	}
	got := c.Auths()
	assert.Contains(t, got, appx.JWTProvider{
		ISS: "https://example.auth0.com/", AUD: []string{"aud"},
	})
	assert.Contains(t, got, appx.JWTProvider{
		ISS: "https://securetoken.google.com/my-proj", AUD: []string{"my-proj"},
	})
	assert.Len(t, got, 2)
}

func TestConfig_AuthProviderAndCIPAccessors(t *testing.T) {
	c := Config{
		AuthProvider: "cip",
		CIP: CIPConfig{
			ProjectID:  "my-proj",
			TenantID:   "tenant-1",
			APIKey:     "api-key",
			AuthDomain: "my-proj.firebaseapp.com",
		},
	}
	assert.Equal(t, "cip", c.GetAuthProvider())
	assert.Equal(t, "my-proj", c.GetCIPProjectID())
	assert.Equal(t, "tenant-1", c.GetCIPTenantID())
	assert.Equal(t, "api-key", c.GetCIPAPIKey())
	assert.Equal(t, "my-proj.firebaseapp.com", c.GetCIPAuthDomain())

	// default falls back to auth0 when unset
	assert.Equal(t, "auth0", Config{}.GetAuthProvider())
}

func TestResolveDBDriver(t *testing.T) {
	assert.Equal(t, "mongo", (&Config{DB: "mongodb://localhost"}).ResolveDBDriver())
	assert.Equal(t, "mongo", (&Config{DB: "mongodb+srv://x"}).ResolveDBDriver())
	assert.Equal(t, "postgres", (&Config{DB: "postgres://u:p@h/db"}).ResolveDBDriver())
	assert.Equal(t, "postgres", (&Config{DB: "postgresql://u:p@h/db"}).ResolveDBDriver())
	assert.Equal(t, "postgres", (&Config{DB: "mongodb://x", DBDriver: "postgres"}).ResolveDBDriver())
	assert.Equal(t, "mongo", (&Config{DB: "postgres://x", DBDriver: "mongo"}).ResolveDBDriver())
	assert.Equal(t, "postgres", (&Config{DB: "mongodb://x", DBDriver: "postgresql"}).ResolveDBDriver())
	assert.Equal(t, "mongo", (&Config{DB: "postgres://x", DBDriver: "mongodb"}).ResolveDBDriver())
	assert.Equal(t, "postgres", (&Config{DB: "mongodb://x", DBDriver: "Postgres"}).ResolveDBDriver())
	// unknown override falls through to scheme inference
	assert.Equal(t, "postgres", (&Config{DB: "postgres://x", DBDriver: "sqlite"}).ResolveDBDriver())
	assert.Equal(t, "mongo", (&Config{DB: "mongodb://x", DBDriver: "sqlite"}).ResolveDBDriver())
}

func TestReadConfig_UserLookupLimit(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")

	c, err := ReadConfig(false)
	require.NoError(t, err)
	assert.False(t, c.UserLookupLimit.Enforce, "ships in log-only mode")
	assert.Positive(t, c.UserLookupLimit.PerMinute)

	t.Setenv("REEARTH_USERLOOKUPLIMIT_ENFORCE", "true")
	t.Setenv("REEARTH_USERLOOKUPLIMIT_PERMINUTE", "30")
	c, err = ReadConfig(false)
	require.NoError(t, err)
	assert.True(t, c.UserLookupLimit.Enforce)
	assert.Equal(t, 30, c.UserLookupLimit.PerMinute)
}

func TestReadConfig_AnonMailLimitOnlyLogsWithoutTrustedProxies(t *testing.T) {
	const warning = "mail request limit only logs"
	cases := map[string]struct {
		env         map[string]string
		wantEnforce bool
		wantWarning bool
	}{
		"off a managed platform the limit enforces without proxies": {wantEnforce: true},
		"Cloud Run without proxies only logs": {
			env: map[string]string{"K_SERVICE": "accounts"}, wantWarning: true,
		},
		"Kubernetes without proxies only logs": {
			env: map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}, wantWarning: true,
		},
		"a managed platform with proxies enforces": {
			env:         map[string]string{"K_SERVICE": "accounts", "REEARTH_ACCOUNTS_TRUSTED_PROXIES": "10.0.0.0/8"},
			wantEnforce: true,
		},
		"a limit that is off is left alone": {
			env:         map[string]string{"K_SERVICE": "accounts", "REEARTH_ANONMAILLIMIT_PERMINUTE": "0"},
			wantEnforce: true,
		},
		"a limit that already only logs writes no warning": {
			env: map[string]string{"K_SERVICE": "accounts", "REEARTH_ANONMAILLIMIT_ENFORCE": "false"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{
				"SKIP_DOTENV": "1", "K_SERVICE": "", "KUBERNETES_SERVICE_HOST": "", "REEARTH_ACCOUNTS_TRUSTED_PROXIES": "",
			}
			for k, v := range tc.env {
				env[k] = v
			}
			for k, v := range env {
				t.Setenv(k, v)
			}
			var logs bytes.Buffer
			log.SetOutput(&logs)
			t.Cleanup(func() { log.SetOutput(os.Stdout) })

			c, err := ReadConfig(false)
			require.NoError(t, err, "a missing proxy list must not stop the server")
			assert.Equal(t, tc.wantEnforce, c.AnonMailLimit.Enforce)
			if !tc.wantWarning {
				assert.NotContains(t, logs.String(), warning)
				return
			}
			assert.Equal(t, 1, strings.Count(logs.String(), warning))
			assert.Contains(t, logs.String(), "REEARTH_ACCOUNTS_TRUSTED_PROXIES")
			assert.Contains(t, logs.String(), "REEARTH_ANONMAILLIMIT_ENFORCE")
			assert.NotContains(t, logs.String(), "10.0.0.1")
		})
	}
}

var testMaintenanceKey = strings.Repeat("k", 32)

func TestReadConfig_Maintenance(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")

	c, err := ReadConfig(false)
	require.NoError(t, err)
	assert.Equal(t, 30*time.Second, c.MaintenanceInterval)
	assert.Empty(t, c.MaintenanceKey)
	mc := c.Maintenance()
	assert.Equal(t, 10*time.Minute, mc.Lease)
	assert.Equal(t, 2.0, mc.SendsPerSecond)
	assert.Equal(t, 5, mc.Retry.MaxAttempts)
	assert.Equal(t, 720*time.Hour, mc.TTL)

	t.Setenv("REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL", "0")
	t.Setenv("REEARTH_ACCOUNTS_MAINTENANCE_KEY", testMaintenanceKey)
	t.Setenv("REEARTH_ACCOUNTS_MAILER_RATE", "0.5")
	t.Setenv("REEARTH_ACCOUNTS_MAILER_MAX_ATTEMPTS", "3")
	t.Setenv("REEARTH_ACCOUNTS_MAILER_OUTBOX_TTL", "48h")
	c, err = ReadConfig(false)
	require.NoError(t, err)
	assert.Zero(t, c.MaintenanceInterval, "0 turns the loop off")
	assert.Equal(t, testMaintenanceKey, c.MaintenanceKey)
	mc = c.Maintenance()
	assert.Equal(t, 0.5, mc.SendsPerSecond)
	assert.Equal(t, 3, mc.Retry.MaxAttempts)
	assert.Equal(t, 48*time.Hour, mc.TTL)

	for env, value := range map[string]string{
		"REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL": "-1s",
		"REEARTH_ACCOUNTS_MAILER_RATE":          "0",
		"REEARTH_ACCOUNTS_MAILER_MAX_ATTEMPTS":  "0",
		"REEARTH_ACCOUNTS_MAILER_OUTBOX_TTL":    "0s",
		"REEARTH_ACCOUNTS_MAINTENANCE_KEY":      testMaintenanceKey[:31],
	} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, value)
			_, err := ReadConfig(false)
			assert.ErrorContains(t, err, env)
		})
	}
}

func TestReadConfig_MaintenanceKeyWithSurroundingWhitespace(t *testing.T) {
	t.Setenv("SKIP_DOTENV", "1")
	for _, key := range []string{testMaintenanceKey + "\n", testMaintenanceKey + " ", " " + testMaintenanceKey, "\t" + testMaintenanceKey} {
		t.Setenv("REEARTH_ACCOUNTS_MAINTENANCE_KEY", key)
		_, err := ReadConfig(false)
		assert.ErrorContains(t, err, "REEARTH_ACCOUNTS_MAINTENANCE_KEY", "%q", key)
	}
}
