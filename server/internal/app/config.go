package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/kelseyhightower/envconfig"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/ratelimit"
	"github.com/reearth/reearth-accounts/server/internal/app/clientip"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/usecase/maintenance"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearth-accounts/server/pkg/outbox"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/appx"
)

const configPrefix = "reearth"

type Config struct {
	Port     string `default:"8090" envconfig:"PORT"`
	Dev      bool
	DB       string   `default:"mongodb://localhost" envconfig:"REEARTH_ACCOUNTS_DB"`
	DBName   string   `default:"reearth-account" envconfig:"REEARTH_ACCOUNTS_DB_NAME"`
	DBDriver string   `envconfig:"REEARTH_ACCOUNTS_DB_DRIVER"`
	Origins  []string `envconfig:"REEARTH_ACCOUNTS_ORIGINS"`
	Host     string   `default:"0.0.0.0" envconfig:"HOST"`

	// TrustedProxies lists the proxies (CIDRs or single IPs) whose
	// X-Forwarded-For hop is read as the client IP. Empty means the client IP
	// is the connection address.
	TrustedProxies       []string       `envconfig:"REEARTH_ACCOUNTS_TRUSTED_PROXIES"`
	TrustedProxyPrefixes []netip.Prefix `ignored:"true"`

	GCPProject string `envconfig:"GOOGLE_CLOUD_PROJECT"`
	Cert       CertConfig
	Policy     PolicyConfig

	// mock
	Mock_Auth bool `envconfig:"REEARTH_MOCK_AUTH" pp:",omitempty"`

	// LocalIssuer is read by ReadConfig from REEARTH_ACCOUNTS_LOCAL_ISSUER
	// alone. envconfig would also accept a prefixed spelling of the name.
	LocalIssuer bool `ignored:"true" pp:",omitempty"`

	// auth
	Auth     AuthConfigs `pp:",omitempty"`
	Auth_ISS string      `pp:",omitempty"`
	Auth_AUD string      `pp:",omitempty"`
	Auth_ALG *string     `pp:",omitempty"`
	Auth_TTL *int        `pp:",omitempty"`
	Auth0    Auth0Config `pp:",omitempty"`

	CIP          CIPConfig `pp:",omitempty"`
	AuthProvider string    `default:"auth0" envconfig:"REEARTH_ACCOUNTS_AUTH_PROVIDER" pp:",omitempty"`

	// AnonMailResponseFloor is the shortest time createVerification and
	// startPasswordReset take to answer. Keep it above the slowest mail or IdP
	// send; a slower send logs an error. 0 turns it off.
	AnonMailResponseFloor time.Duration `default:"1500ms" envconfig:"REEARTH_ACCOUNTS_ANON_MAIL_RESPONSE_FLOOR"`
	// MFARecoveryMaxAuthAge is how recent the token's auth_time must be to
	// regenerate an MFA recovery code. 0 turns the check off.
	MFARecoveryMaxAuthAge time.Duration `envconfig:"REEARTH_ACCOUNTS_MFA_RECOVERY_MAX_AUTH_AGE"`
	// AuthTimeClaim names a token claim that carries the login time when the
	// identity provider cannot set auth_time itself (Auth0 restricts it).
	// Its value must be a NumericDate (epoch seconds). When the claim is
	// present but not a number, the login counts as too old. Empty reads only
	// auth_time. Claims that do not record the login time (iat, exp, sub,
	// and the others adapter.NewLoginTimeSource lists) fail startup.
	AuthTimeClaim string `envconfig:"REEARTH_ACCOUNTS_AUTH_TIME_CLAIM"`

	GraphQL GraphQLConfig

	Mailer       mailprovider.Env
	MailSettings mailprovider.Settings `ignored:"true"`

	// MailContent starts from mail.DefaultSettings. A variable that is set but
	// empty replaces the default.
	MailContent  mail.Settings
	MailRenderer *mail.Renderer `ignored:"true"`

	MailerMaxAttempts   int           `default:"5" envconfig:"REEARTH_ACCOUNTS_MAILER_MAX_ATTEMPTS"`
	MailerOutboxTTL     time.Duration `default:"720h" envconfig:"REEARTH_ACCOUNTS_MAILER_OUTBOX_TTL"`
	MailerRate          float64       `default:"2" envconfig:"REEARTH_ACCOUNTS_MAILER_RATE"`
	MaintenanceInterval time.Duration `default:"30s" envconfig:"REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL"`
	MaintenanceKey      string        `envconfig:"REEARTH_ACCOUNTS_MAINTENANCE_KEY"`

	// UserLookupLimit caps user lookups per viewer (ADR-0003 decision 6).
	UserLookupLimit ratelimit.Config
	// AnonMailLimit caps createVerification and startPasswordReset requests
	// per client IP. PerMinute 0 turns it off. On a managed platform it only
	// logs until TrustedProxies is set.
	AnonMailLimit AnonMailLimitConfig

	PolicyWebhookSecret string `envconfig:"REEARTH_ACCOUNTS_POLICY_WEBHOOK_SECRET"`

	SignupSecret   string `envconfig:"REEARTH_ACCOUNTS_SIGNUP_SECRET"`
	HostWeb        string
	Reearth_API    string
	Reearth_Web    string
	Reearth_GCS    string
	Published_Host string

	// cerbos
	CerbosUseSSL bool   `envconfig:"REEARTH_ACCOUNTS_CERBOS_USE_SSL" default:"true"`
	CerbosHost   string `envconfig:"CERBOS_HOST"`

	// Storage
	StorageIsLocal          bool   `envconfig:"REEARTH_ACCOUNTS_STORAGE_IS_LOCAL"`
	StorageBucketName       string `envconfig:"REEARTH_ACCOUNTS_STORAGE_BUCKET_NAME" default:"reearth"`
	StorageEmulatorEnabled  bool   `envconfig:"REEARTH_ACCOUNTS_STORAGE_EMULATOR_ENABLED"`
	StorageEmulatorEndpoint string `envconfig:"REEARTH_ACCOUNTS_STORAGE_EMULATOR_ENDPOINT"`

	// REST
	RestAPIKey       string `envconfig:"REEARTH_ACCOUNTS_REST_API_KEY"`
	SyncSSOAPIKey    string `envconfig:"REEARTH_ACCOUNTS_SYNC_SSO_API_KEY"`
	SwaggerBasicUser string `envconfig:"REEARTH_ACCOUNTS_SWAGGER_BASIC_USER"`
	SwaggerBasicPass string `envconfig:"REEARTH_ACCOUNTS_SWAGGER_BASIC_PASS"`

	// ServiceCallers registers the OAuth clients that may call accounts with no
	// user behind them (ADR-0002).
	ServiceCallers ServiceCallers `envconfig:"REEARTH_ACCOUNTS_SERVICE_CALLERS" pp:",omitempty"`

	// HTTP server timeouts
	ServerIdleTimeout       time.Duration `envconfig:"REEARTH_ACCOUNTS_SERVER_IDLE_TIMEOUT" default:"120s"`
	ServerReadHeaderTimeout time.Duration `envconfig:"REEARTH_ACCOUNTS_SERVER_READ_HEADER_TIMEOUT" default:"10s"`
	ServerReadTimeout       time.Duration `envconfig:"REEARTH_ACCOUNTS_SERVER_READ_TIMEOUT" default:"10s"`

	// OpenTelemetry
	OtelEnabled            bool          `envconfig:"REEARTH_ACCOUNTS_OTEL_ENABLED" default:"false"`
	OtelEndpoint           string        `envconfig:"REEARTH_ACCOUNTS_OTEL_ENDPOINT" default:"localhost:4317"`
	OtelExporterType       string        `envconfig:"REEARTH_ACCOUNTS_OTEL_EXPORTER_TYPE" default:"gcp"` // otlp, jaeger, or gcp
	OtelInsecure           bool          `envconfig:"REEARTH_ACCOUNTS_OTEL_INSECURE" default:"false"`    // skip TLS for otlp/jaeger (gcp always uses TLS)
	OtelBatchTimeout       time.Duration `envconfig:"REEARTH_ACCOUNTS_OTEL_BATCH_TIMEOUT" default:"1s"`
	OtelMaxExportBatchSize int           `envconfig:"REEARTH_ACCOUNTS_OTEL_MAX_EXPORT_BATCH_SIZE" default:"512"`
	OtelMaxQueueSize       int           `envconfig:"REEARTH_ACCOUNTS_OTEL_MAX_QUEUE_SIZE" default:"2048"`
	OtelSamplingRatio      float64       `envconfig:"REEARTH_ACCOUNTS_OTEL_SAMPLING_RATIO" default:"1.0"` // 0.0 to 1.0
}

