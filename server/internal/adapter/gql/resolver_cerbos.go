package gql

import (
	"context"

	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/gql/gqlmodel"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/samber/lo"
)

func (r *queryResolver) CheckPermission(ctx context.Context, input gqlmodel.CheckPermissionInput) (*gqlmodel.CheckPermissionPayload, error) {
	u := getUser(ctx)
	if u == nil || !adapter.ClientAdmitted(ctx, adapter.UserClients) {
		return nil, interfaces.ErrInvalidOperator
	}

	res, err := usecases(ctx).Cerbos.CheckPermission(ctx, u.ID(), interfaces.CheckPermissionParam{
		Service:        input.Service,
		Resource:       input.Resource,
		Action:         input.Action,
		WorkspaceAlias: lo.FromPtr(input.WorkspaceAlias),
	})
	if err != nil {
		return nil, err
	}
	// A nil result means no Cerbos gateway is wired, so there is no decision to report.
	if res == nil {
		return nil, interfaces.ErrOperationDenied
	}

	return &gqlmodel.CheckPermissionPayload{
		Allowed: res.Allowed,
	}, nil
}
