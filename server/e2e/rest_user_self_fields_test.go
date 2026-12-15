package e2e

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/gavv/httpexpect/v2"
	"github.com/reearth/reearth-accounts/server/internal/adapter/gql"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/stretchr/testify/require"
)

// restUserKeys maps each field of the GraphQL User type that only its owner
// sees to the key REST user responses carry it under.
var restUserKeys = map[string]string{"email": "email", "auths": "auths"}

func selfOnlyRESTUserKeys(t *testing.T) []string {
	t.Helper()
	def := gql.NewExecutableSchema(gql.Config{}).Schema().Types["User"]
	require.NotNil(t, def, "GraphQL User type")
	var keys []string
	for _, f := range def.Fields {
		if visibilityLevel(f) == "PUBLIC" {
			continue
		}
		k, ok := restUserKeys[f.Name]
		if !ok {
			t.Fatalf("User.%s is %s in GraphQL but has no REST key in restUserKeys", f.Name, visibilityLevel(f))
		}
		keys = append(keys, k)
	}
	require.NotEmpty(t, keys)
	return keys
}

// seedUsersWithAuths gives both users a login provider, so a hidden auths
// list is hidden and not merely empty.
func seedUsersWithAuths(ctx context.Context, r *repo.Container) error {
	if err := seedBillingEmailREST(false)(ctx, r); err != nil {
		return err
	}
	for uid, a := range map[user.ID]user.Auth{
		restOtherUID: {Provider: "google-oauth2", Sub: "google-oauth2|other"},
		restDemoUID:  {Provider: "auth0", Sub: "auth0|demo"},
	} {
		u, err := r.User.FindByID(ctx, uid)
		if err != nil {
			return err
		}
		u.AddAuth(a)
		if err := r.User.Save(ctx, u); err != nil {
			return err
		}
	}
	return nil
}

type restUserLookup struct {
	get    func() *httpexpect.Object
	absent []string
}

func TestREST_SelfOnlyUserFieldsHiddenFromOtherUsers(t *testing.T) {
	keys := selfOnlyRESTUserKeys(t)
	exp, _ := StartServer(t, &app.Config{Mock_Auth: true}, false, seedUsersWithAuths)

	other := restOtherUID.String()
	ids := other + "," + restDemoUID.String()
	team := "/api/workspaces/" + restMemberTeamWID.String()
	lookups := map[string]restUserLookup{
		"get by id": {get: func() *httpexpect.Object {
			return exp.GET("/api/users/" + other).Expect().Status(http.StatusOK).JSON().Object()
		}},
		"list by ids": {get: func() *httpexpect.Object {
			return findByID(t, exp.GET("/api/users").WithQuery("ids", ids).
				Expect().Status(http.StatusOK).JSON().Array(), other)
		}},
		"list by ids paginated": {get: func() *httpexpect.Object {
			return findByID(t, exp.GET("/api/users").WithQuery("ids", ids).WithQuery("page", 1).
				Expect().Status(http.StatusOK).JSON().Object().Value("items").Array(), other)
		}},
		"by sub": {get: func() *httpexpect.Object {
			return exp.GET("/api/users/by-sub").WithQuery("subs", "google-oauth2|other").
				Expect().Status(http.StatusOK).JSON().Array().Value(0).Object().Value("user").Object()
		}},
		"search": {get: func() *httpexpect.Object {
			return findByID(t, exp.GET("/api/users/search").WithQuery("keyword", "Other REST").
				Expect().Status(http.StatusOK).JSON().Array(), other)
		}},
		"by alias": {get: func() *httpexpect.Object {
			return exp.GET("/api/users/by-alias").WithQuery("alias", "other-rest-user").
				Expect().Status(http.StatusOK).JSON().Object()
		}},
		"by name or alias": {get: func() *httpexpect.Object {
			return findByID(t, exp.GET("/api/users/by-name-or-alias").WithQuery("q", "other-rest-user").
				Expect().Status(http.StatusOK).JSON().Array(), other)
		}},
		"by name or email": {absent: []string{"auths"}, get: func() *httpexpect.Object {
			return exp.GET("/api/users/by-name-or-email").WithQuery("q", "other-rest@example.com").
				Expect().Status(http.StatusOK).JSON().Object()
		}},
		"workspace member": {get: func() *httpexpect.Object {
			return memberUser(t, exp.GET(team).WithQuery("expand", "members.user").
				Expect().Status(http.StatusOK).JSON().Object(), other)
		}},
	}
	for name, l := range lookups {
		t.Run(name, func(t *testing.T) {
			o := l.get().HasValue("id", other).NotContainsKey("subs")
			for _, k := range keys {
				if slices.Contains(l.absent, k) {
					o.NotContainsKey(k)
					continue
				}
				if v := o.Value(k).Raw(); !isEmpty(v) {
					t.Errorf("%s = %v, want empty", k, v)
				}
			}
		})
	}

	t.Run("listing all users with every email is maintainer only", func(t *testing.T) {
		exp.GET("/api/users/all").Expect().Status(http.StatusForbidden).
			JSON().Object().NotContainsKey("items")
	})

	t.Run("own record keeps its own fields", func(t *testing.T) {
		own := restDemoUID.String()
		for _, o := range []*httpexpect.Object{
			exp.GET("/api/users/" + own).Expect().Status(http.StatusOK).JSON().Object(),
			findByID(t, exp.GET("/api/users").WithQuery("ids", ids).
				Expect().Status(http.StatusOK).JSON().Array(), own),
			memberUser(t, exp.GET(team).WithQuery("expand", "members.user").
				Expect().Status(http.StatusOK).JSON().Object(), own),
		} {
			o.HasValue("email", "demo@example.com").HasValue("auths", []string{"auth0"}).NotContainsKey("subs")
		}
	})
}

func memberUser(t *testing.T, ws *httpexpect.Object, uid string) *httpexpect.Object {
	t.Helper()
	for _, v := range ws.Value("members").Array().Iter() {
		if m := v.Object(); m.Value("user_id").String().Raw() == uid {
			return m.Value("user").Object()
		}
	}
	t.Fatalf("member %s not in workspace %v", uid, ws.Raw())
	return nil
}

func findByID(t *testing.T, users *httpexpect.Array, id string) *httpexpect.Object {
	t.Helper()
	for _, v := range users.Iter() {
		if o := v.Object(); o.Value("id").String().Raw() == id {
			return o
		}
	}
	t.Fatalf("user %s not in response %v", id, users.Raw())
	return nil
}
