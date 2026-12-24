package mail

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewRenderer_Settings(t *testing.T) {
	const (
		name          = "REEARTH_ACCOUNTS_MAIL_SERVICE_NAME"
		support       = "REEARTH_ACCOUNTS_MAIL_SUPPORT_EMAIL"
		communityName = "REEARTH_ACCOUNTS_MAIL_COMMUNITY_NAME"
		communityURL  = "REEARTH_ACCOUNTS_MAIL_COMMUNITY_URL"
	)
	tests := []struct {
		name    string
		edit    func(*Settings)
		wantErr string
	}{
		{"defaults", func(*Settings) {}, ""},
		{"no contacts", func(s *Settings) { s.SupportEmail, s.CommunityName, s.CommunityURL = "", "", "" }, ""},
		{"plain http community", func(s *Settings) { s.CommunityURL = "http://forum.example.com" }, ""},
		{"upper-case scheme", func(s *Settings) { s.CommunityURL = "HTTPS://forum.example.com" }, ""},

		{"empty name", func(s *Settings) { s.ServiceName = "" }, name},
		{"blank name", func(s *Settings) { s.ServiceName = "  " }, name},
		{"line break in name", func(s *Settings) { s.ServiceName = "Maps\r\nBcc: x@example.com" }, name},
		{"C1 control in name", func(s *Settings) { s.ServiceName = "Maps\u0085" }, name},
		{"invisible name", func(s *Settings) { s.ServiceName = "\u200b" }, name},
		{"text direction override in name", func(s *Settings) { s.ServiceName = "Maps\u202e" }, name},
		{"line separator in name", func(s *Settings) { s.ServiceName = "Maps\u2028" }, name},
		{"invalid UTF-8 in name", func(s *Settings) { s.ServiceName = "Maps\xff" }, name},

		{"line break in support email", func(s *Settings) { s.SupportEmail = "help@example.com\n" }, support},
		{"support email with a name", func(s *Settings) { s.SupportEmail = "Help <help@example.com>" }, support},
		{"support email in brackets", func(s *Settings) { s.SupportEmail = "<help@example.com>" }, support},
		{"two support emails", func(s *Settings) { s.SupportEmail = "a@example.com, b@example.com" }, support},
		{"support email with a mailto field", func(s *Settings) { s.SupportEmail = "a?subject=x@example.com" }, support},
		{"support email that is no address", func(s *Settings) { s.SupportEmail = "example.com" }, support},

		{"tab in community name", func(s *Settings) { s.CommunityName = "For\tum" }, communityName},
		{"control character in an unused community name", func(s *Settings) { s.CommunityName, s.CommunityURL = "\x00", "" }, communityName},
		{"empty community name with a URL", func(s *Settings) { s.CommunityName = "" }, communityName},
		{"blank community name with a URL", func(s *Settings) { s.CommunityName = " " }, communityName},

		{"line break in community URL", func(s *Settings) { s.CommunityURL = "https://forum.example.com/\n" }, communityURL},
		{"javascript community URL", func(s *Settings) { s.CommunityURL = "javascript:alert(1)" }, communityURL},
		{"relative community URL", func(s *Settings) { s.CommunityURL = "/forum" }, communityURL},
		{"community URL without a scheme", func(s *Settings) { s.CommunityURL = "forum.example.com" }, communityURL},
		{"scheme-relative community URL", func(s *Settings) { s.CommunityURL = "//forum.example.com" }, communityURL},
		{"community URL without a host", func(s *Settings) { s.CommunityURL = "https:///forum" }, communityURL},
		{"community URL with only a port", func(s *Settings) { s.CommunityURL = "https://:443/" }, communityURL},
		{"community URL with a user name", func(s *Settings) { s.CommunityURL = "https://example.com@forum.example.org/" }, communityURL},
		{"text after the community URL", func(s *Settings) { s.CommunityURL = "https://forum.example.com/ or https://example.org/" }, communityURL},
		{"space at the end of the community URL", func(s *Settings) { s.CommunityURL = "https://forum.example.com/ " }, communityURL},
		{"invisible character in community URL", func(s *Settings) { s.CommunityURL = "https://forum.example.com/\u200b" }, communityURL},
		{"text direction override in community URL", func(s *Settings) { s.CommunityURL = "https://forum\u202e.example.com/" }, communityURL},
		{"line separator in community URL", func(s *Settings) { s.CommunityURL = "https://forum.example.com/\u2028" }, communityURL},
		{"longest community URL", func(s *Settings) { s.CommunityURL = "https://a.example/" + strings.Repeat("a", 2030) }, ""},
		{"community URL that is too long", func(s *Settings) { s.CommunityURL = "https://a.example/" + strings.Repeat("a", 2031) }, communityURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := DefaultSettings()
			tt.edit(&s)
			r, err := NewRenderer(s)
			if tt.wantErr == "" {
				require.NoError(t, err)
				assert.NotNil(t, r)
				return
			}
			assert.ErrorContains(t, err, tt.wantErr)
			assert.Nil(t, r)
		})
	}
}
