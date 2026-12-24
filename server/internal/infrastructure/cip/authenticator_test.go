package cip

import (
	"context"
	"errors"
	"testing"

	fbauth "firebase.google.com/go/v4/auth"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/mail"
	"github.com/stretchr/testify/assert"
	"golang.org/x/text/language"
)

// fakeAuthClient implements firebaseAuthClient for tests (no SDK / network).
type fakeAuthClient struct {
	updateCalls     []updateCall
	getUser         func(ctx context.Context, uid string) (*fbauth.UserRecord, error)
	verifyLinkEmail string
	verifyLinkErr   error
}

type updateCall struct {
	uid  string
	user *fbauth.UserToUpdate
}

func (f *fakeAuthClient) UpdateUser(ctx context.Context, uid string, u *fbauth.UserToUpdate) (*fbauth.UserRecord, error) {
	f.updateCalls = append(f.updateCalls, updateCall{uid: uid, user: u})
	if f.getUser != nil {
		return f.getUser(ctx, uid)
	}
	return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid}}, nil
}

func (f *fakeAuthClient) GetUser(ctx context.Context, uid string) (*fbauth.UserRecord, error) {
	if f.getUser != nil {
		return f.getUser(ctx, uid)
	}
	return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid}}, nil
}

func (f *fakeAuthClient) EmailVerificationLink(ctx context.Context, email string) (string, error) {
	f.verifyLinkEmail = email
	if f.verifyLinkErr != nil {
		return "", f.verifyLinkErr
	}
	return "https://verify.example/" + email, nil
}

func newTestAuthenticator(c firebaseAuthClient) *Authenticator {
	return &Authenticator{client: c, mail: &mailprovider.Mock{}}
}

func strptr(s string) *string { return &s }

func TestCIP_New_RequiresProjectID(t *testing.T) {
	_, err := New(context.Background(), Params{}, &mailprovider.Mock{})
	assert.Error(t, err)
}

func TestCIP_UpdateUser(t *testing.T) {
	fake := &fakeAuthClient{
		getUser: func(_ context.Context, uid string) (*fbauth.UserRecord, error) {
			return &fbauth.UserRecord{
				UserInfo:      &fbauth.UserInfo{UID: uid, DisplayName: "New Name", Email: "new@example.com"},
				EmailVerified: true,
			}, nil
		},
	}
	a := newTestAuthenticator(fake)

	got, err := a.UpdateUser(context.Background(), gateway.AuthenticatorUpdateUserParam{
		ID:       "uid-1",
		Name:     strptr("New Name"),
		Email:    strptr("new@example.com"),
		Password: strptr("s3cret!!"),
	})
	assert.NoError(t, err)
	assert.Equal(t, gateway.AuthenticatorUser{
		ID:            "uid-1",
		Name:          "New Name",
		Email:         "new@example.com",
		EmailVerified: true,
	}, got)
	assert.Len(t, fake.updateCalls, 1)
	assert.Equal(t, "uid-1", fake.updateCalls[0].uid)
}

func TestCIP_UpdateUser_NothingToUpdate(t *testing.T) {
	a := newTestAuthenticator(&fakeAuthClient{})
	_, err := a.UpdateUser(context.Background(), gateway.AuthenticatorUpdateUserParam{ID: "uid-1"})
	assert.Error(t, err)
}

func TestCIP_UpdateUser_SDKError(t *testing.T) {
	fake := &fakeAuthClient{
		getUser: func(_ context.Context, _ string) (*fbauth.UserRecord, error) {
			return nil, errors.New("boom")
		},
	}
	a := newTestAuthenticator(fake)
	_, err := a.UpdateUser(context.Background(), gateway.AuthenticatorUpdateUserParam{
		ID:    "uid-1",
		Email: strptr("x@example.com"),
	})
	assert.Error(t, err)
}

func TestCIP_ResendVerificationEmail(t *testing.T) {
	fake := &fakeAuthClient{
		getUser: func(_ context.Context, uid string) (*fbauth.UserRecord, error) {
			return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid, Email: "u@example.com"}}, nil
		},
	}
	fm := &mailprovider.Mock{}
	a := &Authenticator{client: fake, mail: fm}
	uid := id.NewUserID()

	err := a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Sub: "uid-1", UserID: uid})
	assert.NoError(t, err)
	assert.Equal(t, "u@example.com", fake.verifyLinkEmail)
	// The generated link must actually be emailed (Admin SDK only generates it).
	sent := fm.Envelopes()
	assert.Len(t, sent, 1)
	assert.Equal(t, "u@example.com", sent[0].To.Address())
	assert.Equal(t, &uid, sent[0].To.UserID())
	assert.Equal(t, mail.KindVerificationResend, sent[0].Message.Kind())
	assert.Contains(t, sent[0].Message.Text(), "https://verify.example/u@example.com")
	// The HTML body must embed the link in the href attribute.
	assert.Contains(t, sent[0].Message.HTML(), `href="https://verify.example/u@example.com"`)
}

