package app

import (
	"context"
	"slices"
	"sync"
	"testing"

	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearthx/mongox"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

var builtinRoles = []string{"maintainer", "owner", "reader", "self", "writer"}

func TestEnsureMongoRoles_ConcurrentStartsOnEmptyDatabase(t *testing.T) {
	ctx := context.Background()
	db := mongorepo.Connect(t)(t)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = EnsureMongoRoles(ctx, mongox.NewClientWithDatabase(db))
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}

	assert.Equal(t, builtinRoles, roleNames(ctx, t, db.Collection("role")))
}

func TestEnsureMongoRoles_AllPresentWritesNothing(t *testing.T) {
	ctx := context.Background()
	db := mongorepo.Connect(t)(t)
	c := mongox.NewClientWithDatabase(db)
	require.NoError(t, EnsureMongoRoles(ctx, c))
	require.NoError(t, db.Collection("locks").Drop(ctx))

	var before []bson.M
	cur, err := db.Collection("role").Find(ctx, bson.D{})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &before))

	require.NoError(t, EnsureMongoRoles(ctx, c))

	var after []bson.M
	cur, err = db.Collection("role").Find(ctx, bson.D{})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &after))
	assert.Equal(t, before, after)

	collections, err := db.ListCollectionNames(ctx, bson.D{{Key: "name", Value: "locks"}})
	require.NoError(t, err)
	assert.Empty(t, collections, "no lock is taken when every role exists")
}

func roleNames(ctx context.Context, t *testing.T, col *mongo.Collection) []string {
	t.Helper()
	var docs []struct {
		Name string `bson:"name"`
	}
	cur, err := col.Find(ctx, bson.D{})
	require.NoError(t, err)
	require.NoError(t, cur.All(ctx, &docs))
	names := make([]string, 0, len(docs))
	for _, d := range docs {
		names = append(names, d.Name)
	}
	slices.Sort(names)
	return names
}
