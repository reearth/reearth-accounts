package app

import (
	"context"
	"net/http"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/errcode"
	"github.com/reearth/reearth-accounts/server/internal/adapter/ratelimit"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

const errTooManyMailRequests = "TOO_MANY_MAIL_REQUESTS"

// anonMailFields are the root fields that wait for AnonMailResponseFloor.
var anonMailFields = map[string]struct{}{
	"createVerification": {},
	"startPasswordReset": {},
}

// anonMailLimit refuses an operation with more than one anonMailFields field:
// root mutation fields run in sequence and each waits the floor, so aliases
// would hold one request slot for their count times the floor. A single field
// costs the client IP one request.
type anonMailLimit struct{ limiter *ratelimit.Limiter }

var _ interface {
	graphql.HandlerExtension
	graphql.OperationContextMutator
} = anonMailLimit{}

func (anonMailLimit) ExtensionName() string { return "AnonMailLimit" }

func (anonMailLimit) Validate(graphql.ExecutableSchema) error { return nil }

func (a anonMailLimit) MutateOperationContext(ctx context.Context, oc *graphql.OperationContext) *gqlerror.Error {
	n := countRootFields(oc.Operation.SelectionSet, anonMailFields)
	if n == 0 {
		return nil
	}
	if n > 1 {
		setResponseStatus(ctx, http.StatusBadRequest)
		err := gqlerror.Errorf("an operation can ask for only one of createVerification and startPasswordReset")
		errcode.Set(err, errTooManyMailRequests)
		return err
	}
	requester, ok := ctx.Value(mailRequesterKey{}).(string)
	if !ok || a.limiter.Allow(ctx, requester, "graphql", 1) {
		return nil
	}
	setResponseStatus(ctx, http.StatusTooManyRequests)
	err := gqlerror.Errorf("too many verification or password-reset requests; retry later")
	errcode.Set(err, errRateLimited)
	return err
}

type mailRequesterKey struct{}

func withMailRequester(ctx context.Context, requester string) context.Context {
	return context.WithValue(ctx, mailRequesterKey{}, requester)
}
