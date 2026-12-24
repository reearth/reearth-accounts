package interactor

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/rerror"
)

const (
	emailCheckTimeout   = 3 * time.Second
	userinfoEndpointTTL = time.Hour
	noUserinfoTTL       = 5 * time.Minute
)

// emailCheckHTTPClient follows no redirect. Otherwise a redirect could send the
// user's token to another host, or let that host answer for the issuer.
var emailCheckHTTPClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       emailCheckTimeout,
}

type EmailCheckConfig struct {
	AllowedISS []string
	// AllowIssuerCall limits how often one user's checks reach the issuer.
	AllowIssuerCall func(context.Context, user.ID) bool
	// Off is for mock auth only: its requests carry no token to check.
	Off bool
}

// EmailCheck decides whether a user's email address is verified. It never
// stores the answer: the stored flag also opens password sign-in.
type EmailCheck struct {
	config    EmailCheckConfig
	endpoints map[string]userinfoEndpoint
	mu        sync.Mutex
	timeout   time.Duration
	now       func() time.Time
}

type userinfoEndpoint struct {
	expires time.Time
	url     string
}

func NewEmailCheck(c EmailCheckConfig) *EmailCheck {
	return &EmailCheck{config: c, endpoints: map[string]userinfoEndpoint{}, timeout: emailCheckTimeout, now: time.Now}
}

// Verify returns nil when u's address is verified, by the stored flag or by
// the provider behind login. A missing email_verified counts as verified.
func (c *EmailCheck) Verify(ctx context.Context, u *user.User, login interfaces.Login) error {
	if c.config.Off || u.Verification().IsVerified() {
		return nil
	}
	// Accounts is the provider of a reearth login, so only the stored flag
	// speaks for it.
	if user.AuthFrom(login.Sub).IsReearth() {
		return interfaces.ErrEmailNotVerified
	}
	if !c.fromProvider(u, login) {
		return interfaces.ErrSignInAgain
	}
	email, verified := login.Email, login.EmailVerified
	if email == "" || verified == nil {
		var err error
		if email, verified, err = c.askIssuer(ctx, u.ID(), login); err != nil {
			return err
		}
	}
	if email == "" {
		applog.Warn(ctx, "issuer gave no email address", applog.UserID(u.ID()))
		return interfaces.ErrEmailMismatch
	}
	if !sameEmail(email, u.Email()) {
		return interfaces.ErrEmailMismatch
	}
	if verified != nil && !*verified {
		return interfaces.ErrEmailNotVerified
	}
	return nil
}

// fromProvider reports whether login is u's own login at a configured
// provider.
func (c *EmailCheck) fromProvider(u *user.User, login interfaces.Login) bool {
	return login.Token != "" &&
		slices.Contains(c.config.AllowedISS, login.Issuer) &&
		u.Auths().Has(login.Sub)
}

func (c *EmailCheck) askIssuer(ctx context.Context, uid user.ID, login interfaces.Login) (string, *bool, error) {
	if c.config.AllowIssuerCall != nil && !c.config.AllowIssuerCall(ctx, uid) {
		return "", nil, interfaces.ErrTooManyEmailChecks
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	endpoint, err := c.userinfoEndpoint(ctx, login.Issuer)
	if err != nil {
		return "", nil, rerror.ErrInternalByWithContext(ctx, err)
	}
	if endpoint == "" {
		return login.Email, login.EmailVerified, nil
	}
	ui, err := requestUserInfo(ctx, emailCheckHTTPClient, endpoint, login.Token)
	if errors.Is(err, errUserInfoRefused) {
		return "", nil, interfaces.ErrSignInAgain
	}
	if err != nil {
		return "", nil, rerror.ErrInternalByWithContext(ctx, err)
	}
	// ui.Error is the issuer's text and could repeat the token.
	if ui.Error != "" || ui.Sub != login.Sub {
		return "", nil, rerror.ErrInternalByWithContext(ctx, errors.New("userinfo answer is not for this login"))
	}
	email, verified := login.Email, login.EmailVerified
	if ui.Email != "" {
		email = ui.Email
	}
	if ui.EmailVerified != nil {
		v := bool(*ui.EmailVerified)
		verified = &v
	}
	return email, verified, nil
}

// userinfoEndpoint returns "" for an issuer that has none.
func (c *EmailCheck) userinfoEndpoint(ctx context.Context, iss string) (string, error) {
	c.mu.Lock()
	e, ok := c.endpoints[iss]
	c.mu.Unlock()
	if ok && c.now().Before(e.expires) {
		return e.url, nil
	}
	conf, err := getOpenIDConfiguration(ctx, emailCheckHTTPClient, iss)
	if err != nil {
		return "", err
	}
	endpoint, err := conf.userinfoEndpointOf(iss)
	if err != nil {
		return "", err
	}
	ttl := userinfoEndpointTTL
	if endpoint == "" {
		ttl = noUserinfoTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endpoints[iss] = userinfoEndpoint{expires: c.now().Add(ttl), url: endpoint}
	return endpoint, nil
}

// userinfoEndpointOf returns "" only when the document is iss's own and
// complete, so that an error page is not read as an issuer without userinfo.
func (c OpenIDConfiguration) userinfoEndpointOf(iss string) (string, error) {
	if strings.TrimSuffix(c.Issuer, "/") != strings.TrimSuffix(iss, "/") {
		return "", errors.New("discovery document is not from this issuer")
	}
	if c.UserinfoEndpoint == "" {
		if c.JWKSURI == "" {
			return "", errors.New("discovery document is incomplete")
		}
		return "", nil
	}
	return c.UserinfoEndpoint, checkUserinfoURL(iss, c.UserinfoEndpoint)
}

// checkUserinfoURL allows http only for an http issuer, which the config
// accepts only on a developer machine.
func checkUserinfoURL(iss, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return errors.New("userinfo endpoint is not a URL")
	}
	if u.Scheme == "https" || u.Scheme == "http" && strings.HasPrefix(iss, "http://") {
		return nil
	}
	return errors.New("userinfo endpoint is not https")
}

// sameEmail ignores the case of A-Z only. Unicode case folding would match
// letters that belong to different mailboxes.
func sameEmail(a, b string) bool {
	return a != "" && lowerASCII(a) == lowerASCII(b)
}

func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
