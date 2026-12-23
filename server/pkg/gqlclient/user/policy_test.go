package user_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/jarcoal/httpmock"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient/user"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	policyEndpoint = "https://accounts.example.com/api/graphql"

	mePoliciesJSON = `{
		"pendingPolicies": [
			{"type": "tos", "version": "2.0.0", "title": "Terms of Service", "url": "https://example.com/tos/2", "effectiveDate": "2026-11-01T00:00:00Z", "required": true},
			{"type": "privacy", "version": "3.0.0", "title": "Privacy Policy", "url": null, "effectiveDate": "2026-11-02T00:00:00Z", "required": false}
		],
		"upcomingPolicies": [
			{"type": "tos", "version": "3.0.0", "title": "Terms of Service", "url": "https://example.com/tos/3", "effectiveDate": "2027-01-01T00:00:00Z", "required": true}
		],
		"policyAcceptances": [
			{"type": "tos", "version": "1.0.0", "acceptedAt": "2026-01-15T09:30:00Z"}
		]
	}`

	policyErrorJSON = `{"errors": [{"message": "invalid operator"}], "data": null}`

	clientRefusalJSON = `{"errors": [{"message": "this operation is not open to client tokens", "extensions": {"code": "FORBIDDEN"}}], "data": null}`
)

var wantPolicies = user.Policies{
	Pending: []user.PolicyVersion{
		{Type: "tos", Version: "2.0.0", Title: "Terms of Service", URL: "https://example.com/tos/2", EffectiveDate: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), Required: true},
		{Type: "privacy", Version: "3.0.0", Title: "Privacy Policy", EffectiveDate: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)},
	},
	Upcoming: []user.PolicyVersion{
		{Type: "tos", Version: "3.0.0", Title: "Terms of Service", URL: "https://example.com/tos/3", EffectiveDate: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Required: true},
	},
	Acceptances: []user.PolicyAcceptance{
		{Type: "tos", Version: "1.0.0", AcceptedAt: time.Date(2026, 1, 15, 9, 30, 0, 0, time.UTC)},
	},
}

func newPolicyClient(t *testing.T) *gqlclient.Client {
	t.Helper()
	httpmock.Activate()
	t.Cleanup(httpmock.DeactivateAndReset)
	return gqlclient.NewClient("https://accounts.example.com", 30, httpmock.DefaultTransport)
}

func TestUserRepo_FindPolicies(t *testing.T) {
	ctx := context.Background()

	t.Run("decodes pending, upcoming and accepted versions", func(t *testing.T) {
		client := newPolicyClient(t)
		httpmock.RegisterResponder("POST", policyEndpoint,
			httpmock.NewStringResponder(http.StatusOK, `{"data": {"me": `+mePoliciesJSON+`}}`))

		got, err := client.UserRepo.FindPolicies(ctx)

		require.NoError(t, err)
		assert.Equal(t, wantPolicies, got)
	})

	t.Run("returns empty lists when nothing is configured", func(t *testing.T) {
		client := newPolicyClient(t)
		httpmock.RegisterResponder("POST", policyEndpoint,
			httpmock.NewStringResponder(http.StatusOK, `{"data": {"me": {"pendingPolicies": [], "upcomingPolicies": [], "policyAcceptances": []}}}`))

		got, err := client.UserRepo.FindPolicies(ctx)

		require.NoError(t, err)
		assert.Empty(t, got.Pending)
		assert.Empty(t, got.Upcoming)
		assert.Empty(t, got.Acceptances)
	})

	t.Run("surfaces a GraphQL error", func(t *testing.T) {
		client := newPolicyClient(t)
		httpmock.RegisterResponder("POST", policyEndpoint,
			httpmock.NewStringResponder(http.StatusOK, policyErrorJSON))

		_, err := client.UserRepo.FindPolicies(ctx)

		assert.ErrorContains(t, err, "invalid operator")
	})

	t.Run("returns an error when accounts refuses a client token", func(t *testing.T) {
		client := newPolicyClient(t)
		httpmock.RegisterResponder("POST", policyEndpoint,
			httpmock.NewStringResponder(http.StatusForbidden, clientRefusalJSON))

		got, err := client.UserRepo.FindPolicies(ctx)

		assert.ErrorContains(t, err, "403")
		assert.Equal(t, user.Policies{}, got)
	})
}
