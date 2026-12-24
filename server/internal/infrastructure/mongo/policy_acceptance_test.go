package mongo

import (
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/legal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/bson"
)

func TestPolicyAcceptanceDoc_IP(t *testing.T) {
	a := legal.Acceptance{
		AcceptedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Client:     legal.Client{Origin: "https://app.example.com", UserAgent: "ua"},
		Ref:        legal.Ref{Type: "tos", Version: legal.MustParseVersion("1.0.0")},
		UserID:     id.NewUserID(),
	}
	raw, err := bson.Marshal(newPolicyAcceptanceDoc(a))
	require.NoError(t, err)
	var stored bson.M
	require.NoError(t, bson.Unmarshal(raw, &stored))
	assert.NotContains(t, stored, "ip")

	for name, ip := range map[string]any{
		"valid":        "203.0.113.7",
		"empty":        "",
		"malformed":    "not an address",
		"not a string": 7,
	} {
		t.Run("old document with ip: "+name, func(t *testing.T) {
			stored["ip"] = ip
			old, err := bson.Marshal(stored)
			require.NoError(t, err)
			var doc policyAcceptanceDoc
			require.NoError(t, bson.Unmarshal(old, &doc))
			got, err := doc.model()
			require.NoError(t, err)
			assert.Equal(t, a, got)
		})
	}
}
