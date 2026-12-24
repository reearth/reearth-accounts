package interfaces

import (
	"context"
	"io"

	"github.com/reearth/reearth-accounts/server/pkg/legal"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
)

// Clients branch on the first three messages.
var (
	ErrEmailMismatch      = rerror.NewE(i18n.T("email_mismatch"))
	ErrEmailNotVerified   = rerror.NewE(i18n.T("email_not_verified"))
	ErrSignInAgain        = rerror.NewE(i18n.T("sign_in_again"))
	ErrTooManyEmailChecks = rerror.NewE(i18n.T("too many email checks; retry later"))
)

// Login is the sign-in behind a request, as the user's token states it.
type Login struct {
	Email         string
	EmailVerified *bool
	Issuer        string
	Sub           string
	Token         string
}

type Policy interface {
	// Accept records nothing for a user whose email address is not verified,
	// and returns one of the errors above.
	Accept(ctx context.Context, refs []legal.RefInput, client legal.Client, login Login, op *workspace.Operator) (*user.User, error)
	Overview(ctx context.Context, op *workspace.Operator) (legal.Overview, error)
	// ReceiveWebhook returns legal.ErrNotConfigured, legal.ErrPayloadTooLarge,
	// legal.ErrBadSignature or a *legal.PayloadError when it saves nothing.
	ReceiveWebhook(ctx context.Context, body io.Reader, signature string) (legal.ApplyResult, error)
}
