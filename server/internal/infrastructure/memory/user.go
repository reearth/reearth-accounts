package memory

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
	"github.com/reearth/reearthx/util"
)

type User struct {
	data *util.SyncMap[user.ID, *user.User]
	err  error
	// saving makes the check and the write of an update one step.
	saving sync.Mutex
}

func NewUser() *User {
	return &User{
		data: &util.SyncMap[user.ID, *user.User]{},
	}
}

func NewUserWith(users ...*user.User) *User {
	r := NewUser()
	for _, u := range users {
		r.data.Store(u.ID(), u)
	}
	return r
}

func (r *User) FindAll(ctx context.Context) (user.List, error) {
	if r.err != nil {
		return nil, r.err
	}

	res := r.data.FindAll(func(key user.ID, value *user.User) bool {
		return true
	})

	return res, nil
}

func (r *User) FindAllWithPagination(_ context.Context, keyword *string, status user.StatusFilter, pagination *usecasex.Pagination) (user.List, *usecasex.PageInfo, error) {
	if r.err != nil {
		return nil, nil, r.err
	}
	if pagination != nil && pagination.Cursor != nil {
		return nil, nil, user.ErrCursorPaginationUnsupported
	}

	kw := ""
	if keyword != nil {
		kw = strings.ToLower(strings.TrimSpace(*keyword))
	}
	all := r.data.FindAll(func(_ user.ID, v *user.User) bool {
		switch status {
		case user.StatusActive:
			if v.DeletedAt() != nil {
				return false
			}
		case user.StatusDeleted:
			if v.DeletedAt() == nil {
				return false
			}
		}
		if kw == "" {
			return true
		}
		return strings.Contains(strings.ToLower(v.Name()), kw) ||
			strings.Contains(strings.ToLower(v.Alias()), kw) ||
			strings.Contains(strings.ToLower(v.Email()), kw)
	})
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID().Compare(all[j].ID()) < 0 })

	total := int64(len(all))
	if pagination == nil || pagination.Offset == nil {
		return all, usecasex.NewPageInfo(total, nil, nil, false, false), nil
	}
	offset := pagination.Offset.Offset
	limit := pagination.Offset.Limit
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return all[offset:end], usecasex.NewPageInfo(total, nil, nil, end < total, offset > 0), nil
}

func (r *User) FindByIDs(_ context.Context, ids user.IDList) (user.List, error) {
	if r.err != nil {
		return nil, r.err
	}

	res := make(user.List, len(ids))
	for i, id := range ids {
		res[i], _ = r.data.Load(id)
	}
	return res, nil
}

func (r *User) FindByIDsWithPagination(_ context.Context, ids user.IDList, alias *string, pagination *usecasex.Pagination) (user.List, *usecasex.PageInfo, error) {
	if r.err != nil {
		return nil, nil, r.err
	}

	users := user.List(r.data.FindAll(func(key user.ID, value *user.User) bool {
		return ids.Has(key)
	}))

	if len(users) == 0 {
		return nil, nil, rerror.ErrNotFound
	}

	if alias != nil {
		aliasStr := strings.ToLower(strings.TrimSpace(*alias))
		filtered := make(user.List, 0)
		for _, u := range users {
			if strings.Contains(strings.ToLower(u.Name()), aliasStr) || strings.Contains(strings.ToLower(u.Alias()), aliasStr) {
				filtered = append(filtered, u)
			}
		}
		users = filtered
	}

	startCursor, endCursor := usecasex.Cursor(users[0].ID().String()), usecasex.Cursor(users[len(users)-1].ID().String())

	return users, usecasex.NewPageInfo(
		int64(len(users)),
		&startCursor,
		&endCursor,
		true,
		true,
	), nil
}

func (r *User) FindByID(_ context.Context, v user.ID) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return key == v
	}), rerror.ErrNotFound)
}

func (r *User) FindBySub(_ context.Context, auth0sub string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if auth0sub == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Auths().Has(auth0sub)
	}), rerror.ErrNotFound)
}

func (r *User) FindByPasswordResetRequest(_ context.Context, token string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if token == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.PasswordReset() != nil && value.PasswordReset().Token == token
	}), rerror.ErrNotFound)
}

func (r *User) FindByEmail(_ context.Context, email string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if email == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Email() == email
	}), rerror.ErrNotFound)
}

func (r *User) FindByName(_ context.Context, name string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if name == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Name() == name
	}), rerror.ErrNotFound)
}

