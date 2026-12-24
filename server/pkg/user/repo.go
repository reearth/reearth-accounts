package user

import (
	"context"
	"errors"
	"time"

	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
)

var ErrDuplicatedUser = rerror.NewE(i18n.T("duplicated user"))

// ErrCursorPaginationUnsupported is returned by FindAllWithPagination when
// cursor-based pagination is requested; the admin list endpoints are offset-only.
var ErrCursorPaginationUnsupported = errors.New("cursor pagination is not supported")

// ErrNotImplemented is returned by a repository or interactor method that a
// given backend/path does not implement.
var ErrNotImplemented = errors.New("not implemented for this backend")

// StatusFilter selects which users FindAllWithPagination returns based on
// soft-delete state.
type StatusFilter string

const (
	StatusAll     StatusFilter = "all"
	StatusActive  StatusFilter = "active"
	StatusDeleted StatusFilter = "deleted"
)

//go:generate mockgen -source=./repo.go -destination=./mock_user.go -package user
type Repo interface {
	Query
	FindByVerification(context.Context, string) (*User, error)
	FindByPasswordResetRequest(context.Context, string) (*User, error)
	FindBySubOrCreate(context.Context, *User, string) (*User, error)
	Create(context.Context, *User) error
	Save(context.Context, *User) error
	// ClaimVerification stores v and returns true, unless the user is verified,
	// has a verification that is still valid at now, or does not exist. Of two
	// callers at once, only one gets true.
	ClaimVerification(ctx context.Context, uid ID, v *Verification, now time.Time) (bool, error)
	// ExtendVerification moves the expiration of the verification with this
	// code, unless it was used or replaced meanwhile.
	ExtendVerification(ctx context.Context, uid ID, code string, expiration time.Time) (bool, error)
	// StorePasswordReset stores only pr and returns true, unless the user no
	// longer has this email address or does not exist.
	StorePasswordReset(ctx context.Context, uid ID, email string, pr *PasswordReset) (bool, error)
	Remove(context.Context, ID) error
}

type Query interface {
	FindAll(context.Context) (List, error)
	FindAllWithPagination(ctx context.Context, keyword *string, status StatusFilter, pagination *usecasex.Pagination) (List, *usecasex.PageInfo, error)
	FindByAlias(context.Context, string) (*User, error)
	FindByEmail(context.Context, string) (*User, error)
	FindByID(context.Context, ID) (*User, error)
	FindByIDs(context.Context, IDList) (List, error)
	FindByIDsWithPagination(context.Context, IDList, *string, *usecasex.Pagination) (List, *usecasex.PageInfo, error)
	FindByName(context.Context, string) (*User, error)
	FindByNameOrAlias(context.Context, string) (List, error)
	FindByNameOrEmail(context.Context, string) (*User, error)
	FindBySub(context.Context, string) (*User, error)
	SearchByKeyword(context.Context, string) (List, error)
}
