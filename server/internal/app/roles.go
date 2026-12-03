package app

import (
	"context"

	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo/migration"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearthx/mongox"
	"go.mongodb.org/mongo-driver/bson"
)

// EnsureMongoRoles creates any missing built-in role. Postgres seeds them in its schema migrations; on Mongo only the RUN_MIGRATION job does.
func EnsureMongoRoles(ctx context.Context, db *mongox.Client) error {
	present, err := db.Database().Collection("role").Distinct(ctx, "name",
		bson.M{"name": bson.M{"$in": migration.BuiltinRoleNames}})
	if err != nil {
		return err
	}
	if len(present) == len(migration.BuiltinRoleNames) {
		return nil
	}

	lock, err := mongorepo.NewLock(db.Database().Collection("locks"))
	if err != nil {
		return err
	}
	config := mongorepo.NewConfig(db.Database().Collection("config"), lock)
	if _, err := config.LockAndLoad(ctx); err != nil {
		return err
	}
	defer func() {
		if uerr := config.Unlock(ctx); uerr != nil {
			applog.Warn(ctx, "failed to release the built-in roles lock", applog.Err(uerr))
		}
	}()

	return migration.AddRoles(ctx, db)
}
