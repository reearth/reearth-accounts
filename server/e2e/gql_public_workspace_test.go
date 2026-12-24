package e2e

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/reearth/reearth-accounts/server/internal/adapter/gql"
	"github.com/reearth/reearth-accounts/server/internal/adapter/ratelimit"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const publicWorkspaceFields = `{ id name alias personal description website photoURL memberCount nonReaderMemberCount members { id name alias photoURL } }`

var (
	pvWS          = id.NewWorkspaceID()
	pvWriter      = id.NewUserID()
	pvGone        = id.NewUserID()
	pvIntegration = id.NewIntegrationID()
)

const pvWriterEmail = "pv-writer@example.com"

// seedPublicView adds a workspace with an owner, a writer, a reader, a member
// whose user is gone, and an integration, on top of seedPrivacy.
func seedPublicView(ctx context.Context, r *repo.Container) error {
	if err := seedPrivacy(ctx, r); err != nil {
		return err
	}
	writer := user.New().ID(pvWriter).Name("PV Writer").Alias("pv-writer").Email(pvWriterEmail).
		Workspace(id.NewWorkspaceID()).MustBuild()
	if err := r.User.Save(ctx, writer); err != nil {
		return err
	}
	return r.Workspace.Save(ctx, workspace.New().ID(pvWS).Name("public view").Alias("public-view").
		Metadata(workspace.MetadataFrom("pv description", "https://pv.example.com", "pv location", "pv-billing@example.com", "workspaces/pv.webp")).
		Members(map[id.UserID]workspace.Member{
			privTarget:   {Role: role.RoleOwner, InvitedBy: privTarget},
			pvWriter:     {Role: role.RoleWriter, InvitedBy: privTarget},
			privStranger: {Role: role.RoleReader, InvitedBy: privTarget},
			pvGone:       {Role: role.RoleMaintainer, InvitedBy: privTarget},
		}).
		Integrations(map[id.IntegrationID]workspace.Member{
			pvIntegration: {Role: role.RoleWriter, InvitedBy: privTarget},
		}).MustBuild())
}

func anonGQL(e *httpexpect.Expect, query string, vars map[string]any) *httpexpect.Response {
	return e.POST("/api/graphql").WithJSON(GraphQLRequest{Query: query, Variables: vars}).Expect()
}

// No role, email, billing email, location, host or integration may reach an
// anonymous caller. These strings stand for all of them in the seed data.
func assertNoPrivateData(t *testing.T, raw string) {
	t.Helper()
	for _, s := range []string{privTargetEmail, pvWriterEmail, "stranger@example.com", "pv-billing@example.com", "pv location",
		pvIntegration.String(), pvGone.String(), `"owner"`, `"writer"`, `"reader"`, `"maintainer"`} {
		assert.NotContains(t, raw, s)
	}
}