// ResolveDBDriver honors REEARTH_ACCOUNTS_DB_DRIVER (case-insensitive) and
// otherwise infers from the DB URI scheme, defaulting to mongo.
func (c *Config) ResolveDBDriver() string {
	if c.DBDriver != "" {
		switch strings.ToLower(c.DBDriver) {
		case "postgres", "postgresql":
			return "postgres"
		case "mongo", "mongodb":
			return "mongo"
		}
	}
	db := strings.ToLower(c.DB)
	if strings.HasPrefix(db, "postgres://") || strings.HasPrefix(db, "postgresql://") {
		return "postgres"
	}
	return "mongo"
}

type AuthConfig struct {
	ISS      string
	AUD      []string
	ALG      *string
	TTL      *int
	ClientID *string
}

type Auth0Config struct {
	Domain       string
	Audience     string
	ClientID     string
	ClientSecret string
	HTTPTimeout  time.Duration `envconfig:"REEARTH_ACCOUNTS_AUTH0_HTTP_TIMEOUT" default:"5s"`
	WebClientID  string
}

type CIPConfig struct {
	// ProjectID is the CIP / Firebase project id. When set, a CIP JWT provider
	// (ISS=https://securetoken.google.com/<ProjectID>, AUD=[<ProjectID>]) is
	// appended to Config.Auths(), and the Firebase Admin SDK targets this project.
	ProjectID string `envconfig:"REEARTH_ACCOUNTS_CIP_PROJECT_ID"`
	// TenantID is an optional GCIP multi-tenant id. Issuer/audience are unchanged;
	// it only scopes Admin SDK management calls to the tenant.
	TenantID string `envconfig:"REEARTH_ACCOUNTS_CIP_TENANT_ID"`
	// APIKey is the public client API key advertised via authConfig (not a secret).
	APIKey string `envconfig:"REEARTH_ACCOUNTS_CIP_API_KEY"`
	// AuthDomain is the public client auth domain advertised via authConfig.
	AuthDomain  string        `envconfig:"REEARTH_ACCOUNTS_CIP_AUTH_DOMAIN"`
	HTTPTimeout time.Duration `envconfig:"REEARTH_ACCOUNTS_CIP_HTTP_TIMEOUT" default:"5s"`
}

