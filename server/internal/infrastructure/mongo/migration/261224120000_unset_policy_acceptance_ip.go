package migration

import (
	"context"
	"fmt"

	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"go.mongodb.org/mongo-driver/bson"
)

// UnsetPolicyAcceptanceIP removes the client IP that earlier versions stored
// with a policy acceptance.
func UnsetPolicyAcceptanceIP(ctx context.Context, c DBClient) error {
	col := c.Database().Collection("policy_acceptances")

	res, err := col.UpdateMany(ctx, bson.M{"ip": bson.M{"$exists": true}}, bson.M{"$unset": bson.M{"ip": ""}})
	if err != nil {
		return fmt.Errorf("failed to unset policy_acceptances.ip: %w", err)
	}
	applog.Info(ctx, "Unset policy_acceptances.ip", applog.Collection("policy_acceptances"), applog.Count(int(res.ModifiedCount)))
	return nil
}