func TestCIP_ResendVerificationEmail_FailsWithoutAMailProvider(t *testing.T) {
	fake := &fakeAuthClient{
		getUser: func(_ context.Context, uid string) (*fbauth.UserRecord, error) {
			return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid, Email: "u@example.com"}}, nil
		},
	}
	a := &Authenticator{client: fake, mail: &mailprovider.Mock{NoProvider: true}}

	assert.Error(t, a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Sub: "uid-1", UserID: id.NewUserID()}))
}

func TestCIP_ResendVerificationEmail_HTMLEscapesLink(t *testing.T) {
	// Treat the verification URL as untrusted: any quote/angle bracket must be
	// escaped before being embedded into the href attribute of the HTML body.
	fake := &fakeAuthClient{
		getUser: func(_ context.Context, uid string) (*fbauth.UserRecord, error) {
			return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid, Email: "u@example.com"}}, nil
		},
	}
	// Override EmailVerificationLink behavior via a wrapper so we can return a
	// link containing characters that must be escaped.
	wrapped := &linkOverrideClient{fakeAuthClient: fake, link: `https://verify.example/?token=a"b&c<d`}
	fm := &mailprovider.Mock{}
	a := &Authenticator{client: wrapped, mail: fm}

	err := a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Sub: "uid-1", UserID: id.NewUserID()})
	assert.NoError(t, err)
	sent := fm.Envelopes()
	assert.Len(t, sent, 1)
	// Plain-text body keeps the raw link.
	assert.Contains(t, sent[0].Message.Text(), `https://verify.example/?token=a"b&c<d`)
	assert.Contains(t, sent[0].Message.HTML(), `href="https://verify.example/?token=a%22b&amp;c%3cd"`)
	assert.NotContains(t, sent[0].Message.HTML(), `a"b&c<d`)
}

// linkOverrideClient is a tiny wrapper around fakeAuthClient that returns a
// caller-supplied verification link, used to exercise HTML escaping.
type linkOverrideClient struct {
	*fakeAuthClient
	link string
}

func (l *linkOverrideClient) EmailVerificationLink(_ context.Context, email string) (string, error) {
	l.verifyLinkEmail = email
	return l.link, nil
}

func TestCIP_ResendVerificationEmail_UserLanguage(t *testing.T) {
	tests := []struct {
		name        string
		lang        language.Tag
		wantSubject string
		wantText    string
	}{
		{"ja", language.Japanese, "【Re:Earth】メールアドレスの確認", "次のリンクを開いて、メールアドレスを確認してください。"},
		{"ja-JP", language.MustParse("ja-JP"), "【Re:Earth】メールアドレスの確認", "次のリンクを開いて、メールアドレスを確認してください。"},
		{"en", language.English, "email verification", "Please verify your email address by opening the following link:"},
		{"und", language.Und, "email verification", "Please verify your email address by opening the following link:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeAuthClient{
				getUser: func(_ context.Context, uid string) (*fbauth.UserRecord, error) {
					return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid, Email: "u@example.com"}}, nil
				},
			}
			fm := &mailprovider.Mock{}
			a := &Authenticator{client: fake, mail: fm}

			err := a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Lang: tt.lang, Sub: "uid-1", UserID: id.NewUserID()})
			assert.NoError(t, err)
			sent := fm.Envelopes()
			if assert.Len(t, sent, 1) {
				assert.Equal(t, tt.wantSubject, sent[0].Message.Subject())
				assert.Contains(t, sent[0].Message.Text(), tt.wantText)
				assert.Contains(t, sent[0].Message.Text(), "https://verify.example/u@example.com")
			}
		})
	}
}

func TestCIP_ResendVerificationEmail_NoEmail(t *testing.T) {
	fake := &fakeAuthClient{
		getUser: func(_ context.Context, uid string) (*fbauth.UserRecord, error) {
			return &fbauth.UserRecord{UserInfo: &fbauth.UserInfo{UID: uid}}, nil
		},
	}
	a := newTestAuthenticator(fake)
	err := a.ResendVerificationEmail(context.Background(), gateway.VerificationTarget{Sub: "uid-1", UserID: id.NewUserID()})
	assert.Error(t, err)
}
