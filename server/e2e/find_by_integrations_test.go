package e2e

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	httpexpect "github.com/gavv/httpexpect/v2"
	oldgqlclient "github.com/reearth/reearth-accounts/server/e2e/compat/oldclient/gqlclient"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fixtures for findByIntegrations. The viewer can read fbiWsMine and
// fbiWsShared. fbiWsForeign has the integration but not the viewer, and
// fbiWsDeleted is soft-deleted.
var (
	fbiViewer    = id.NewUserID()
	fbiOther     = id.NewUserID()
	fbiInt1      = id.NewIntegrationID()
	fbiInt2      = id.NewIntegrationID()
	fbiWsMine    = id.NewWorkspaceID()
	fbiWsShared  = id.NewWorkspaceID()
	fbiWsForeign = id.NewWorkspaceID()
	fbiWsDeleted = id.NewWorkspaceID()
)

func seedFindByIntegrations(ctx context.Context, r *repo.Container) error {
	for _, u := range []*user.User{
		user.New().ID(fbiViewer).Name(app.FIXED_MOCK_USERNAME).Email("fbi-viewer@e2e.com").Workspace(id.NewWorkspaceID()).MustBuild(),
		user.New().ID(fbiOther).Name("fbi-other").Email("fbi-other@e2e.com").Workspace(id.NewWorkspaceID()).MustBuild(),
	} {
		if err := r.User.Save(ctx, u); err != nil {
			return err
		}
	}
	ws := []*workspace.Workspace{
		workspace.New().ID(fbiWsMine).Name("mine").
			Members(map[id.UserID]workspace.Member{fbiViewer: {Role: role.RoleOwner, InvitedBy: fbiViewer}}).
			Integrations(map[id.IntegrationID]workspace.Member{
				fbiInt1: {Role: role.RoleWriter, InvitedBy: fbiViewer},
				fbiInt2: {Role: role.RoleReader, InvitedBy: fbiViewer, Disabled: true},
			}).MustBuild(),
		workspace.New().ID(fbiWsShared).Name("shared").
			Members(map[id.UserID]workspace.Member{
				fbiViewer: {Role: role.RoleReader, InvitedBy: fbiOther},
				fbiOther:  {Role: role.RoleOwner, InvitedBy: fbiOther},
			}).
			Integrations(map[id.IntegrationID]workspace.Member{fbiInt1: {Role: role.RoleMaintainer, InvitedBy: fbiOther}}).
			MustBuild(),
		workspace.New().ID(fbiWsForeign).Name("foreign").
			Members(map[id.UserID]workspace.Member{fbiOther: {Role: role.RoleOwner, InvitedBy: fbiOther}}).
			Integrations(map[id.IntegrationID]workspace.Member{fbiInt1: {Role: role.RoleReader, InvitedBy: fbiOther}}).
			MustBuild(),
		workspace.New().ID(fbiWsDeleted).Name("deleted").DeletedAt(lo.ToPtr(time.Now())).
			Members(map[id.UserID]workspace.Member{fbiViewer: {Role: role.RoleOwner, InvitedBy: fbiViewer}}).
			Integrations(map[id.IntegrationID]workspace.Member{fbiInt1: {Role: role.RoleReader, InvitedBy: fbiViewer}}).
			MustBuild(),
	}
	for _, w := range ws {
		if err := r.Workspace.Save(ctx, w); err != nil {
			return err
		}
	}
	return nil
}

// REST ignores X-Reearth-Debug-User, and under mock auth resolves the user
// named app.FIXED_MOCK_USERNAME, which is fbiViewer. So the REST tests run
// with Mock_Auth.

// fbiSorted orders integration members by integrationId, as the API returns them.
func fbiSorted(members ...map[string]any) []any {
	slices.SortFunc(members, func(a, b map[string]any) int {
		return strings.Compare(a["integrationId"].(string), b["integrationId"].(string))
	})
	out := make([]any, len(members))
	for i, m := range members {
		out[i] = m
	}
	return out
}