func (r *User) FindByNameOrEmail(_ context.Context, nameOrEmail string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if nameOrEmail == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Email() == nameOrEmail || value.Name() == nameOrEmail
	}), rerror.ErrNotFound)
}

func (r *User) FindByNameOrAlias(_ context.Context, nameOrAlias string) (user.List, error) {
	if r.err != nil {
		return nil, r.err
	}

	if nameOrAlias == "" {
		return nil, rerror.ErrInvalidParams
	}

	res := user.List{}
	r.data.Range(func(key user.ID, value *user.User) bool {
		if value.Name() == nameOrAlias || value.Alias() == nameOrAlias {
			res = append(res, value)
		}
		return true
	})

	if len(res) == 0 {
		return nil, rerror.ErrNotFound
	}

	return res, nil
}

func (r *User) FindByAlias(_ context.Context, alias string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if alias == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Alias() == alias
	}), rerror.ErrNotFound)
}

func (r *User) SearchByKeyword(_ context.Context, keyword string) (user.List, error) {
	if r.err != nil {
		return nil, r.err
	}

	if len(keyword) < 3 {
		return nil, nil
	}

	keyword = strings.TrimSpace(strings.ToLower(keyword))

	isEmail := strings.Contains(keyword, "@")
	return r.data.FindAll(func(key user.ID, value *user.User) bool {
		if isEmail {
			return strings.EqualFold(value.Email(), keyword)
		}
		return strings.Contains(strings.ToLower(value.Name()), keyword)
	}), nil
}

func (r *User) FindByVerification(_ context.Context, code string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	if code == "" {
		return nil, rerror.ErrInvalidParams
	}

	return rerror.ErrIfNil(r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Verification() != nil && value.Verification().Code() == code

	}), rerror.ErrNotFound)
}

func (r *User) FindBySubOrCreate(_ context.Context, u *user.User, sub string) (*user.User, error) {
	if r.err != nil {
		return nil, r.err
	}

	u2 := r.data.Find(func(key user.ID, value *user.User) bool {
		return value.Auths().Has(sub)
	})
	if u2 == nil {
		r.data.Store(u.ID(), u)
		return u, nil
	}
	return u2, nil
}

func (r *User) Create(_ context.Context, u *user.User) error {
	if r.err != nil {
		return r.err
	}

	if _, ok := r.data.Load(u.ID()); !ok {
		r.data.Store(u.ID(), u)
	} else {
		return user.ErrDuplicatedUser
	}

	return nil
}

func (r *User) Save(_ context.Context, u *user.User) error {
	if r.err != nil {
		return r.err
	}

	r.saving.Lock()
	defer r.saving.Unlock()
	r.data.Store(u.ID(), u)
	return nil
}

func (r *User) ClaimVerification(_ context.Context, uid user.ID, v *user.Verification, now time.Time) (bool, error) {
	return r.update(uid, func(u *user.User) bool {
		return !u.Verification().IsVerified() && u.Verification().Expiration().Before(now)
	}, func(u *user.User) { u.SetVerification(v) })
}

func (r *User) ExtendVerification(_ context.Context, uid user.ID, code string, expiration time.Time) (bool, error) {
	return r.update(uid, func(u *user.User) bool {
		return !u.Verification().IsVerified() && u.Verification().Code() == code
	}, func(u *user.User) { u.SetVerification(user.VerificationFrom(code, expiration, false)) })
}

func (r *User) StorePasswordReset(_ context.Context, uid user.ID, email string, pr *user.PasswordReset) (bool, error) {
	return r.update(uid, func(u *user.User) bool {
		return u.Email() == email
	}, func(u *user.User) { u.SetPasswordReset(pr) })
}

func (r *User) update(uid user.ID, matches func(*user.User) bool, set func(*user.User)) (bool, error) {
	if r.err != nil {
		return false, r.err
	}
	r.saving.Lock()
	defer r.saving.Unlock()
	u, ok := r.data.Load(uid)
	if !ok || !matches(u) {
		return false, nil
	}
	u = u.Clone()
	set(u)
	r.data.Store(uid, u)
	return true, nil
}

func (r *User) Remove(_ context.Context, user user.ID) error {
	if r.err != nil {
		return r.err
	}

	r.data.Delete(user)
	return nil
}

func SetUserError(r user.Repo, err error) {
	r.(*User).err = err
}
