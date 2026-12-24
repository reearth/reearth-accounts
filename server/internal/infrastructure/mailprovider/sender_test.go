package mailprovider

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	netmail "net/mail"
	"os"
	"strings"
	"testing"

	"github.com/jarcoal/httpmock"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/reearth/reearthx/log"
	"github.com/reearth/reearthx/mailer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/language"
)

const (
	address = "someone@example.com"
	link    = "https://accounts.example/?user-verification-token=SECRET"
)

func message(t *testing.T) mail.Message {
	t.Helper()
	m, err := mail.MustNewRenderer(mail.DefaultSettings()).Render(language.English, mail.VerificationData{UserName: "Someone", ActionURL: link})
	require.NoError(t, err)
	return m
}

func envelope(t *testing.T, uid id.UserID) mail.Envelope {
	return mail.Envelope{Message: message(t), To: mail.ToUser(uid, address, "Someone")}
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stdout) })
	return &buf
}

func TestSender_Provider_OneContactPerSend(t *testing.T) {
	m := mailer.NewMock()
	s := &sender{m: m, mode: ModeProvider}
	uid := id.NewUserID()

	require.NoError(t, s.Send(context.Background(), envelope(t, uid)))
	require.NoError(t, s.Send(context.Background(), envelope(t, uid)))

	mails := m.Mails()
	require.Len(t, mails, 2)
	for _, got := range mails {
		assert.Equal(t, []mailer.Contact{{Email: address, Name: "Someone"}}, got.To)
		assert.Equal(t, message(t).Subject(), got.Subject)
		assert.Equal(t, message(t).Text(), got.PlainContent)
		assert.Equal(t, message(t).HTML(), got.HTMLContent)
	}
}

type failingMailer struct{ err error }

func (f failingMailer) SendMail(context.Context, []mailer.Contact, string, string, string) error {
	return f.err
}

func TestSender_Provider_ErrorIsSendErrorWithoutAddress(t *testing.T) {
	buf := captureLog(t)
	cause := errors.New("provider rejected: invalid email " + address)
	s := &sender{m: failingMailer{err: cause}, mode: ModeProvider}
	uid := id.NewUserID()

	err := s.Send(context.Background(), envelope(t, uid))

	var se *mail.SendError
	require.ErrorAs(t, err, &se)
	assert.False(t, se.Permanent, "reearthx errors are untyped, so every error is retried")
	assert.ErrorIs(t, err, cause)
	assert.NotContains(t, err.Error(), address)

	logged := buf.String()
	assert.Equal(t, 1, strings.Count(logged, "mail send failed"))
	assert.Contains(t, logged, `"mail_kind": "verification"`)
	assert.Contains(t, logged, `"user_id": "`+uid.String()+`"`)
	for _, secret := range []string{address, "Someone", link, message(t).Subject(), "provider rejected"} {
		assert.NotContains(t, logged, secret)
	}
}

