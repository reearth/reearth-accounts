package e2e

import (
	"net/http"
	"testing"

	"github.com/gavv/httpexpect/v2"
	"github.com/stretchr/testify/assert"
)

const anonAuthConfig = `authConfig { auth0Domain }`

var anonPublicShapes = map[string]string{
	"a public field in a root spread":     `query { ...F } fragment F on Query { ` + anonAuthConfig + ` }`,
	"a public field in a root fragment":   `{ ... on Query { ` + anonAuthConfig + ` } }`,
	"a top-level __typename":              `{ __typename ` + anonAuthConfig + ` }`,
	"a public field in a nested spread":   `query { ...A } fragment A on Query { ...B } fragment B on Query { ` + anonAuthConfig + ` }`,
	"a public field in a spread with one": `query { ` + anonAuthConfig + ` ...F } fragment F on Query { findByAlias(alias: "nope") { id } }`,
}

var anonClosedShapes = map[string]string{
	"a closed field in a root spread":          `query { ...F } fragment F on Query { me { id } }`,
	"a closed field in a root fragment":        `{ ... on Query { me { id } } }`,
	"a closed field in a nested spread":        `query { ...A } fragment A on Query { ...B } fragment B on Query { me { id } }`,
	"a public and a closed field":              `{ ` + anonAuthConfig + ` me { id } }`,
	"a public field and a closed spread":       `query { ` + anonAuthConfig + ` ...F } fragment F on Query { me { id } }`,
	"__typename and a closed field":            `{ __typename me { id } }`,
	"a closed field behind a public alias":     `{ authConfig: me { id } }`,
	"a closed field under @skip(if: true)":     `{ ` + anonAuthConfig + ` me @skip(if: true) { id } }`,
	"a closed field under @include(if: false)": `{ ` + anonAuthConfig + ` ... on Query @include(if: false) { me { id } } }`,
	"an introspection field":                   `{ __schema { queryType { name } } }`,
}

func postAnonGQL(t *testing.T, e *httpexpect.Expect, h map[string]string, req GraphQLRequest) *httpexpect.Response {
	t.Helper()
	return e.POST("/api/graphql").WithReporter(t).WithHeaders(h).WithJSON(req).Expect()
}

func expectNoTokenRefusal(t *testing.T, res *httpexpect.Response) {
	t.Helper()
	res.Status(http.StatusUnauthorized).Body().IsEqual(http.StatusText(http.StatusUnauthorized) + "\n")
}

func expectClientRefusal(t *testing.T, res *httpexpect.Response) {
	t.Helper()
	o := res.Status(http.StatusForbidden).JSON().Object()
	assert.Nil(t, o.Raw()["data"], "no resolver ran")
	o.Value("errors").Array().Length().IsEqual(1)
	o.Value("errors").Array().Value(0).Object().Value("extensions").Object().HasValue("code", "FORBIDDEN")
}

func TestGQLAnonymous_PublicFieldsOnlyAtTheRootOfTheOperation(t *testing.T) {
	e, idp := startServiceCallerServer(t)
	noToken := map[string]string{}
	client := actingFor(idp.clientToken(t, "svc-anon"))

	t.Run("a public field selected at the root is answered", func(t *testing.T) {
		for who, h := range map[string]map[string]string{"with no token": noToken, "with a client token and no header": client} {
			t.Run(who, func(t *testing.T) {
				postAnonGQL(t, e, h, GraphQLRequest{Query: `{ ` + anonAuthConfig + ` }`}).
					Status(http.StatusOK).JSON().Object().
					Value("data").Object().Value("authConfig").Object().ContainsKey("auth0Domain")
			})
		}
	})
	for name, q := range anonPublicShapes {
		t.Run("with no token: "+name, func(t *testing.T) {
			expectNoTokenRefusal(t, postAnonGQL(t, e, noToken, GraphQLRequest{Query: q}))
		})
		t.Run("with a client token and no header: "+name, func(t *testing.T) {
			expectClientRefusal(t, postAnonGQL(t, e, client, GraphQLRequest{Query: q}))
		})
	}
}

func TestGQLAnonymous_ClosedFieldsStayClosed(t *testing.T) {
	e, idp := startServiceCallerServer(t)
	noToken := map[string]string{}
	client := actingFor(idp.clientToken(t, "svc-anon"))

	for name, q := range anonClosedShapes {
		t.Run("with no token: "+name, func(t *testing.T) {
			expectNoTokenRefusal(t, postAnonGQL(t, e, noToken, GraphQLRequest{Query: q}))
		})
		t.Run("with a client token and no header: "+name, func(t *testing.T) {
			expectClientRefusal(t, postAnonGQL(t, e, client, GraphQLRequest{Query: q}))
		})
	}
	t.Run("the operation named by operationName is the one checked", func(t *testing.T) {
		doc := `query Open { ...F } query Closed { ...G } fragment F on Query { ` + anonAuthConfig + ` } fragment G on Query { me { id } }`
		req := GraphQLRequest{Query: doc, OperationName: "Closed"}
		expectNoTokenRefusal(t, postAnonGQL(t, e, noToken, req))
		expectClientRefusal(t, postAnonGQL(t, e, client, req))
	})
	t.Run("a client token cannot reach a public mutation through a fragment", func(t *testing.T) {
		expectClientRefusal(t, postAnonGQL(t, e, client, GraphQLRequest{
			Query: `mutation { ...M } fragment M on Mutation { createVerification(input: {email: "nobody@example.com"}) }`,
		}))
	})
}
