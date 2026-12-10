package e2e

import (
	"context"
	"slices"
	"testing"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	bulkUserA        = id.NewUserID()
	bulkUserB        = id.NewUserID()
	bulkIntegrationA = id.NewIntegrationID()
	bulkIntegrationB = id.NewIntegrationID()
	bulkWsByRole     = map[role.RoleType]id.WorkspaceID{
		role.RoleOwner:      id.NewWorkspaceID(),
		role.RoleMaintainer: id.NewWorkspaceID(),
		role.RoleReader:     id.NewWorkspaceID(),
	}
)

func seedBulkRemove(ctx context.Context, r *repo.Container) error {
	if err := seedServiceCallers(ctx, r); err != nil {
		return err
	}
	for uid, name := range map[id.UserID]string{bulkUserA: "bulk-a", bulkUserB: "bulk-b"} {
		u := user.New().ID(uid).Name(name).Email(name + "@e2e.com").MustBuild()
		if err := r.User.Save(ctx, u); err != nil {
			return err
		}
	}
	for acting, wid := range bulkWsByRole {
		ws := workspace.New().ID(wid).Name("ws-" + wid.String()).Alias("a-" + wid.String()).
			Members(map[workspace.UserID]workspace.Member{
				svcOwnerUID: {Role: role.RoleOwner, InvitedBy: svcOwnerUID},
				bulkUserA:   {Role: role.RoleWriter, InvitedBy: svcOwnerUID},
				bulkUserB:   {Role: role.RoleReader, InvitedBy: svcOwnerUID},
			}).
			Integrations(map[workspace.IntegrationID]workspace.Member{
				svcIntegration:   {Role: acting, InvitedBy: svcOwnerUID},
				bulkIntegrationA: {Role: role.RoleWriter, InvitedBy: svcOwnerUID},
				bulkIntegrationB: {Role: role.RoleReader, InvitedBy: svcOwnerUID},
			}).MustBuild()
		if err := r.Workspace.Save(ctx, ws); err != nil {
			return err
		}
	}
	return nil
}

const (
	bulkRemoveUsers        = `mutation($w: ID!, $ids: [ID!]!) { removeMultipleUsersFromWorkspace(input: {workspaceId: $w, userIds: $ids}) { workspace { id } } }`
	bulkRemoveIntegrations = `mutation($w: ID!, $ids: [ID!]!) { removeIntegrationsFromWorkspace(input: {workspaceId: $w, integrationIds: $ids}) { workspace { id } } }`
	bulkUsersOf            = `query($w: ID!) { findByID(id: $w) { members { ... on WorkspaceUserMember { userId } } } }`
)

func TestIntegrationClient_BulkRemoveOverGraphQL(t *testing.T) {
	e, idp := startServiceCallerServerWith(t, seedBulkRemove)
	actingAs := func(iid id.IntegrationID) map[string]string {
		return actingFor(idp.clientToken(t, "svc-flow"), "integration:"+iid.String())
	}
	client := actingAs(svcIntegration)
	owner := actingFor(idp.token(t, jwt.MapClaims{"sub": "auth0|svc-owner"}))

	users := []string{bulkUserA.String(), bulkUserB.String()}
	integrations := []string{bulkIntegrationA.String(), bulkIntegrationB.String()}
	kept := []string{svcOwnerUID.String(), svcIntegration.String()}
	everyone := slices.Concat(kept, users, integrations)

	// The workspace query lists user members only, so each integration is asked for its own workspaces.
	membersOf := func(r role.RoleType) []string {
		wid := bulkWsByRole[r].String()
		ids := []string{}
		ws := serviceGQL(e, owner, bulkUsersOf, map[string]any{"w": wid}).Value("data").Object().Value("findByID").Object()
		for _, m := range ws.Value("members").Array().Iter() {
			ids = append(ids, m.Object().Value("userId").String().Raw())
		}
		for _, iid := range []id.IntegrationID{svcIntegration, bulkIntegrationA, bulkIntegrationB} {
			if _, ok := gqlRoles(e, actingAs(iid))[wid]; ok {
				ids = append(ids, iid.String())
			}
		}
		return ids
	}
	remove := func(query string, r role.RoleType, ids []string) *httpexpect.Object {
		return serviceGQL(e, client, query, map[string]any{"w": bulkWsByRole[r].String(), "ids": ids})
	}
	denied := func(o *httpexpect.Object) {
		o.Value("errors").Array().Value(0).Object().Value("message").String().Contains("operation denied")
	}

	t.Run("an owner integration removes users and integrations", func(t *testing.T) {
		remove(bulkRemoveUsers, role.RoleOwner, users).NotContainsKey("errors")
		require.ElementsMatch(t, slices.Concat(kept, integrations), membersOf(role.RoleOwner))

		remove(bulkRemoveIntegrations, role.RoleOwner, integrations).NotContainsKey("errors")
		require.ElementsMatch(t, kept, membersOf(role.RoleOwner))
	})

	t.Run("a maintainer integration removes users but not integrations or an owner", func(t *testing.T) {
		denied(remove(bulkRemoveIntegrations, role.RoleMaintainer, integrations))
		denied(remove(bulkRemoveUsers, role.RoleMaintainer, []string{svcOwnerUID.String(), bulkUserA.String()}))
		require.ElementsMatch(t, everyone, membersOf(role.RoleMaintainer))

		remove(bulkRemoveUsers, role.RoleMaintainer, users).NotContainsKey("errors")
		require.ElementsMatch(t, slices.Concat(kept, integrations), membersOf(role.RoleMaintainer))
	})

	t.Run("a reader integration is refused by its role", func(t *testing.T) {
		denied(remove(bulkRemoveUsers, role.RoleReader, users))
		denied(remove(bulkRemoveIntegrations, role.RoleReader, integrations))
		assert.ElementsMatch(t, everyone, membersOf(role.RoleReader))
	})

	t.Run("a client without the integration subject is refused by the gate", func(t *testing.T) {
		anon := actingFor(idp.clientToken(t, "svc-anon"))
		vars := map[string]any{"w": bulkWsByRole[role.RoleReader].String(), "ids": users}
		refusedGQL(t, e, anon, bulkRemoveUsers, vars)
		refusedGQL(t, e, anon, bulkRemoveIntegrations, vars)
	})
}
