package e2e

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/proxy"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient"
	gqlworkspace "github.com/reearth/reearth-accounts/server/pkg/gqlclient/workspace"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/servicetoken"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startActingIntegrationClientServer(t *testing.T) (host string, transport http.RoundTripper) {
	t.Helper()
	clientKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	idp, _ := newTokenIdP(t, "svc-flow", &clientKey.PublicKey)

	jwks := idp.URL + "/jwks.json"
	cfg := &app.Config{Auth: app.AuthConfigs{{ISS: idp.URL + "/", AUD: []string{svcAudience}, JWKSURI: &jwks}}}
	callers, err := json.Marshal([]map[string]any{{"issuer": idp.URL + "/", "client_id": "svc-flow", "name": "flow-app", "act_as": []string{"integration"}}})
	require.NoError(t, err)
	require.NoError(t, cfg.ServiceCallers.Decode(string(callers)))
	host = startServerURL(t, cfg, seededMemoryRepos(t, seedIntegrationSelf), nil, false)

	src, err := servicetoken.New(servicetoken.Config{TokenURL: idp.URL + "/oauth/token", ClientID: "svc-flow", Audience: svcAudience, Key: clientKey})
	require.NoError(t, err)
	return host, &servicetoken.Transport{Source: src}
}

func actingAs(iid id.IntegrationID) context.Context {
	return servicetoken.WithActAs(context.Background(), servicetoken.IntegrationSubject(iid.String()))
}

var (
	selfRolesA = map[id.WorkspaceID]role.RoleType{
		svcWsOwned:           role.RoleOwner,
		svcWsWritable:        role.RoleWriter,
		selfWsReaderAWriterB: role.RoleReader,
	}
	selfRolesB = map[id.WorkspaceID]role.RoleType{
		selfWsReaderAWriterB: role.RoleWriter,
		selfWsOwnerBOnly:     role.RoleOwner,
	}
)

func TestGQLClient_ActingIntegration(t *testing.T) {
	host, transport := startActingIntegrationClientServer(t)
	repo := gqlclient.NewClient(host, 10, transport).WorkspaceRepo
	a, b := actingAs(svcIntegration), actingAs(selfOther)

	roles := func(t *testing.T, ctx context.Context) map[id.WorkspaceID]role.RoleType {
		t.Helper()
		ws, err := repo.ActingIntegrationWorkspaces(ctx)
		require.NoError(t, err)
		got := map[id.WorkspaceID]role.RoleType{}
		for _, w := range ws {
			assert.Equal(t, "ws-"+w.ID.String(), w.Name)
			assert.Equal(t, "a-"+w.ID.String(), w.Alias)
			got[w.ID] = w.Role
		}
		return got
	}

	t.Run("without a subject both calls fail", func(t *testing.T) {
		_, err := repo.ActingIntegrationWorkspaces(context.Background())
		require.Error(t, err)
		_, err = repo.LeaveAllWorkspaces(context.Background())
		require.Error(t, err)
	})

	t.Run("lists the acting integration's workspaces and roles", func(t *testing.T) {
		assert.Equal(t, selfRolesA, roles(t, a))
		assert.Equal(t, selfRolesB, roles(t, b))
		assert.Empty(t, roles(t, actingAs(svcLonely)))
	})

	t.Run("leaves only the acting integration's workspaces", func(t *testing.T) {
		res, err := repo.LeaveAllWorkspaces(a)
		require.NoError(t, err)
		assert.ElementsMatch(t, id.WorkspaceIDList{svcWsOwned, svcWsWritable, selfWsReaderAWriterB}, res.Removed)
		assert.Empty(t, res.Failed)
		assert.Empty(t, roles(t, a))
		assert.Equal(t, selfRolesB, roles(t, b))

		again, err := repo.LeaveAllWorkspaces(a)
		require.NoError(t, err)
		assert.Equal(t, gqlworkspace.LeaveAllWorkspacesResult{Removed: id.WorkspaceIDList{}, Failed: id.WorkspaceIDList{}}, again)
	})
}

func TestProxyWorkspace_ActingIntegration(t *testing.T) {
	host, transport := startActingIntegrationClientServer(t)
	ws := proxy.NewWorkspace(host+"/api/graphql", &http.Client{Transport: transport})
	a, b := actingAs(svcIntegration), actingAs(selfOther)

	roles := func(t *testing.T, ctx context.Context) map[id.WorkspaceID]role.RoleType {
		t.Helper()
		ms, err := ws.ActingIntegrationMemberships(ctx, nil)
		require.NoError(t, err)
		got := map[id.WorkspaceID]role.RoleType{}
		for _, m := range ms {
			assert.Equal(t, "ws-"+m.Workspace.ID().String(), m.Workspace.Name())
			got[m.Workspace.ID()] = m.Role
		}
		return got
	}

	t.Run("lists the acting integration's workspaces and roles", func(t *testing.T) {
		assert.Equal(t, selfRolesA, roles(t, a))
		assert.Equal(t, selfRolesB, roles(t, b))
	})

	t.Run("leaves only the acting integration's workspaces", func(t *testing.T) {
		res, err := ws.LeaveAllAsIntegration(a, nil)
		require.NoError(t, err)
		assert.ElementsMatch(t, id.WorkspaceIDList{svcWsOwned, svcWsWritable, selfWsReaderAWriterB}, res.Removed)
		assert.Empty(t, res.Failed)
		assert.Empty(t, roles(t, a))
		assert.Equal(t, selfRolesB, roles(t, b))
	})
}
