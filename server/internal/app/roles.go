package app

import (
	"context"
	"slices"

	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo/migration"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearthx/mongox"
	"go.mongodb.org/mongo-driver/bson"
)

const builtinRolesLockName = "builtin-roles"

// EnsureMongoRoles creates any missing built-in role. Postgres seeds them in its
// schema migrations; Mongo only did so in the separate migration job.
func EnsureMongoRoles(ctx context.Context, db *mongox.Client) error {
	names, err := db.Database().Collection("role").Distinct(ctx, "name", bson.D{})
	if err != nil {
		return err
	}
	if allBuiltinRolesPresent(names) {
		return nil
	}

	lock, err := mongorepo.NewLock(db.Database().Collection("locks"))
	if err != nil {
		return err
	}
	if err := lock.Lock(ctx, builtinRolesLockName); err != nil {
		return err
	}
	defer func() {
		if uerr := lock.Unlock(ctx, builtinRolesLockName); uerr != nil {
			applog.Warn(ctx, "failed to release the built-in roles lock", applog.Err(uerr))
		}
	}()

	return migration.AddRoles(ctx, db)
}

func allBuiltinRolesPresent(names []any) bool {
	for _, want := range migration.BuiltinRoleNames {
		if !slices.Contains(names, any(want)) {
			return false
		}
	}
	return true
}
