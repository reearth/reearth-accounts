// Package ratelimit limits how many users one viewer can look up (ADR-0003
// decision 6), how many verification or password-reset mails one address can
// ask for, and how many email checks of one user reach the identity provider.
// Buckets are in memory and per instance: with N replicas a caller gets up to
// N times the configured budget. The load balancer limits per IP across
// instances.
package ratelimit

import (
	"context"
	"fmt"
	"net/netip"
	"sync"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"golang.org/x/time/rate"
)

const (
	idleTTL       = 10 * time.Minute
	sweepInterval = time.Minute
)

type Config struct {
	// Enforce rejects over-budget calls. When false, they are only logged.
	Enforce   bool `default:"false"`
	PerMinute int  `default:"120"`
	Burst     int  `default:"60"`
}

type Limiter struct {
	// exceeded is the log message for an over-budget call. Log sinks filter on it.
	exceeded string
	enforce  bool
	limit    rate.Limit
	burst    int
	now      func() time.Time

	mu        sync.Mutex
	viewers   map[string]*bucket
	lastSweep time.Time
}

type bucket struct {
	tokens *rate.Limiter
	seen   time.Time
}

// New limits user lookups. It returns nil, which allows everything, when
// PerMinute is not positive.
func New(cfg Config) *Limiter {
	return newLimiter(cfg, "user lookup rate limit exceeded")
}

// NewMailRequests limits requests for a verification or password-reset mail.
// Like New, it returns nil when PerMinute is not positive.
func NewMailRequests(cfg Config) *Limiter {
	return newLimiter(cfg, "mail request rate limit exceeded")
}

// NewEmailChecks limits the email checks of one user that reach the identity
// provider, so that one user's retries cannot use up the provider's rate limit.
func NewEmailChecks() *Limiter {
	return newLimiter(Config{Enforce: true, PerMinute: 6, Burst: 5}, "email check rate limit exceeded")
}

func newLimiter(cfg Config, exceeded string) *Limiter {
	if cfg.PerMinute <= 0 {
		return nil
	}
	return &Limiter{
		exceeded: exceeded,
		enforce:  cfg.Enforce,
		limit:    rate.Limit(float64(cfg.PerMinute) / 60),
		burst:    max(cfg.Burst, 1),
		now:      time.Now,
		viewers:  map[string]*bucket{},
	}
}

// Allow takes n calls from the viewer's budget. An over-budget call is
// logged, and rejected only in enforce mode.
func (l *Limiter) Allow(ctx context.Context, viewer, op string, n int) bool {
	if l == nil || n <= 0 {
		return true
	}
	if l.take(viewer, n) {
		return true
	}
	applog.Warn(ctx, l.exceeded, applog.LimitKey(viewer), applog.Operation(op), applog.Count(n), applog.Enforced(l.enforce))
	return !l.enforce
}

func (l *Limiter) take(viewer string, n int) bool {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()

	if now.Sub(l.lastSweep) > sweepInterval {
		for k, b := range l.viewers {
			if now.Sub(b.seen) > idleTTL {
				delete(l.viewers, k)
			}
		}
		l.lastSweep = now
	}

	b, ok := l.viewers[viewer]
	if !ok {
		b = &bucket{tokens: rate.NewLimiter(l.limit, l.burst)}
		l.viewers[viewer] = b
	}
	b.seen = now
	return b.tokens.AllowN(now, n)
}

// ViewerKey identifies who is looking users up: the registered client for a
// client call, so a client cannot buy fresh buckets by acting for many users;
// otherwise the signed-in user, or the client IP for an anonymous caller.
func ViewerKey(cc *adapter.ClientCall, u *user.User, clientIP string) string {
	if cc != nil {
		return fmt.Sprintf("client:%q|%q", cc.Issuer, cc.Client.ID)
	}
	if u != nil {
		return "user:" + u.ID().String()
	}
	return IPKey(clientIP)
}

// IPKey identifies a caller by client IP alone. An IPv6 caller is its /64:
// a network hands one subscriber at least that many addresses.
func IPKey(clientIP string) string {
	if a, err := netip.ParseAddr(clientIP); err == nil && a.Is6() && !a.Is4In6() {
		if p, err := a.Prefix(64); err == nil {
			return "ip:" + p.String()
		}
	}
	return "ip:" + clientIP
}
