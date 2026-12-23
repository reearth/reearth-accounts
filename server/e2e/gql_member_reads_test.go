package e2e

import (
	"net/http"
	"testing"

	"github.com/golang-jwt/jwt/v5"
)

func TestMemberReads_NeedAToken(t *testing.T) {
	e, idp := startServiceCallerServer(t)
	ws := svcWsOwned.String()
	queries := map[string]struct {
		req             GraphQLRequest
		want            string
		integrationRead bool
	}{
		"findByID":    {GraphQLRequest{Query: `query($id: ID!) { findByID(id: $id) { id } }`, Variables: map[string]any{"id": ws}}, ws, true},
		"findByIDs":   {GraphQLRequest{Query: `query($ids: [ID!]!) { findByIDs(ids: $ids) { id } }`, Variables: map[string]any{"ids": []string{ws}}}, ws, true},
		"findByAlias": {GraphQLRequest{Query: `query($a: String!) { findByAlias(alias: $a) { id } }`, Variables: map[string]any{"a": "a-" + ws}}, ws, true},
		"findUsersByIDsWithPagination": {GraphQLRequest{
			Query:     `query($ids: [ID!]!) { findUsersByIDsWithPagination(ids: $ids, pagination: {page: 1, size: 10}) { users { id } } }`,
			Variables: map[string]any{"ids": []string{svcOwnerUID.String()}},
		}, svcOwnerUID.String(), false},
	}
	userTok := actingFor(idp.token(t, jwt.MapClaims{"sub": "auth0|svc-owner"}))
	anonClient := actingFor(idp.clientToken(t, "svc-anon"))
	integration := actingFor(idp.clientToken(t, "svc-flow"), "integration:"+svcIntegration.String())
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			e.POST("/api/graphql").WithJSON(q.req).Expect().Status(http.StatusUnauthorized)
			refusedGQL(t, e, anonClient, q.req.Query, q.req.Variables)
			allowed := []map[string]string{userTok}
			if q.integrationRead {
				allowed = append(allowed, integration)
			} else {
				refusedGQL(t, e, integration, q.req.Query, q.req.Variables)
			}
			for _, h := range allowed {
				e.POST("/api/graphql").WithHeaders(h).WithJSON(q.req).Expect().
					Status(http.StatusOK).Body().Contains(q.want).NotContains(`"errors"`)
			}
		})
	}
}
