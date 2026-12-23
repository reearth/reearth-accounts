package migration

import (
	"context"
	"testing"
	"time"

	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/mongox/mongotest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo/options"
)

func TestUnsetPolicyAcceptanceIP(t *testing.T) {
	ctx := context.Background()
	db := mongotest.Connect(t)(t)
	c := mongox.NewClientWithDatabase(db)
	col := db.Collection("policy_acceptances")

	require.NoError(t, UnsetPolicyAcceptanceIP(ctx, c), "no collection yet")

	acceptedAt := primitive.NewDateTimeFromTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	var before []any
	var want []bson.M
	for i, ip := range []any{"203.0.113.7", "", "not an address", nil} {
		doc := bson.M{
			"_id":        int32(i),
			"acceptedAt": acceptedAt,
			"origin":     "https://app.example.com",
			"type":       "tos",
			"user":       "u",
			"userAgent":  "ua",
			"version":    "1.0.0",
		}
		want = append(want, doc)
		with := bson.M{"ip": ip}
		for k, v := range doc {
			with[k] = v
		}
		before = append(before, with)
	}
	never := bson.M{"_id": int32(len(want)), "acceptedAt": acceptedAt, "origin": "", "type": "tos", "user": "u2", "userAgent": "", "version": "1.0.0"}
	want = append(want, never)
	_, err := col.InsertMany(ctx, append(before, never))
	require.NoError(t, err)

	for _, run := range []string{"first run", "second run"} {
		require.NoError(t, UnsetPolicyAcceptanceIP(ctx, c), run)
		cur, err := col.Find(ctx, bson.M{}, options.Find().SetSort(bson.M{"_id": 1}))
		require.NoError(t, err)
		var got []bson.M
		require.NoError(t, cur.All(ctx, &got))
		assert.Equal(t, want, got, run)
	}
}