func fbiGQL(e *httpexpect.Expect, viewer *id.UserID, query string, vars map[string]any) *httpexpect.Object {
	req := e.POST("/api/graphql").WithJSON(GraphQLRequest{Query: query, Variables: vars})
	if viewer != nil {
		req = req.WithHeader("Authorization", "Bearer test").WithHeader("X-Reearth-Debug-User", viewer.String())
	}
	return req.Expect().Status(http.StatusOK).JSON().Object()
}

func fbiREST(e *httpexpect.Expect, ids ...id.IntegrationID) *httpexpect.Response {
	strs := make([]string, len(ids))
	for i, v := range ids {
		strs[i] = v.String()
	}
	return e.GET("/api/workspaces").WithQuery("integration_ids", strings.Join(strs, ",")).Expect()
}

const fbiQuery = `query($ids: [ID!]!) {
	findByIntegrations(integrationIds: $ids) {
		id
		members { __typename ... on WorkspaceUserMember { userId role } }
		integrationMembers { integrationId role active invitedById invitedBy { id name } }
	}
}`

func TestFindByIntegrations_GraphQL(t *testing.T) {
	e, _ := StartServer(t, &app.Config{StorageIsLocal: true}, false, seedFindByIntegrations)

	t.Run("returns readable, active workspaces with integration members", func(t *testing.T) {
		arr := fbiGQL(e, &fbiViewer, fbiQuery, map[string]any{"ids": []string{fbiInt1.String(), fbiInt2.String()}}).
			Value("data").Object().Value("findByIntegrations").Array()
		require.ElementsMatch(t, []string{fbiWsMine.String(), fbiWsShared.String()}, idsOf(arr))

		for _, v := range arr.Iter() {
			ws := v.Object()
			if ws.Value("id").String().Raw() != fbiWsMine.String() {
				continue
			}
			// Sorted by integration ID.
			assert.Equal(t, fbiSorted(
				map[string]any{
					"integrationId": fbiInt1.String(), "role": "writer", "active": true,
					"invitedById": fbiViewer.String(),
					"invitedBy":   map[string]any{"id": fbiViewer.String(), "name": app.FIXED_MOCK_USERNAME},
				},
				map[string]any{
					"integrationId": fbiInt2.String(), "role": "reader", "active": false,
					"invitedById": fbiViewer.String(),
					"invitedBy":   map[string]any{"id": fbiViewer.String(), "name": app.FIXED_MOCK_USERNAME},
				},
			), ws.Value("integrationMembers").Array().Raw())
			// members keeps returning user members only (ADR-0001 decision 6.2),
			// so pkg/gqlclient keeps parsing it.
			assert.Equal(t, []any{
				map[string]any{"__typename": "WorkspaceUserMember", "userId": fbiViewer.String(), "role": "owner"},
			}, ws.Value("members").Array().Raw())
		}
	})

	t.Run("a user who reads none of the workspaces gets an empty list", func(t *testing.T) {
		stranger := fbiOther
		arr := fbiGQL(e, &stranger, fbiQuery, map[string]any{"ids": []string{fbiInt2.String()}}).
			Value("data").Object().Value("findByIntegrations").Array()
		arr.IsEmpty()
	})

	t.Run("too many ids is an error", func(t *testing.T) {
		ids := make([]string, 101)
		for i := range ids {
			ids[i] = id.NewIntegrationID().String()
		}
		fbiGQL(e, &fbiViewer, fbiQuery, map[string]any{"ids": ids}).Value("errors").Array().
			Value(0).Object().Value("message").String().Contains("too many integration ids")
	})

	t.Run("repeated ids count once toward the limit", func(t *testing.T) {
		ids := make([]string, 101)
		for i := range ids {
			ids[i] = fbiInt1.String()
		}
		arr := fbiGQL(e, &fbiViewer, fbiQuery, map[string]any{"ids": ids}).
			Value("data").Object().Value("findByIntegrations").Array()
		assert.ElementsMatch(t, []string{fbiWsMine.String(), fbiWsShared.String()}, idsOf(arr))
	})

	t.Run("an invalid id is an error", func(t *testing.T) {
		fbiGQL(e, &fbiViewer, fbiQuery, map[string]any{"ids": []string{"not-an-id"}}).Value("errors").Array().NotEmpty()
	})

	t.Run("integrationMembers is empty for an anonymous caller", func(t *testing.T) {
		const q = `query($id: ID!) { findByID(id: $id) { id integrationMembers { integrationId } } }`
		fbiGQL(e, nil, q, map[string]any{"id": fbiWsMine.String()}).
			Value("data").Object().Value("findByID").Object().
			Value("integrationMembers").Array().IsEmpty()
	})

	t.Run("integrationMembers is on every workspace a signed-in caller reads", func(t *testing.T) {
		// A query of only @public fields skips auth, so add me to sign in.
		const q = `query($id: ID!) { me { id } findByID(id: $id) { integrationMembers { integrationId } } }`
		fbiGQL(e, &fbiViewer, q, map[string]any{"id": fbiWsShared.String()}).
			Value("data").Object().Value("findByID").Object().
			Value("integrationMembers").Array().IsEqual([]any{map[string]any{"integrationId": fbiInt1.String()}})
	})

	t.Run("a signed-in caller sees no integration members of a workspace it cannot read", func(t *testing.T) {
		const q = `query($id: ID!) { me { id } findByID(id: $id) { id integrationMembers { integrationId } } }`
		ws := fbiGQL(e, &fbiViewer, q, map[string]any{"id": fbiWsForeign.String()}).
			Value("data").Object().Value("findByID").Object()
		ws.Value("id").IsEqual(fbiWsForeign.String())
		ws.Value("integrationMembers").Array().IsEmpty()
	})
}

