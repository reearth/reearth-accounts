package mongo

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo/mongodoc"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

type Workspace struct {
	client *mongox.Collection
	f      workspace.WorkspaceFilter
}

func NewWorkspace(client *mongox.Client) workspace.Repo {
	return &Workspace{client: client.WithCollection("workspace")}
}

func NewWorkspaceCompat(client *mongox.Client) workspace.Repo {
	return &Workspace{client: client.WithCollection("team")}
}

func (r *Workspace) Filtered(f workspace.WorkspaceFilter) workspace.Repo {
	return &Workspace{
		client: r.client,
		f:      r.f.Merge(f),
	}
}

func (r *Workspace) FindAll(ctx context.Context, keyword *string, personal *bool, status workspace.StatusFilter, pagination *usecasex.Pagination, excludePersonal bool) (workspace.List, *usecasex.PageInfo, error) {
	if pagination != nil && pagination.Cursor != nil {
		return nil, nil, workspace.ErrCursorPaginationUnsupported
	}

	var conds []bson.M
	if excludePersonal {
		conds = append(conds, bson.M{"personal": bson.M{"$ne": true}})
	}
	if keyword != nil && strings.TrimSpace(*keyword) != "" {
		re := primitive.Regex{Pattern: regexp.QuoteMeta(strings.TrimSpace(*keyword)), Options: "i"}
		conds = append(conds, bson.M{"$or": []bson.M{
			{"name": bson.M{"$regex": re}},
			{"alias": bson.M{"$regex": re}},
		}})
	}
	switch status {
	case workspace.StatusActive:
		conds = append(conds, bson.M{"deletedat": bson.M{"$exists": false}})
	case workspace.StatusDeleted:
		conds = append(conds, bson.M{"deletedat": bson.M{"$exists": true}})
	}

	filter := bson.M{}
	switch len(conds) {
	case 1:
		filter = conds[0]
	default:
		if len(conds) > 1 {
			filter = bson.M{"$and": conds}
		}
	}
	// filter by workspace type when requested (nil = both types). The personal
	// flag is stored on the workspace doc as the boolean `personal` field.
	if personal != nil {
		filter["personal"] = *personal
	}

	// Respect the readable-workspace filter: for the admin base repo it is unset
	// (returns everything), but a Filtered(...) repo restricts to its readable set.
	c := mongodoc.NewWorkspaceConsumer()
	pageInfo, err := r.client.Paginate(ctx, r.f.Filter(filter), nil, pagination, c)
	if err != nil {
		return nil, nil, rerror.ErrInternalBy(err)
	}
	return c.Result, pageInfo, nil
}

func (r *Workspace) FindByUser(ctx context.Context, id user.ID) (workspace.List, error) {
	uid := strings.ReplaceAll(id.String(), ".", "")
	return r.find(ctx, bson.M{
		"members." + uid:               bson.M{"$exists": true},
		"members." + uid + ".disabled": bson.M{"$ne": true},
	})
}

func (r *Workspace) FindByUserWithPagination(ctx context.Context, id user.ID, pagination *usecasex.Pagination) (workspace.List, *usecasex.PageInfo, error) {
	uid := strings.ReplaceAll(id.String(), ".", "")
	filter := bson.M{
		"members." + uid:               bson.M{"$exists": true},
		"members." + uid + ".disabled": bson.M{"$ne": true},
	}
	return r.paginate(ctx, filter, pagination)
}

func (r *Workspace) FindByIntegration(ctx context.Context, id workspace.IntegrationID) (workspace.List, error) {
	return r.find(ctx, bson.M{
		"integrations." + strings.ReplaceAll(id.String(), ".", ""): bson.M{
			"$exists": true,
		},
	})
}

// FindByIntegrations finds workspace list based on integrations IDs
func (r *Workspace) FindByIntegrations(ctx context.Context, integrationIDs workspace.IntegrationIDList) (workspace.List, error) {
	if len(integrationIDs) == 0 {
		return nil, nil
	}

	orConditions := make([]bson.M, 0)
	for _, id := range integrationIDs {
		orConditions = append(orConditions, bson.M{
			"integrations." + strings.ReplaceAll(id.String(), ".", ""): bson.M{
				"$exists": true,
			},
		})
	}

	return r.find(ctx, bson.M{
		"$or": orConditions,
	})
}

