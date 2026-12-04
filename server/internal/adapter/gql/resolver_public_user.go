package gql

import (
	"context"
	"fmt"

	"github.com/reearth/reearth-accounts/server/internal/adapter/gql/gqlmodel"
	"github.com/reearth/reearth-accounts/server/pkg/id"
)

// maxPublicUserIDs matches the cap on a workspace read by IDs.
const maxPublicUserIDs = 100

var errTooManyPublicUserIDs = fmt.Errorf("publicUsers takes at most %d ids", maxPublicUserIDs)

func (r *queryResolver) PublicUsers(ctx context.Context, ids []gqlmodel.ID) ([]*gqlmodel.PublicUser, error) {
	if len(ids) > maxPublicUserIDs {
		return nil, errTooManyPublicUserIDs
	}
	uids, err := gqlmodel.ToIDs[id.User](ids)
	if err != nil {
		return nil, err
	}
	users, err := usecases(ctx).User.FetchByID(ctx, uids)
	if err != nil {
		return nil, err
	}
	res := make([]*gqlmodel.PublicUser, 0, len(users))
	for _, u := range users {
		if u == nil {
			continue
		}
		res = append(res, &gqlmodel.PublicUser{
			ID:       gqlmodel.IDFrom(u.ID()),
			Name:     u.Name(),
			Alias:    u.Alias(),
			PhotoURL: photoURL(u),
		})
	}
	return res, nil
}
