package gql

import (
	"context"
	"errors"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/errcode"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/gql/gqlmodel"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearthx/rerror"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

func (r *mutationResolver) AcceptPolicies(ctx context.Context, input []*gqlmodel.PolicyAcceptanceInput) (*gqlmodel.AcceptPoliciesPayload, error) {
	if err := denyClient(ctx); err != nil {
		return nil, err
	}
	u, err := usecases(ctx).Policy.Accept(ctx, gqlmodel.ToPolicyRefInputs(input), adapter.Client(ctx), adapter.Login(ctx), getOperator(ctx))
	if err != nil {
		return nil, withAcceptCode(ctx, err)
	}
	return &gqlmodel.AcceptPoliciesPayload{Me: gqlmodel.ToMe(u)}, nil
}

// withAcceptCode adds the code that clients branch on. The message and the path
// stay as gqlgen would send them.
func withAcceptCode(ctx context.Context, err error) error {
	var code string
	switch {
	case errors.Is(err, interfaces.ErrEmailNotVerified):
		code = "EMAIL_NOT_VERIFIED"
	case errors.Is(err, interfaces.ErrEmailMismatch):
		code = "EMAIL_MISMATCH"
	case errors.Is(err, interfaces.ErrSignInAgain):
		code = "SIGN_IN_AGAIN"
	case errors.Is(err, interfaces.ErrTooManyEmailChecks):
		code = "RATE_LIMITED"
	case rerror.IsInternal(err):
		code = "INTERNAL"
	default:
		return err
	}
	res := gqlerror.WrapPath(graphql.GetPath(ctx), err)
	errcode.Set(res, code)
	return res
}
