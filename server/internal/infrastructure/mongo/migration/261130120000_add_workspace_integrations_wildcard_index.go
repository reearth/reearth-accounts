package migration

import (
	"context"
	"fmt"

	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

// AddWorkspaceIntegrationsWildcardIndex creates a wildcard index over the
// workspace.integrations subdocument.
//
// FindByIntegration/FindByIntegrations filter on
// "integrations.<integrationID>: {$exists: true}". integrations is a map keyed
// by integration ID, so, as with members (AddWorkspaceMembersWildcardIndex),
// only a wildcard index can serve that query without a collection scan. It
// needs no backfill or change to the document shape.
func AddWorkspaceIntegrationsWildcardIndex(ctx context.Context, c DBClient) error {
	col := c.Database().Collection("workspace")

	name, err := col.Indexes().CreateOne(ctx, workspaceIntegrationsWildcardIndexModel())
	if err != nil {
		return fmt.Errorf("failed to create wildcard index on workspace.integrations: %w", err)
	}
	applog.Info(ctx, "Created wildcard index on workspace.integrations", applog.Collection("workspace"), applog.IndexName(name))
	return nil
}

func workspaceIntegrationsWildcardIndexModel() mongo.IndexModel {
	return mongo.IndexModel{
		Keys: bson.D{{Key: "integrations.$**", Value: 1}},
	}
}
