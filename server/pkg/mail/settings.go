package mail

import (
	"errors"
	"fmt"
	netmail "net/mail"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Settings names the operator in the mails.
type Settings struct {
	ServiceName string `envconfig:"REEARTH_ACCOUNTS_MAIL_SERVICE_NAME"`
	// SupportEmail empty leaves out the contact paragraph.
	SupportEmail  string `envconfig:"REEARTH_ACCOUNTS_MAIL_SUPPORT_EMAIL"`
	CommunityName string `envconfig:"REEARTH_ACCOUNTS_MAIL_COMMUNITY_NAME"`
	// CommunityURL empty leaves out the community paragraph.
	CommunityURL string `envconfig:"REEARTH_ACCOUNTS_MAIL_COMMUNITY_URL"`
}

func DefaultSettings() Settings {
	return Settings{
		ServiceName:   "Re:Earth",
		SupportEmail:  "info@reearth.io",
		CommunityName: "Discord",
		CommunityURL:  "https://discord.com/invite/XJhYkQQDAu",
	}
}

func (s Settings) check() error {
	for _, f := range []struct{ env, value string }{
		{"REEARTH_ACCOUNTS_MAIL_SERVICE_NAME", s.ServiceName},
		{"REEARTH_ACCOUNTS_MAIL_SUPPORT_EMAIL", s.SupportEmail},
		{"REEARTH_ACCOUNTS_MAIL_COMMUNITY_NAME", s.CommunityName},
		{"REEARTH_ACCOUNTS_MAIL_COMMUNITY_URL", s.CommunityURL},
	} {
		if !utf8.ValidString(f.value) || strings.ContainsFunc(f.value, unicode.IsControl) {
			return fmt.Errorf("%s must be UTF-8 text without control characters", f.env)
		}
	}
	if strings.TrimSpace(s.ServiceName) == "" {
		return errors.New("REEARTH_ACCOUNTS_MAIL_SERVICE_NAME must not be empty")
	}
	if s.SupportEmail != "" {
		if a, err := netmail.ParseAddress(s.SupportEmail); err != nil || a.Address != s.SupportEmail {
			return errors.New("REEARTH_ACCOUNTS_MAIL_SUPPORT_EMAIL must be one plain email address")
		}
	}
	if s.CommunityURL != "" {
		if !isWebURL(s.CommunityURL) {
			return errors.New("REEARTH_ACCOUNTS_MAIL_COMMUNITY_URL must be an absolute http or https URL")
		}
		if strings.TrimSpace(s.CommunityName) == "" {
			return errors.New("REEARTH_ACCOUNTS_MAIL_COMMUNITY_NAME must not be empty while REEARTH_ACCOUNTS_MAIL_COMMUNITY_URL is set")
		}
	}
	return nil
}

// isWebURL reports whether s is an absolute http or https URL with a host.
func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}
