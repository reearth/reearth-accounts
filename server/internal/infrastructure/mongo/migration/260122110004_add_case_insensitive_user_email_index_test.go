package migration

import (
	"context"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo/mongodoc"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/mongox/mongotest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	mongodriver "go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestAddCaseInsensitiveUserEmailIndex_CaseInsensitiveUniqueness(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	ctx := context.Background()

	// Connect to test database
	db := mongo.Connect(t)(t)
	mongoxClient := mongox.NewClientWithDatabase(db)

	err := AddCaseInsensitiveUserEmailIndex(ctx, mongoxClient)
	assert.NoError(t, err)

	col := db.Collection("user")

	// Insert first user with lowercase email
	user1 := mongodoc.UserDocument{
		ID:    "user1",
		Name:  "Test User 1",
		Alias: "testuser1",
		Email: "test@example.com",
	}

	_, err = col.InsertOne(ctx, user1)
	assert.NoError(t, err, "First user should insert successfully")

	// Try to insert second user with uppercase email - should fail
	user2 := mongodoc.UserDocument{
		ID:    "user2",
		Name:  "Test User 2",
		Alias: "testuser2",
		Email: "TEST@EXAMPLE.COM", // Same as first but uppercase
	}

	_, err = col.InsertOne(ctx, user2)
	assert.Error(t, err, "Second user with case-different email should fail")
	assert.True(t, mongodriver.IsDuplicateKeyError(err), "Should be duplicate key error")
}

func TestUserSave_DuplicateEmailStaysOutOfLogs(t *testing.T) {
	const email = "made.up@example.test"
	connect := mongotest.Connect(t)

	tests := []struct {
		name        string
		index       string
		createIndex func(context.Context, *mongox.Client) error
	}{
		{
			name:        "case-insensitive index",
			index:       "email_case_insensitive_unique",
			createIndex: AddCaseInsensitiveUserEmailIndex,
		},
		{
			name:  "plain index",
			index: "email_unique",
			createIndex: func(ctx context.Context, c *mongox.Client) error {
				_, err := c.Database().Collection("user").Indexes().CreateOne(ctx, mongodriver.IndexModel{
					Keys:    bson.D{{Key: "email", Value: 1}},
					Options: options.Index().SetUnique(true).SetName("email_unique"),
				})
				return err
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			client := mongox.NewClientWithDatabase(connect(t))
			require.NoError(t, tt.createIndex(ctx, client))
			users := mongo.NewUser(client)
			newUser := func() *user.User {
				return user.New().NewID().Workspace(user.NewWorkspaceID()).Name("made-up-name").Email(email).MustBuild()
			}
			require.NoError(t, users.Save(ctx, newUser()))
			logs := captureLog(t)

			err := users.Save(ctx, newUser())

			require.True(t, mongodriver.IsDuplicateKeyError(err))
			assertLogLacks(t, logs.String(), email)
			conflicts := logLines(logs.String(), tt.index)
			require.Len(t, conflicts, 1)
			assert.Contains(t, conflicts[0], "dup key: { <redacted> }")
		})
	}
}
