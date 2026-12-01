package migration

import (
	"context"
	"testing"

	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/mongox/mongotest"
	"github.com/stretchr/testify/assert"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
)

func TestWorkspaceIntegrationsWildcardIndexModel(t *testing.T) {
	model := workspaceIntegrationsWildcardIndexModel()
	assert.Equal(t, bson.D{{Key: "integrations.$**", Value: 1}}, model.Keys)
}

func TestMigrationsRegisterWorkspaceIntegrationsWildcardIndex(t *testing.T) {
	_, ok := migrations[261130120000]
	assert.True(t, ok, "migration 261130120000 should be registered")
}

func TestAddWorkspaceIntegrationsWildcardIndex(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	col := db.Collection("workspace")

	testWorkspace := bson.M{
		"_id":   primitive.NewObjectID(),
		"alias": "test-workspace",
		"name":  "Test Workspace",
		"members": bson.M{
			"user1": bson.M{"role": "owner", "invitedby": "user1", "disabled": false},
		},
		"integrations": bson.M{
			"integration1": bson.M{"role": "writer", "invitedby": "user1", "disabled": false},
		},
		"personal": false,
	}
	_, err := col.InsertOne(ctx, testWorkspace)
	assert.NoError(t, err)

	c := mongox.NewClientWithDatabase(db)
	assert.NoError(t, AddWorkspaceIntegrationsWildcardIndex(ctx, c))
	// Running it again must not fail: creating an identical index is a no-op.
	assert.NoError(t, AddWorkspaceIntegrationsWildcardIndex(ctx, c))

	cursor, err := col.Indexes().List(ctx)
	assert.NoError(t, err)
	defer func() {
		_ = cursor.Close(ctx)
	}()
	var indexes []bson.M
	assert.NoError(t, cursor.All(ctx, &indexes))

	found := false
	for _, index := range indexes {
		if keys, ok := index["key"].(bson.M); ok {
			if _, ok := keys["integrations.$**"]; ok {
				found = true
			}
		}
	}
	assert.True(t, found, "wildcard index on workspace.integrations should exist")

	// The query FindByIntegration(s) runs still matches with the index in place.
	var result bson.M
	err = col.FindOne(ctx, bson.M{"integrations.integration1": bson.M{"$exists": true}}).Decode(&result)
	assert.NoError(t, err)
	assert.Equal(t, testWorkspace["alias"], result["alias"])

	err = col.FindOne(ctx, bson.M{"integrations.nonexistent": bson.M{"$exists": true}}).Decode(&result)
	assert.ErrorIs(t, err, mongo.ErrNoDocuments)
}
