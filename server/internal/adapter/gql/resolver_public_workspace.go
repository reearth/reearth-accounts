package gql

import (
	"context"
	"errors"
	"sort"

	"github.com/reearth/reearth-accounts/server/internal/adapter/gql/gqlmodel"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
)

var errPublicWorkspaceKey = errors.New("publicWorkspace needs exactly one of id or alias")

// PublicWorkspace serves anonymous callers (ADR-0003 decision 2). It returns
// members' public profile only, and skips integrations and deleted users.
func (r *queryResolver) PublicWorkspace(ctx context.Context, wid *gqlmodel.ID, alias *string) (*gqlmodel.PublicWorkspace, error) {
	if (wid == nil) == (alias == nil) {
		return nil, errPublicWorkspaceKey
	}

	w, err := fetchPublicWorkspace(ctx, wid, alias)
	if errors.Is(err, rerror.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	roles := w.Members().Users()
	users, err := usecases(ctx).User.FetchByID(ctx, w.Members().UserIDs())
	if err != nil {
		return nil, err
	}

	members := make([]*gqlmodel.PublicWorkspaceMember, 0, len(users))
	photos := make([]*string, 0, len(users))
	nonReaders := 0
	for _, u := range users {
		if u == nil {
			continue
		}
		if roles[u.ID()].Role != role.RoleReader {
			nonReaders++
		}
		m := &gqlmodel.PublicWorkspaceMember{
			ID:       gqlmodel.IDFrom(u.ID()),
			Name:     u.Name(),
			Alias:    u.Alias(),
			PhotoURL: photoURL(u),
		}
		members = append(members, m)
		photos = append(photos, &m.PhotoURL)
	}
	r.Photos.SignAll(ctx, photos)
	sort.Slice(members, func(i, j int) bool { return members[i].Alias < members[j].Alias })

	res := &gqlmodel.PublicWorkspace{
		ID:                   gqlmodel.IDFrom(w.ID()),
		Name:                 w.Name(),
		Alias:                w.Alias(),
		Personal:             w.IsPersonal(),
		MemberCount:          len(members),
		NonReaderMemberCount: nonReaders,
		Members:              members,
	}
	if md := w.Metadata(); md != nil {
		res.Description = md.Description()
		res.Website = md.Website()
		signed, err := r.Photos.Sign(ctx, md.PhotoURL())
		if err != nil {
			applog.Error(ctx, "gql: failed to sign photo url for workspace", applog.WorkspaceID(w.ID()), applog.Err(err))
		}
		res.PhotoURL = signed
	}
	return res, nil
}

func fetchPublicWorkspace(ctx context.Context, wid *gqlmodel.ID, alias *string) (*workspace.Workspace, error) {
	if alias != nil {
		return usecases(ctx).Workspace.FetchByAlias(ctx, *alias, getOperator(ctx))
	}
	i, err := gqlmodel.ToID[id.Workspace](*wid)
	if err != nil {
		return nil, rerror.ErrNotFound
	}
	return usecases(ctx).Workspace.FetchByID(ctx, i, getOperator(ctx))
}

func photoURL(u *user.User) string {
	if u.Metadata() == nil {
		return ""
	}
	return u.Metadata().PhotoURL()
}
