package interactor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/rerror"
)

const (
	emailCheckTimeout   = 3 * time.Second
	userinfoEndpointTTL = time.Hour
)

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
}

type userinfoEndpoint struct {
	expires time.Time
	url     string
}

func NewEmailCheck(c EmailCheckConfig) *EmailCheck {
	return &EmailCheck{config: c, endpoints: map[string]userinfoEndpoint{}, timeout: emailCheckTimeout}
}

// Verify returns nil when u's address is verified, by the stored flag or by
// the provider behind login. A missing email_verified counts as verified.
func (c *EmailCheck) Verify(ctx context.Context, u *user.User, login interfaces.Login) error {
	if c.config.Off || u.Verification().IsVerified() {
		return nil
	}
	if !c.fromProvider(u, login) {
		return interfaces.ErrEmailNotVerified
	}
	email, verified := login.Email, login.EmailVerified
	if email == "" || verified == nil {
		var err error
		if email, verified, err = c.askIssuer(ctx, u.ID(), login); err != nil {
			return err
		}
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
// provider. Accounts is the provider of a reearth login, so only the stored
// flag speaks for it.
func (c *EmailCheck) fromProvider(u *user.User, login interfaces.Login) bool {
	return login.Token != "" &&
		slices.Contains(c.config.AllowedISS, login.Issuer) &&
		u.Auths().Has(login.Sub) &&
		!user.AuthFrom(login.Sub).IsReearth()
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
	ui, err := requestUserInfo(ctx, endpoint, login.Token)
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
	if ok && time.Now().Before(e.expires) {
		return e.url, nil
	}
	conf, err := getOpenIDConfiguration(ctx, iss)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.endpoints[iss] = userinfoEndpoint{expires: time.Now().Add(userinfoEndpointTTL), url: conf.UserinfoEndpoint}
	return conf.UserinfoEndpoint, nil
}

// sameEmail ignores case. The length check stops EqualFold from matching an
// ASCII letter with a longer look-alike, such as k with the Kelvin sign.
func sameEmail(a, b string) bool {
	return a != "" && len(a) == len(b) && strings.EqualFold(a, b)
}