// AuthConfig builds the JWT validation parameters for CIP-issued ID tokens.
// Returns nil when CIP is unconfigured, so Config.Auths() stays unchanged.
func (c CIPConfig) AuthConfig() *AuthConfig {
	if c.ProjectID == "" {
		return nil
	}
	return &AuthConfig{
		ISS: "https://securetoken.google.com/" + c.ProjectID,
		AUD: []string{c.ProjectID},
		// ALG omitted: appx defaults to RS256, which is what CIP uses.
	}
}

type CertConfig struct {
	IP                net.IP
	PubSubTopicIssue  string
	PubSubTopicRevoke string
}

func (c Config) Auths() (res []appx.JWTProvider) {
	if ac := c.Auth0.AuthConfig(); ac != nil {
		a := appx.JWTProvider{
			ISS: ac.ISS,
			AUD: ac.AUD,
			ALG: ac.ALG,
			TTL: ac.TTL,
		}
		res = append(res, a)
	}
	if c.Auth_ISS != "" {
		var aud []string
		if len(c.Auth_AUD) > 0 {
			aud = []string{c.Auth_AUD}
		}
		a := appx.JWTProvider{
			ISS: c.Auth_ISS,
			AUD: aud,
			ALG: c.Auth_ALG,
			TTL: c.Auth_TTL,
		}
		res = append(res, a)
	}
	if ac := c.CIP.AuthConfig(); ac != nil {
		res = append(res, appx.JWTProvider{
			ISS: ac.ISS,
			AUD: ac.AUD,
			ALG: ac.ALG,
			TTL: ac.TTL,
		})
	}
	return append(res, c.Auth...)
}

type AuthConfigs []appx.JWTProvider

// Decode is a custom decoder for AuthConfigs
func (ipd *AuthConfigs) Decode(value string) error {
	var providers []appx.JWTProvider
	if err := json.Unmarshal([]byte(value), &providers); err != nil {
		return fmt.Errorf("invalid identity providers json: %w", err)
	}

	*ipd = providers
	return nil
}

