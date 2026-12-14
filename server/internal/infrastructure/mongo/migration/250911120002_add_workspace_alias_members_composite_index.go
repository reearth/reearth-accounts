package migration

import (
	"context"
	"fmt"

	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func AddWorkspaceAliasMembersCompositeUniqueIndex(ctx context.Context, c DBClient) error {
	col := c.Database().Collection("workspace")

	compositeIndexModel := mongo.IndexModel{
		Keys: bson.D{
			{Key: "alias", Value: 1},
			{Key: "members", Value: 1},
		},
		Options: options.Index().SetCollation(&options.Collation{
			Locale:   "en",
			Strength: 2, // Case-insensitive comparison
		}).SetUnique(true).SetName("alias_members_case_insensitive_unique"),
	}

	_, err := col.Indexes().CreateOne(ctx, compositeIndexModel)
	if err != nil {
		return fmt.Errorf("failed to create composite unique index on workspace.alias+members: %w", err)
	}
	applog.Info(ctx, "Created composite unique case-insensitive index on workspace.alias+members", applog.Collection("workspace"), applog.IndexName("alias_members_case_insensitive_unique"))
	return nil
}