// ADR-0003 decision 2: the public view works without a token and carries no
// email, role or integration.
func TestPublicWorkspace_Anonymous(t *testing.T) {
	e, _ := StartServerNoDebug(t, &app.Config{StorageIsLocal: true}, false, seedPublicView)

	for name, arg := range map[string]string{
		"by id":    `id: "` + privTargetTeamWS.String() + `"`,
		"by alias": `alias: "privacy-target-team"`,
	} {
		t.Run(name, func(t *testing.T) {
			res := anonGQL(e, `{ publicWorkspace(`+arg+`) `+publicWorkspaceFields+` }`, nil).Status(http.StatusOK)
			raw := res.Body().Raw()
			ws := res.JSON().Object().Value("data").Object().Value("publicWorkspace").Object()
			photo := ws.Path("$.members[0].photoURL").String().Raw()
			assertSigned(t, photo, "https://target.example.com/photo.png")
			ws.IsEqual(map[string]any{
				"id":                   privTargetTeamWS.String(),
				"name":                 "target team",
				"alias":                "privacy-target-team",
				"personal":             false,
				"description":          "",
				"website":              "",
				"photoURL":             "",
				"memberCount":          1,
				"nonReaderMemberCount": 1,
				"members": []any{map[string]any{
					"id":       privTarget.String(),
					"name":     privTargetName,
					"alias":    privTargetAlias,
					"photoURL": photo,
				}},
			})
			assert.NotContains(t, raw, privTargetEmail)
		})
	}

	t.Run("profile, counts and members of a mixed workspace", func(t *testing.T) {
		res := anonGQL(e, `{ publicWorkspace(alias: "public-view") `+publicWorkspaceFields+` }`, nil).Status(http.StatusOK)
		raw := res.Body().Raw()
		assertNoPrivateData(t, raw)
		ws := res.JSON().Object().Value("data").Object().Value("publicWorkspace").Object()
		ws.Value("description").String().IsEqual("pv description")
		ws.Value("website").String().IsEqual("https://pv.example.com")
		ws.Value("personal").Boolean().IsFalse()
		assertSigned(t, ws.Value("photoURL").String().Raw(), "workspaces/pv.webp")
		ws.Value("memberCount").Number().IsEqual(3)
		ws.Value("nonReaderMemberCount").Number().IsEqual(2)
		var ids []string
		for _, m := range ws.Value("members").Array().Iter() {
			ids = append(ids, m.Object().Value("id").String().Raw())
		}
		assert.ElementsMatch(t, []string{privTarget.String(), pvWriter.String(), privStranger.String()}, ids)
	})

	t.Run("personal workspace", func(t *testing.T) {
		anonGQL(e, `{ publicWorkspace(alias: "privacy-target-ws") { personal } }`, nil).Status(http.StatusOK).
			JSON().Object().Value("data").Object().Value("publicWorkspace").Object().
			Value("personal").Boolean().IsTrue()
	})

	t.Run("the member type has no email, role or user to ask for", func(t *testing.T) {
		for _, field := range []string{"email", "role", "userId", "user", "host"} {
			anonGQL(e, `{ publicWorkspace(alias: "privacy-target-team") { members { `+field+` } } }`, nil).
				Status(http.StatusUnprocessableEntity)
		}
	})

	t.Run("unknown workspace is null", func(t *testing.T) {
		anonGQL(e, `{ publicWorkspace(alias: "no-such-workspace") { id } }`, nil).Status(http.StatusOK).
			JSON().Object().Value("data").Object().Value("publicWorkspace").IsNull()
	})

	t.Run("needs exactly one of id or alias", func(t *testing.T) {
		for _, args := range []string{"", `(id: "` + privTargetWS.String() + `", alias: "privacy-target-ws")`} {
			anonGQL(e, `{ publicWorkspace`+args+` { id } }`, nil).Status(http.StatusOK).
				JSON().Object().Value("errors").Array().Value(0).Object().
				Value("message").String().Contains("exactly one of id or alias")
		}
	})
}

// A caller that moves from findByID to the public view sees the same member
// count, and the same count of members who are not readers.
func TestPublicWorkspace_CountsMatchTheFullQuery(t *testing.T) {
	e, _ := StartServer(t, &app.Config{StorageIsLocal: true}, false, seedPublicView)

	full := postGQL(t, e, &privTarget, `{ findByID(id: "`+pvWS.String()+`") { members { ... on WorkspaceUserMember { role } } } }`).
		Value("findByID").Object().Value("members").Array()
	nonReaders := 0
	for _, m := range full.Iter() {
		if m.Object().Value("role").String().Raw() != "reader" {
			nonReaders++
		}
	}

	pub := anonGQL(e, `{ publicWorkspace(id: "`+pvWS.String()+`") { memberCount nonReaderMemberCount } }`, nil).
		Status(http.StatusOK).JSON().Object().Value("data").Object().Value("publicWorkspace").Object()
	pub.Value("memberCount").Number().IsEqual(len(full.Iter()))
	pub.Value("nonReaderMemberCount").Number().IsEqual(nonReaders)
}

func TestPublicUsers_Anonymous(t *testing.T) {
	e, _ := StartServerNoDebug(t, &app.Config{StorageIsLocal: true}, false, seedPublicView)

	t.Run("profiles of known users, unknown IDs left out", func(t *testing.T) {
		res := anonGQL(e, `query($ids: [ID!]!) { publicUsers(ids: $ids) { id name alias } }`,
			map[string]any{"ids": []string{privTarget.String(), pvWriter.String(), pvGone.String()}}).Status(http.StatusOK)
		assertNoPrivateData(t, res.Body().Raw())
		users := res.JSON().Object().Value("data").Object().Value("publicUsers").Array()
		users.Length().IsEqual(2)
		users.ContainsAll(
			map[string]any{"id": privTarget.String(), "name": privTargetName, "alias": privTargetAlias},
			map[string]any{"id": pvWriter.String(), "name": "PV Writer", "alias": "pv-writer"},
		)
	})

	t.Run("the type has no email, workspace, auths or metadata to ask for", func(t *testing.T) {
		for _, field := range []string{"email", "workspace", "auths", "metadata", "host"} {
			anonGQL(e, `{ publicUsers(ids: ["`+privTarget.String()+`"]) { `+field+` } }`, nil).
				Status(http.StatusUnprocessableEntity)
		}
	})

	t.Run("more than 100 IDs is refused", func(t *testing.T) {
		ids := make([]string, 101)
		for i := range ids {
			ids[i] = id.NewUserID().String()
		}
		res := anonGQL(e, `query($ids: [ID!]!) { publicUsers(ids: $ids) { id } }`, map[string]any{"ids": ids}).
			Status(http.StatusOK).JSON().Object()
		res.Value("errors").Array().Value(0).Object().Value("message").String().Contains("at most 100")
		res.Value("data").IsNull()

		anonGQL(e, `query($ids: [ID!]!) { publicUsers(ids: $ids) { id } }`, map[string]any{"ids": ids[:100]}).
			Status(http.StatusOK).JSON().Object().NotContainsKey("errors")
	})
}