func (a AuthConfig) JWTProvider() appx.JWTProvider {
	return appx.JWTProvider{
		ISS: a.ISS,
		AUD: a.AUD,
		ALG: a.ALG,
		TTL: a.TTL,
	}
}

func (c Auth0Config) AuthConfig() *AuthConfig {
	domain := c.Domain
	if c.Domain == "" {
		return nil
	}
	if !strings.HasPrefix(domain, "https://") && !strings.HasPrefix(domain, "http://") {
		domain = "https://" + domain
	}
	if !strings.HasSuffix(domain, "/") {
		domain = domain + "/"
	}
	aud := []string{}
	if c.Audience != "" {
		aud = append(aud, c.Audience)
	}
	return &AuthConfig{
		ISS: domain,
		AUD: aud,
	}
}

// AnonMailLimitConfig is ratelimit.Config with defaults that enforce: each of
// these requests can hold a request slot for AnonMailResponseFloor.
type AnonMailLimitConfig struct {
	Enforce   bool `default:"true"`
	PerMinute int  `default:"10"`
	Burst     int  `default:"5"`
}

type PolicyConfig struct {
	Default *workspace.PolicyID
}

func ReadConfig(debug bool) (*Config, error) {
	// load .env unless explicitly skipped (e.g. docker-compose with env_file)
	if os.Getenv("SKIP_DOTENV") == "" {
		if err := godotenv.Load(".env"); err != nil && !os.IsNotExist(err) {
			return nil, err
		} else if err == nil {
			applog.Info(context.Background(), "config: .env loaded")
		}
	}

	c := Config{MailContent: mail.DefaultSettings()}
	if err := envconfig.Process(configPrefix, &c); err != nil {
		return nil, err
	}
	if c.AnonMailResponseFloor < 0 {
		return nil, fmt.Errorf("REEARTH_ACCOUNTS_ANON_MAIL_RESPONSE_FLOOR must not be negative, got %s", c.AnonMailResponseFloor)
	}
	if c.MFARecoveryMaxAuthAge < 0 {
		return nil, fmt.Errorf("REEARTH_ACCOUNTS_MFA_RECOVERY_MAX_AUTH_AGE must not be negative, got %s", c.MFARecoveryMaxAuthAge)
	}
	if _, err := adapter.NewLoginTimeSource(c.AuthTimeClaim); err != nil {
		return nil, fmt.Errorf("REEARTH_ACCOUNTS_AUTH_TIME_CLAIM: %w", err)
	}

	if err := c.ServiceCallers.checkIssuers(c.Auths()); err != nil {
		return nil, fmt.Errorf("REEARTH_ACCOUNTS_SERVICE_CALLERS: %w", err)
	}

	if v := os.Getenv(localIssuerEnv); v != "" {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("%s: not a boolean", localIssuerEnv)
		}
		c.LocalIssuer = on
	}
	if c.LocalIssuer {
		if p := managedPlatform(); p != "" {
			return nil, fmt.Errorf("%s is for a developer machine and must not be set on %s", localIssuerEnv, p)
		}
	}
	if err := checkTrustedURLs(c.Auths(), c.ServiceCallers, c.LocalIssuer); err != nil {
		return nil, fmt.Errorf("untrusted token URL (ADR-0002 decision 11.6); each issuer and JWKS URI must be https on a DNS name: %w", err)
	}

	proxies, err := clientip.ParseTrustedProxies(c.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("REEARTH_ACCOUNTS_TRUSTED_PROXIES: %w", err)
	}
	c.TrustedProxyPrefixes = proxies
	if c.mailLimitNeedsTrustedProxies(managedPlatform()) {
		c.AnonMailLimit.Enforce = false
		applog.Warn(context.Background(), "config: mail request limit only logs: on a managed platform REEARTH_ANONMAILLIMIT_ENFORCE needs REEARTH_ACCOUNTS_TRUSTED_PROXIES")
	}

	if err := c.checkMaintenance(); err != nil {
		return nil, err
	}

	ms, err := mailprovider.Parse(c.Mailer, c.Dev)
	if err != nil {
		return nil, err
	}
	c.MailSettings = ms

	mr, err := mail.NewRenderer(c.MailContent)
	if err != nil {
		return nil, err
	}
	c.MailRenderer = mr

	if debug {
		c.Dev = true
	}
	return &c, nil
}

