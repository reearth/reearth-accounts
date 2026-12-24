package e2e

import (
	"net/http"
	"strconv"
	"testing"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/stretchr/testify/assert"
)

func TestWorkspacePagination_ListsOnlyWorkspacesTheCallerCanRead(t *testing.T) {
	s := startActAsUserServer(t, true)
	e := s.e
	as := func(r *httpexpect.Request) *httpexpect.Request {
		return r.WithHeaders(s.ownTokens)
	}
	restPage := func(user string, page int) *httpexpect.Object {
		return as(e.GET("/api/workspaces")).WithQuery("user_id", user).WithQuery("page", strconv.Itoa(page)).WithQuery("page_size", "1").
			Expect().Status(http.StatusOK).JSON().Object()
	}
	gqlPage := func(user string, page int) *httpexpect.Object {
		q := `query($u: ID!, $p: Int!) { findByUserWithPagination(userId: $u, pagination: {page: $p, size: 1}) { totalCount workspaces { id } } }`
		return as(e.POST("/api/graphql")).WithJSON(GraphQLRequest{Query: q, Variables: map[string]any{"u": user, "p": page}}).
			Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("findByUserWithPagination").Object()
	}

	t.Run("another user's list holds only the shared workspace", func(t *testing.T) {
		rest := restPage(privTarget.String(), 1)
		rest.Value("pagination").Object().HasValue("total", 1)
		assert.Equal(t, []string{auShared.String()}, idsOf(rest.Value("items").Array()))
		restPage(privTarget.String(), 2).Value("items").Array().IsEmpty()

		gql := gqlPage(privTarget.String(), 1)
		gql.HasValue("totalCount", 1)
		assert.Equal(t, []string{auShared.String()}, idsOf(gql.Value("workspaces").Array()))
		gqlPage(privTarget.String(), 2).Value("workspaces").Array().IsEmpty()
	})

	t.Run("the caller's own list is paged over all its workspaces", func(t *testing.T) {
		want := []string{auSubjectWS.String(), auShared.String()}
		var rest, gql []string
		for p := 1; p <= 2; p++ {
			r := restPage(auSubject.String(), p)
			r.Value("pagination").Object().HasValue("total", 2)
			rest = append(rest, idsOf(r.Value("items").Array())...)
			g := gqlPage(auSubject.String(), p)
			g.HasValue("totalCount", 2)
			gql = append(gql, idsOf(g.Value("workspaces").Array())...)
		}
		assert.ElementsMatch(t, want, rest)
		assert.ElementsMatch(t, want, gql)
	})
}