func TestSender_Provider_SentMailLogsNoRecipient(t *testing.T) {
	tests := []struct {
		env    Env
		url    string
		status int
		body   string
	}{
		{
			env:    Env{Provider: "sendgrid", FromEmail: "noreply@example.com", SendGridAPIKey: "sg-key"},
			url:    "https://api.sendgrid.com/v3/mail/send",
			status: http.StatusAccepted,
		},
		{
			env:    Env{Provider: "cloudflare", FromEmail: "noreply@example.com", CloudflareAccountID: "acc-id", CloudflareAPIToken: "cf-token"},
			url:    "https://api.cloudflare.com/client/v4/accounts/acc-id/email/sending/send",
			status: http.StatusOK,
			body:   `{"success": true, "errors": [], "messages": [], "result": {}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.env.Provider, func(t *testing.T) {
			httpmock.Activate(t)
			httpmock.RegisterResponder(http.MethodPost, tt.url,
				httpmock.NewStringResponder(tt.status, tt.body).HeaderSet(http.Header{"Content-Type": {"application/json"}}))
			buf := captureLog(t)
			settings, err := Parse(tt.env, false)
			require.NoError(t, err)
			s, err := New(context.Background(), settings)
			require.NoError(t, err)

			require.NoError(t, s.Send(context.Background(), envelope(t, id.NewUserID())))

			assert.Equal(t, 1, httpmock.GetTotalCallCount())
			logged := buf.String()
			assert.Contains(t, logged, "mail sent")
			for _, private := range []string{address, "Someone", link, message(t).Subject()} {
				assert.NotContains(t, logged, private)
			}
		})
	}
}

func TestSender_Drop_LogsKindAndUserOnly(t *testing.T) {
	buf := captureLog(t)
	var out bytes.Buffer
	s := &sender{mode: ModeDrop, out: &out}
	uid := id.NewUserID()

	require.NoError(t, s.Send(context.Background(), envelope(t, uid)))

	logged := buf.String()
	assert.Contains(t, logged, "mail dropped: no provider configured")
	assert.Contains(t, logged, `"mail_kind": "verification"`)
	assert.Contains(t, logged, `"user_id": "`+uid.String()+`"`)
	for _, secret := range []string{address, "Someone", link, message(t).Subject()} {
		assert.NotContains(t, logged, secret)
	}
	assert.Empty(t, out.String())
}

func TestSender_DevPrint_PrintsTextBody(t *testing.T) {
	buf := captureLog(t)
	var out bytes.Buffer
	s := &sender{mode: ModeDevPrint, out: &out}

	require.NoError(t, s.Send(context.Background(), envelope(t, id.NewUserID())))

	assert.Equal(t, message(t).Text()+"\n", out.String())
	assert.Contains(t, buf.String(), "mail dropped: no provider configured")
	assert.NotContains(t, buf.String(), link)
}

func TestNew(t *testing.T) {
	ctx := context.Background()
	buf := captureLog(t)

	_, err := New(ctx, Settings{})
	require.NoError(t, err)
	assert.NotContains(t, buf.String(), "mailer:", "no provider must not build a reearthx mailer")

	sg, err := Parse(Env{Provider: "sendgrid", FromEmail: "noreply@example.com", SendGridAPIKey: "sg-key"}, false)
	require.NoError(t, err)
	m, err := New(ctx, sg)
	require.NoError(t, err)
	assert.IsType(t, &sender{}, m)
	assert.Equal(t, ModeProvider, m.(*sender).mode)
}

func TestNew_CloudflareBuildsWithoutNetwork(t *testing.T) {
	cf, err := Parse(Env{Provider: "cloudflare", FromEmail: "noreply@example.com", CloudflareAccountID: "acc-id", CloudflareAPIToken: "cf-token"}, false)
	require.NoError(t, err)

	m, err := New(context.Background(), cf)

	require.NoError(t, err)
	require.IsType(t, &sender{}, m)
	assert.Equal(t, ModeProvider, m.(*sender).mode)
	assert.NotNil(t, m.(*sender).m)
}

func TestNew_NilMailerFailsStartup(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/missing")
	t.Setenv("AWS_PROFILE", "accounts-test-missing-profile")
	ses, err := Parse(Env{Provider: "ses", FromEmail: "noreply@example.com"}, false)
	require.NoError(t, err)

	m, err := New(context.Background(), ses)

	assert.Nil(t, m)
	assert.ErrorContains(t, err, "REEARTH_ACCOUNTS_MAILER: ses failed to initialize")
}

func TestSender_DeliverableOnlyWithAProvider(t *testing.T) {
	assert.True(t, (&sender{mode: ModeProvider}).Deliverable())
	assert.False(t, (&sender{mode: ModeDrop}).Deliverable())
	assert.False(t, (&sender{mode: ModeDevPrint}).Deliverable())
	assert.True(t, (&Mock{}).Deliverable())
	assert.False(t, (&Mock{NoProvider: true}).Deliverable())
}

func TestSender_Provider_NameCannotChangeRecipient(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain name kept", "Someone Else", "Someone Else"},
		{"address list in name", "x <attacker@example.test>, y", "x attackerexample.test y"},
		{"quotes and group syntax", `"a"; b: c\d`, "a b cd"},
		{"comments and literals", "a(b)[c]", "abc"},
		{"control characters", "a\r\nBcc: b\x00", "aBcc b"},
		{"non-ASCII kept", "山田 太郎", "山田 太郎"},
		{"only special characters", `<@>,;:"\()[]`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mailer.NewMock()
			s := &sender{m: m, mode: ModeProvider}
			e := mail.Envelope{
				Message: message(t),
				To:      mail.ToUser(id.NewUserID(), address, tt.in),
			}

			require.NoError(t, s.Send(context.Background(), e))

			mails := m.Mails()
			require.Len(t, mails, 1)
			assert.Equal(t, []mailer.Contact{{Email: address, Name: tt.want}}, mails[0].To)
			sesEntry, err := netmail.ParseAddressList(mails[0].To[0].Name + " <" + address + ">")
			require.NoError(t, err)
			require.Len(t, sesEntry, 1)
			assert.Equal(t, address, sesEntry[0].Address)
		})
	}
}
