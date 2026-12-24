package mongo

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo/mongodoc"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
	"github.com/samber/lo"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

type User struct {
	client *mongox.Collection
	host   string
}

func NewUser(client *mongox.Client) user.Repo {
	return &User{client: client.WithCollection("user")}
}

func NewUserWithHost(client *mongox.Client, host string) user.Repo {
	return &User{client: client.WithCollection("user"), host: host}
}

func (r *User) FindAll(ctx context.Context) (user.List, error) {
	res, err := r.find(ctx, bson.M{})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (r *User) FindByID(ctx context.Context, id2 user.ID) (*user.User, error) {
	return r.findOne(ctx, bson.M{"id": id2.String()})
}

func (r *User) FindByIDs(ctx context.Context, ids user.IDList) (user.List, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	res, err := r.find(ctx, bson.M{
		"id": bson.M{"$in": ids.Strings()},
	})
	if err != nil {
		return nil, err
	}
	return filterUsers(ids, res), nil
}

func (r *User) FindByIDsWithPagination(ctx context.Context, ids user.IDList, alias *string, pagination *usecasex.Pagination) (user.List, *usecasex.PageInfo, error) {
	filter := bson.M{
		"id": bson.M{"$in": ids.Strings()},
	}

	if alias != nil {
		// this is a search for name or alias
		regex := bson.M{"$regex": primitive.Regex{Pattern: regexp.QuoteMeta(lo.FromPtr(alias)), Options: "i"}}
		filter["$and"] = []bson.M{
			{"id": bson.M{"$in": ids.Strings()}},
			{
				"$or": []bson.M{
					{"name": regex},
					{"alias": regex},
				},
			},
		}
		delete(filter, "id")
	}

	return r.paginate(ctx, filter, pagination)
}

func (r *User) FindBySub(ctx context.Context, auth0sub string) (*user.User, error) {
	return r.findOne(ctx, bson.M{
		"subs": bson.M{
			"$elemMatch": bson.M{
				"$eq": auth0sub,
			},
		},
	})
}

func (r *User) FindByEmail(ctx context.Context, email string) (*user.User, error) {
	return r.findOne(ctx, bson.M{"email": email})
}

func (r *User) FindByName(ctx context.Context, name string) (*user.User, error) {
	return r.findOne(ctx, bson.M{"name": name})
}

func (r *User) FindByNameOrAlias(ctx context.Context, nameOrAlias string) (user.List, error) {
	regex := bson.M{"$regex": primitive.Regex{Pattern: regexp.QuoteMeta(nameOrAlias), Options: "i"}}
	return r.find(ctx, bson.M{
		"$or": []bson.M{
			{"name": regex},
			{"alias": regex},
		},
	}, options.Find().SetLimit(50).SetSort(bson.M{"name": 1}))
}

func (r *User) FindByNameOrEmail(ctx context.Context, nameOrEmail string) (*user.User, error) {
	return r.findOne(ctx, bson.M{
		"$or": []bson.M{
			{"email": nameOrEmail},
			{"name": nameOrEmail},
		},
	})
}

func (r *User) FindByAlias(ctx context.Context, alias string) (*user.User, error) {
	return r.findOne(ctx, bson.M{"alias": alias})
}

func (r *User) SearchByKeyword(ctx context.Context, keyword string) (user.List, error) {
	if len(keyword) < 3 {
		return nil, nil
	}
	// An email only matches as a whole address, so search cannot be used to
	// enumerate users by domain or address fragment.
	filter := bson.M{"name": bson.M{"$regex": primitive.Regex{Pattern: regexp.QuoteMeta(keyword), Options: "i"}}}
	if strings.Contains(keyword, "@") {
		filter = bson.M{"email": bson.M{"$regex": primitive.Regex{Pattern: "^" + regexp.QuoteMeta(keyword) + "$", Options: "i"}}}
	}
	return r.find(ctx, filter, options.Find().SetLimit(10).SetSort(bson.M{"name": 1}))
}

func (r *User) FindByVerification(ctx context.Context, code string) (*user.User, error) {
	return r.findOne(ctx, bson.M{
		"verification.code": code,
	})
}

func (r *User) FindByPasswordResetRequest(ctx context.Context, pwdResetToken string) (*user.User, error) {
	return r.findOne(ctx, bson.M{
		"passwordreset.token": pwdResetToken,
	})
}

func (r *User) FindBySubOrCreate(ctx context.Context, u *user.User, sub string) (*user.User, error) {
	userDoc, _ := mongodoc.NewUser(u)
	if err := r.client.Client().FindOneAndUpdate(
		ctx,
		bson.M{
			"$or": []bson.M{
				{
					"subs": bson.M{
						"$elemMatch": bson.M{
							"$eq": sub,
						},
					},
				},
			},
		},
		bson.M{"$setOnInsert": userDoc},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After),
	).Decode(&userDoc); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return nil, user.ErrDuplicatedUser
		}
		return nil, rerror.ErrInternalByWithContext(ctx, err)
	}
	return userDoc.Model()
}