func TestFindByIntegrations_REST(t *testing.T) {
	e, _ := StartServer(t, &app.Config{StorageIsLocal: true, Mock_Auth: true}, false, seedFindByIntegrations)

	t.Run("returns readable, active workspaces with integration members", func(t *testing.T) {
		arr := fbiREST(e, fbiInt1, fbiInt2).Status(http.StatusOK).JSON().Array()
		require.ElementsMatch(t, []string{fbiWsMine.String(), fbiWsShared.String()}, idsOf(arr))

		for _, v := range arr.Iter() {
			ws := v.Object()
			if ws.Value("id").String().Raw() != fbiWsMine.String() {
				continue
			}
			assert.ElementsMatch(t, []map[string]any{
				{"user_id": fbiViewer.String(), "role": "owner"},
				{"integration_id": fbiInt1.String(), "role": "writer", "active": true, "invited_by_id": fbiViewer.String()},
				{"integration_id": fbiInt2.String(), "role": "reader", "active": false, "invited_by_id": fbiViewer.String()},
			}, membersOf(ws.Value("members").Array().Raw()))
		}
	})

	t.Run("integration members are sorted by ID", func(t *testing.T) {
		members := e.GET("/api/workspaces/" + fbiWsMine.String()).Expect().Status(http.StatusOK).
			JSON().Object().Value("members").Array()
		var got []any
		for _, m := range members.Iter() {
			if iid, ok := m.Object().Raw()["integration_id"]; ok {
				got = append(got, map[string]any{"integrationId": iid})
			}
		}
		assert.Equal(t, fbiSorted(
			map[string]any{"integrationId": fbiInt1.String()},
			map[string]any{"integrationId": fbiInt2.String()},
		), got)
	})

	t.Run("a caller sees no integration members of a workspace it cannot read", func(t *testing.T) {
		ws := e.GET("/api/workspaces/" + fbiWsForeign.String()).Expect().Status(http.StatusOK).JSON().Object()
		ws.Value("id").IsEqual(fbiWsForeign.String())
		for _, m := range ws.Value("members").Array().Iter() {
			m.Object().NotContainsKey("integration_id")
		}
	})

	t.Run("paging is refused", func(t *testing.T) {
		for _, param := range []string{"page", "page_size"} {
			e.GET("/api/workspaces").WithQuery("integration_ids", fbiInt1.String()).WithQuery(param, 1).
				Expect().Status(http.StatusBadRequest).
				JSON().Object().Value("description").String().IsEqual("page and page_size are not supported with integration_ids")
		}
	})

	t.Run("matches GraphQL for the same caller", func(t *testing.T) {
		rest := idsOf(fbiREST(e, fbiInt1).Status(http.StatusOK).JSON().Array())
		gql := idsOf(fbiGQL(e, &fbiViewer, `query($ids: [ID!]!) { findByIntegrations(integrationIds: $ids) { id } }`,
			map[string]any{"ids": []string{fbiInt1.String()}}).Value("data").Object().Value("findByIntegrations").Array())
		assert.ElementsMatch(t, gql, rest)
	})

	t.Run("too many ids is 400", func(t *testing.T) {
		ids := make([]id.IntegrationID, 101)
		for i := range ids {
			ids[i] = id.NewIntegrationID()
		}
		fbiREST(e, ids...).Status(http.StatusBadRequest).
			JSON().Object().Value("description").String().Contains("too many integration ids")
	})

	t.Run("an invalid id is 400", func(t *testing.T) {
		e.GET("/api/workspaces").WithQuery("integration_ids", "not-an-id").
			Expect().Status(http.StatusBadRequest).
			JSON().Object().Value("description").String().IsEqual("invalid integration_ids")
	})

	t.Run("cannot be combined with another selector", func(t *testing.T) {
		e.GET("/api/workspaces").WithQuery("integration_ids", fbiInt1.String()).WithQuery("user_id", fbiViewer.String()).
			Expect().Status(http.StatusBadRequest).
			JSON().Object().Value("description").String().IsEqual("exactly one of ids, name, alias, user_id, integration_ids is required")
	})

	t.Run("anonymous is 401", func(t *testing.T) {
		e, _ := StartServer(t, &app.Config{StorageIsLocal: true}, false, seedFindByIntegrations)
		e.GET("/api/workspaces").WithQuery("integration_ids", fbiInt1.String()).
			Expect().Status(http.StatusUnauthorized)
	})
}

