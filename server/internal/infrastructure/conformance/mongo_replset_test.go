//go:build integration

package conformance

import (
	"context"
	"testing"

	"github.com/google/uuid"
	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/stretchr/testify/require"
	tcmongo "github.com/testcontainers/testcontainers-go/modules/mongodb"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// TestMongoReplicaSetInvitations runs the invitation suite on a replica set
// with transactions on. TestMongoConformance covers a standalone server.
func TestMongoReplicaSetInvitations(t *testing.T) {
	ctx := context.Background()

	c, err := tcmongo.Run(ctx, "mongo:6", tcmongo.WithReplicaSet("rs0"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(ctx) })
	dsn, err := c.ConnectionString(ctx)
	require.NoError(t, err)
	cli, err := mongo.Connect(ctx, options.Client().ApplyURI(dsn))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cli.Disconnect(ctx) })

	runInvitation(t, func(t *testing.T) (*repo.Container, Caps, func()) {
		db := cli.Database("conf_" + uuid.NewString())
		repos, err := mongorepo.New(ctx, db, true, false, nil)
		require.NoError(t, err)
		require.NoError(t, mongorepo.EnsureIndexes(ctx, db))
		return repos, Caps{RealTransactions: true}, func() { _ = db.Drop(ctx) }
	})
}