func (r *User) Create(ctx context.Context, u *user.User) error {
	doc, _ := mongodoc.NewUser(u)
	if _, err := r.client.Client().InsertOne(
		ctx,
		doc,
	); err != nil {
		if mongo.IsDuplicateKeyError(err) {
			return user.ErrDuplicatedUser
		}
		return rerror.ErrInternalByWithContext(ctx, err)
	}
	return nil
}

func (r *User) Save(ctx context.Context, u *user.User) error {
	if u.Host() != "" {
		return fmt.Errorf("cannot save an user on the different tenant(host=%s)", u.Host())
	}
	doc, id := mongodoc.NewUser(u)
	return r.client.SaveOne(ctx, id, doc)
}

func (r *User) ClaimVerification(ctx context.Context, uid user.ID, v *user.Verification, now time.Time) (bool, error) {
	return r.updateVerification(ctx, uid, bson.M{
		"$or": bson.A{
			bson.M{"verification.expiration": nil},
			bson.M{"verification.expiration": bson.M{"$lt": now}},
		},
	}, bson.M{"verification": mongodoc.NewUserVerification(v)})
}

func (r *User) ExtendVerification(ctx context.Context, uid user.ID, code string, expiration time.Time) (bool, error) {
	return r.updateVerification(ctx, uid, bson.M{"verification.code": code}, bson.M{"verification.expiration": expiration})
}

func (r *User) updateVerification(ctx context.Context, uid user.ID, filter, set bson.M) (bool, error) {
	filter["verification.verified"] = bson.M{"$ne": true}
	return r.updateFields(ctx, uid, filter, set)
}

func (r *User) StorePasswordReset(ctx context.Context, uid user.ID, email string, pr *user.PasswordReset) (bool, error) {
	return r.updateFields(ctx, uid, bson.M{"email": email}, bson.M{"passwordreset": mongodoc.NewPasswordReset(pr)})
}

func (r *User) updateFields(ctx context.Context, uid user.ID, filter, set bson.M) (bool, error) {
	filter["id"] = uid.String()
	res, err := r.client.Client().UpdateOne(ctx, filter, bson.M{"$set": set})
	if err != nil {
		return false, rerror.ErrInternalByWithContext(ctx, err)
	}
	return res.MatchedCount == 1, nil
}

func (r *User) Remove(ctx context.Context, id user.ID) error {
	return r.client.RemoveOne(ctx, bson.M{"id": id.String()})
}

func (r *User) find(ctx context.Context, filter any, options ...*options.FindOptions) (user.List, error) {
	c := mongodoc.NewUserConsumer(r.host)
	if err := r.client.Find(ctx, filter, c, options...); err != nil {
		return nil, err
	}
	return c.Result, nil
}

func (r *User) findOne(ctx context.Context, filter any) (*user.User, error) {
	c := mongodoc.NewUserConsumer(r.host)
	if err := r.client.FindOne(ctx, filter, c); err != nil {
		return nil, err
	}
	return c.Result[0], nil
}

func filterUsers(ids []user.ID, rows []*user.User) []*user.User {
	m := make(map[user.ID]*user.User, len(rows))
	for _, r := range rows {
		m[r.ID()] = r
	}
	res := make([]*user.User, 0, len(ids))
	for _, id := range ids {
		res = append(res, m[id])
	}
	return res
}

func (r *User) FindAllWithPagination(ctx context.Context, keyword *string, status user.StatusFilter, pagination *usecasex.Pagination) (user.List, *usecasex.PageInfo, error) {
	if pagination != nil && pagination.Cursor != nil {
		return nil, nil, user.ErrCursorPaginationUnsupported
	}

	var conds []bson.M
	if keyword != nil && strings.TrimSpace(*keyword) != "" {
		re := primitive.Regex{Pattern: regexp.QuoteMeta(strings.TrimSpace(*keyword)), Options: "i"}
		conds = append(conds, bson.M{"$or": []bson.M{
			{"name": bson.M{"$regex": re}},
			{"alias": bson.M{"$regex": re}},
			{"email": bson.M{"$regex": re}},
		}})
	}
	switch status {
	case user.StatusActive:
		conds = append(conds, bson.M{"deletedat": bson.M{"$exists": false}})
	case user.StatusDeleted:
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
	return r.paginate(ctx, filter, pagination)
}

func (r *User) paginate(ctx context.Context, filter bson.M, pagination *usecasex.Pagination) (user.List, *usecasex.PageInfo, error) {
	c := mongodoc.NewUserConsumer(r.host)
	pageInfo, err := r.client.Paginate(ctx, filter, nil, pagination, c)
	if err != nil {
		return nil, nil, rerror.ErrInternalBy(err)
	}
	return c.Result, pageInfo, nil
}