// pkg/gqlclient reads every Workspace.members entry as a user member. Workspaces
// with integrations must keep parsing in the current and the oldest client, so
// integration members stay out of members.
func TestGQLClients_ReadWorkspacesWithIntegrations(t *testing.T) {
	ctx := context.Background()
	repos := memory.New()
	require.NoError(t, seedFindByIntegrations(ctx, repos))
	url := startServerURL(t, &app.Config{}, repos, nil, true)
	tr := debugUserTransport{fbiViewer.String()}

	t.Run("current", func(t *testing.T) {
		c := gqlclient.NewClient(url, 10, gqlclient.NewAccountsTransport(tr, "compat-test"))
		w, err := c.WorkspaceRepo.FindByID(ctx, fbiWsMine.String())
		require.NoError(t, err)
		assert.Equal(t, []id.UserID{fbiViewer}, lo.Keys(w.Members().Users()))
		ws, err := c.WorkspaceRepo.FindByUser(ctx, fbiViewer.String())
		require.NoError(t, err)
		assert.Contains(t, ws.IDs(), fbiWsMine)
		assert.Contains(t, ws.IDs(), fbiWsShared)
	})

	t.Run("oldest", func(t *testing.T) {
		c := oldgqlclient.NewClient(url, 10, oldgqlclient.NewAccountsTransport(tr, "compat-test"))
		_, err := c.WorkspaceRepo.FindByID(ctx, fbiWsMine.String())
		require.NoError(t, err)
		ws, err := c.WorkspaceRepo.FindByUser(ctx, fbiViewer.String())
		require.NoError(t, err)
		assert.GreaterOrEqual(t, len(ws), 2)
	})
}