func (r *Workspace) FindByIDs(ctx context.Context, ids id.WorkspaceIDList) (workspace.List, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	for _, id := range ids {
		if !r.f.CanRead(id) {
			return nil, rerror.ErrNotFound
		}
	}

	res, err := r.find(ctx, bson.M{
		"id": bson.M{"$in": ids.Strings()},
	})
	if err != nil {
		return nil, err
	}
	return filterWorkspaces(ids, res), nil
}

func (r *Workspace) FindByID(ctx context.Context, id id.WorkspaceID) (*workspace.Workspace, error) {
	return r.findOne(ctx, bson.M{"id": id.String()})
}

func (r *Workspace) FindByIDForUpdate(ctx context.Context, id id.WorkspaceID) (*workspace.Workspace, error) {
	return r.FindByID(ctx, id)
}

func (r *Workspace) FindByName(ctx context.Context, name string) (*workspace.Workspace, error) {
	if name == "" {
		return nil, rerror.ErrNotFound
	}

	w, err := r.findOne(ctx, bson.M{"name": name})
	if err != nil {
		return nil, err
	}

	if !r.f.CanRead(w.ID()) {
		return nil, rerror.ErrNotFound
	}

	return w, nil
}

func (r *Workspace) FindByAlias(ctx context.Context, alias string) (*workspace.Workspace, error) {
	if alias == "" {
		return nil, rerror.ErrNotFound
	}

	w, err := r.findOne(ctx, bson.M{"alias": alias})
	if err != nil {
		return nil, err
	}
	return w, nil
}

func (r *Workspace) FindIDByAlias(ctx context.Context, alias string) (workspace.ID, error) {
	w, err := r.FindByAlias(ctx, alias)
	if err != nil {
		return workspace.ID{}, err
	}
	return w.ID(), nil
}