func TestPublicUsers_CountsAsAUserLookup(t *testing.T) {
	e, _ := StartServer(t, &app.Config{
		StorageIsLocal:  true,
		UserLookupLimit: ratelimit.Config{Enforce: true, PerMinute: 1, Burst: 2},
	}, false, seedPublicView)
	q := fmt.Sprintf(`{ publicUsers(ids: ["%s"]) { id } }`, privTarget)

	anonGQL(e, q, nil).Status(http.StatusOK)
	anonGQL(e, q, nil).Status(http.StatusOK)
	anonGQL(e, q, nil).Status(http.StatusTooManyRequests)

	e, _ = StartServer(t, &app.Config{
		UserLookupLimit: ratelimit.Config{Enforce: true, PerMinute: 1, Burst: 2},
	}, false, seedPublicView)
	anonGQL(e, `{ a: publicUsers(ids: []) { id } b: publicUsers(ids: []) { id } c: publicUsers(ids: []) { id } }`, nil).
		Status(http.StatusTooManyRequests)
}

func TestWorkspaceReads_CountAsUserLookups(t *testing.T) {
	cfg := &app.Config{UserLookupLimit: ratelimit.Config{Enforce: true, PerMinute: 1, Burst: 2}}
	signedIn := map[string]string{"Authorization": "Bearer test", "X-Reearth-Debug-User": privTarget.String()}
	for name, tc := range map[string]struct {
		headers map[string]string
		field   string
	}{
		"publicWorkspace without a token": {nil, `publicWorkspace(alias: "public-view") { id }`},
		"findByID as a user":              {signedIn, `findByID(id: "` + pvWS.String() + `") { id }`},
		"findByIDs as a user":             {signedIn, `findByIDs(ids: ["` + pvWS.String() + `"]) { id }`},
		"findByAlias as a user":           {signedIn, `findByAlias(alias: "public-view") { id }`},
	} {
		t.Run(name, func(t *testing.T) {
			post := func(e *httpexpect.Expect, query string) *httpexpect.Response {
				return e.POST("/api/graphql").WithHeaders(tc.headers).WithJSON(GraphQLRequest{Query: query}).Expect()
			}
			e, _ := StartServer(t, cfg, false, seedPublicView)
			q := "{ " + tc.field + " }"
			for range 2 {
				post(e, q).Status(http.StatusOK).Body().Contains(pvWS.String()).NotContains(`"errors"`)
			}
			post(e, q).Status(http.StatusTooManyRequests)

			e, _ = StartServer(t, cfg, false, seedPublicView)
			post(e, "{ a: "+tc.field+" b: "+tc.field+" c: "+tc.field+" }").Status(http.StatusTooManyRequests)
		})
	}
}

// Every field of the public types reaches anonymous callers. A field added to
// one of them fails this test until it is reviewed and listed here.
func TestPublicTypes_FieldsAreReviewed(t *testing.T) {
	s := gql.NewExecutableSchema(gql.Config{}).Schema()
	want := map[string][]string{
		"PublicWorkspace":       {"id", "name", "alias", "personal", "description", "website", "photoURL", "memberCount", "nonReaderMemberCount", "members"},
		"PublicWorkspaceMember": {"id", "name", "alias", "photoURL"},
		"PublicUser":            {"id", "name", "alias", "photoURL"},
	}
	for typ, fields := range want {
		def := s.Types[typ]
		require.NotNil(t, def, typ)
		var got []string
		for _, f := range def.Fields {
			if !strings.HasPrefix(f.Name, "__") {
				got = append(got, f.Name)
			}
		}
		assert.ElementsMatch(t, fields, got, typ)
	}
}