func (c *Config) checkMaintenance() error {
	switch {
	case c.MailerMaxAttempts < 1:
		return fmt.Errorf("REEARTH_ACCOUNTS_MAILER_MAX_ATTEMPTS must be at least 1, got %d", c.MailerMaxAttempts)
	case c.MailerOutboxTTL <= 0:
		return fmt.Errorf("REEARTH_ACCOUNTS_MAILER_OUTBOX_TTL must be positive, got %s", c.MailerOutboxTTL)
	case c.MailerRate <= 0:
		return fmt.Errorf("REEARTH_ACCOUNTS_MAILER_RATE must be positive, got %v", c.MailerRate)
	case c.MaintenanceInterval < 0:
		return fmt.Errorf("REEARTH_ACCOUNTS_MAINTENANCE_INTERVAL must not be negative, got %s", c.MaintenanceInterval)
	case c.MaintenanceKey == "":
		return nil
	case strings.TrimSpace(c.MaintenanceKey) != c.MaintenanceKey:
		return errors.New("REEARTH_ACCOUNTS_MAINTENANCE_KEY must not start or end with whitespace")
	case len(c.MaintenanceKey) < maintenance.MinKeyLen:
		return fmt.Errorf("REEARTH_ACCOUNTS_MAINTENANCE_KEY must be at least %d bytes, got %d", maintenance.MinKeyLen, len(c.MaintenanceKey))
	}
	return nil
}

func (c *Config) Maintenance() maintenance.Config {
	retry := outbox.DefaultRetryPolicy
	retry.MaxAttempts = c.MailerMaxAttempts
	return maintenance.Config{Lease: outbox.ClaimLease, Retry: retry, SendsPerSecond: c.MailerRate, TTL: c.MailerOutboxTTL}
}

type GraphQLConfig struct {
	ComplexityLimit int `default:"6000"`
	DepthLimit      int `default:"10"`
}

// mailLimitNeedsTrustedProxies reports a mail limit that would refuse every
// caller together: without trusted proxies the client IP on a managed
// platform is the platform's proxy, so all callers share one bucket.
func (c *Config) mailLimitNeedsTrustedProxies(platform string) bool {
	return platform != "" && c.AnonMailLimit.Enforce && c.AnonMailLimit.PerMinute > 0 && len(c.TrustedProxyPrefixes) == 0
}

const localIssuerEnv = "REEARTH_ACCOUNTS_LOCAL_ISSUER"

// managedPlatform names the hosting platform when its runtime sets a marker
// variable. A single-label host resolves through the platform's search
// domains there, so the local issuer switch could reach in-cluster services.
func managedPlatform() string {
	switch {
	case os.Getenv("K_SERVICE") != "":
		return "Cloud Run"
	case os.Getenv("KUBERNETES_SERVICE_HOST") != "":
		return "Kubernetes"
	}
	return ""
}

func (c Config) Print() string {
	s := fmt.Sprintf("%+v", c)
	// Mask credential-like values so the startup log line doesn't leak them.
	// fmt's "%+v" ignores the `pp:",omitempty"` tags used elsewhere in this
	// struct, so every secret field must be listed here explicitly.
	for _, secret := range []string{
		c.DB, c.RestAPIKey, c.SwaggerBasicPass,
		c.Auth0.ClientSecret, c.SignupSecret, c.SyncSSOAPIKey,
		c.Mailer.SendGridAPIKey, c.Mailer.CloudflareAPIToken, c.PolicyWebhookSecret,
		c.MaintenanceKey,
	} {
		if secret == "" {
			continue
		}
		s = strings.ReplaceAll(s, secret, "***")
	}
	return s
}

// Auth0ConfigProvider interface implementation
func (c Config) GetAuth0Domain() string {
	return c.Auth0.Domain
}

func (c Config) GetAuth0Audience() string {
	return c.Auth0.Audience
}

func (c Config) GetAuth0WebClientID() string {
	return c.Auth0.WebClientID
}

// GetAuthProvider returns the configured primary provider for management/advertisement
// ("auth0" | "cip"). Defaults to "auth0" when unset.
func (c Config) GetAuthProvider() string {
	if c.AuthProvider == "" {
		return "auth0"
	}
	return c.AuthProvider
}

func (c Config) GetCIPProjectID() string  { return c.CIP.ProjectID }
func (c Config) GetCIPTenantID() string   { return c.CIP.TenantID }
func (c Config) GetCIPAPIKey() string     { return c.CIP.APIKey }
func (c Config) GetCIPAuthDomain() string { return c.CIP.AuthDomain }