func (r *Workspace) FindByAliases(ctx context.Context, aliases []string) (workspace.List, error) {
	if len(aliases) == 0 {
		return nil, nil
	}

	res, err := r.find(ctx, bson.M{
		"alias": bson.M{"$in": aliases},
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (r *Workspace) Create(ctx context.Context, ws *workspace.Workspace) error {
	doc, id := mongodoc.NewWorkspace(ws)
	err := r.client.CreateOne(ctx, id, doc)
	if mongo.IsDuplicateKeyError(err) {
		return workspace.ErrDuplicateWorkspaceAlias
	}
	return err
}

func (r *Workspace) Save(ctx context.Context, ws *workspace.Workspace) error {
	if !r.f.CanWrite(ws.ID()) {
		applog.Info(ctx, "workspace filter denied write", applog.WorkspaceID(ws.ID()))
		return applog.ErrorWithCallerLogging(ctx, "failed to save workspace", repo.ErrOperationDenied)
	}

	doc, id := mongodoc.NewWorkspace(ws)
	err := r.client.SaveOne(ctx, id, doc)
	if mongo.IsDuplicateKeyError(err) {
		return applog.ErrorWithCallerLogging(ctx, "failed to save workspace", workspace.ErrDuplicateWorkspaceAlias)
	}
	return err
}

// AddMemberByInvitation writes only the member key, members_hash and the
// consumed list, never the whole document, so it does not undo a concurrent
// edit of other members. Adding a member is conditional on the members_hash
// it read, because the new hash is computed from every member and would be
// wrong if another edit changed them in between.
func (r *Workspace) AddMemberByInvitation(ctx context.Context, wid workspace.ID, u workspace.UserID, m workspace.Member, inv workspace.InvitationID) (bool, error) {
	if inv.IsNil() {
		return false, workspace.ErrInvalidID
	}
	if !r.f.CanWrite(wid) {
		return false, repo.ErrOperationDenied
	}
	coll := r.client.Client()
	memberKey := "members." + u.String()
	for range casAttempts {
		var d mongodoc.WorkspaceDocument
		err := coll.FindOne(ctx, bson.M{"id": wid.String()}).Decode(&d)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return false, rerror.ErrNotFound
		}
		if err != nil {
			return false, rerror.ErrInternalByWithContext(ctx, err)
		}
		if d.Personal {
			return false, workspace.ErrCannotModifyPersonalWorkspace
		}
		if slices.Contains(d.ConsumedInvitations, inv.String()) {
			return false, nil
		}

		filter := bson.M{"id": wid.String(), "consumedinvitations": bson.M{"$ne": inv.String()}}
		set := bson.M{"updatedat": time.Now()}
		if _, member := d.Members[u.String()]; member {
			filter[memberKey] = bson.M{"$exists": true}
		} else {
			if d.MembersHash == "" {
				filter["members_hash"] = bson.M{"$in": bson.A{nil, ""}}
			} else {
				filter["members_hash"] = d.MembersHash
			}
			m.InvitationID = inv
			doc := mongodoc.NewWorkspaceMember(m)
			members := maps.Clone(d.Members)
			if members == nil {
				members = map[string]mongodoc.WorkspaceMemberDocument{}
			}
			members[u.String()] = doc
			hash, err := mongodoc.ComputeWorkspaceMembersHash(members, d.Integrations)
			if err != nil {
				return false, rerror.ErrInternalByWithContext(ctx, err)
			}
			set[memberKey] = doc
			set["members_hash"] = hash
		}

		res, err := coll.UpdateOne(ctx, filter, bson.M{"$set": set, "$push": bson.M{"consumedinvitations": inv.String()}})
		if mongo.IsDuplicateKeyError(err) {
			return false, applog.ErrorWithCallerLogging(ctx, "failed to add workspace member", workspace.ErrDuplicateWorkspaceAlias)
		}
		if err != nil {
			return false, rerror.ErrInternalByWithContext(ctx, err)
		}
		if res.MatchedCount == 1 {
			return true, nil
		}
	}
	return false, rerror.ErrInternalByWithContext(ctx, errContended)
}

func (r *Workspace) SaveAll(ctx context.Context, workspaces workspace.List) error {
	if len(workspaces) == 0 {
		return nil
	}

	for _, w := range workspaces {
		if !r.f.CanWrite(w.ID()) {
			return repo.ErrOperationDenied
		}
	}

	docs, ids := mongodoc.NewWorkspaces(workspaces)
	docs2 := make([]any, 0, len(workspaces))
	for _, d := range docs {
		docs2 = append(docs2, d)
	}
	return r.client.SaveAll(ctx, ids, docs2)
}

func (r *Workspace) Remove(ctx context.Context, id id.WorkspaceID) error {
	if !r.f.CanWrite(id) {
		return repo.ErrOperationDenied
	}
	return r.client.RemoveOne(ctx, bson.M{"id": id.String()})
}

func (r *Workspace) RemoveAll(ctx context.Context, ids id.WorkspaceIDList) error {
	if len(ids) == 0 {
		return nil
	}

	for _, id := range ids {
		if !r.f.CanWrite(id) {
			return repo.ErrOperationDenied
		}
	}

	return r.client.RemoveAll(ctx, bson.M{
		"id": bson.M{"$in": ids.Strings()},
	})
}

func (r *Workspace) find(ctx context.Context, filter any) (workspace.List, error) {
	c := mongodoc.NewWorkspaceConsumer()
	if err := r.client.Find(ctx, filter, c); err != nil {
		return nil, err
	}
	return c.Result, nil
}

func (r *Workspace) findOne(ctx context.Context, filter any) (*workspace.Workspace, error) {
	c := mongodoc.NewWorkspaceConsumer()
	if err := r.client.FindOne(ctx, filter, c); err != nil {
		return nil, err
	}
	return c.Result[0], nil
}

func filterWorkspaces(ids []id.WorkspaceID, rows workspace.List) workspace.List {
	return rows.FilterByID(ids...)
}

func (r *Workspace) paginate(ctx context.Context, filter bson.M, pagination *usecasex.Pagination) (workspace.List, *usecasex.PageInfo, error) {
	c := mongodoc.NewWorkspaceConsumer()
	pageInfo, err := r.client.Paginate(ctx, filter, nil, pagination, c)
	if err != nil {
		return nil, nil, rerror.ErrInternalBy(err)
	}
	return c.Result, pageInfo, nil
}
