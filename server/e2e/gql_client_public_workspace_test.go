package e2e

import (
	"context"
	"net/http"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient"
	gqluser "github.com/reearth/reearth-accounts/server/pkg/gqlclient/user"
	gqlworkspace "github.com/reearth/reearth-accounts/server/pkg/gqlclient/workspace"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/stretchr/testify/require"
)

func TestGQLClient_PublicWorkspaceWithoutToken(t *testing.T) {
	ctx := context.Background()
	repos := memory.New()
	require.NoError(t, seedPublicView(ctx, repos))
	url := startServerURL(t, &app.Config{StorageIsLocal: true}, repos, nil, false)
	c := gqlclient.NewClient(url, 10, gqlclient.NewAccountsTransport(http.DefaultTransport, "dashboard-api"))

	want := &gqlworkspace.PublicWorkspace{
		ID:                   privTargetTeamWS,
		Name:                 "target team",
		Alias:                "privacy-target-team",
		MemberCount:          1,
		NonReaderMemberCount: 1,
		Members: []gqlworkspace.PublicWorkspaceMember{
			{ID: privTarget, Name: privTargetName, Alias: privTargetAlias},
		},
	}
	assertWant := func(t *testing.T, got *gqlworkspace.PublicWorkspace) {
		require.Len(t, got.Members, 1)
		assertSigned(t, got.Members[0].PhotoURL, "https://target.example.com/photo.png")
		got.Members[0].PhotoURL = ""
		require.Equal(t, want, got)
	}

	t.Run("by id", func(t *testing.T) {
		got, err := c.WorkspaceRepo.FindPublicByID(ctx, privTargetTeamWS.String())
		require.NoError(t, err)
		assertWant(t, got)
	})

	t.Run("by alias", func(t *testing.T) {
		got, err := c.WorkspaceRepo.FindPublicByAlias(ctx, "privacy-target-team")
		require.NoError(t, err)
		assertWant(t, got)
	})

	t.Run("profile and counts", func(t *testing.T) {
		got, err := c.WorkspaceRepo.FindPublicByID(ctx, pvWS.String())
		require.NoError(t, err)
		require.Equal(t, "pv description", got.Description)
		require.Equal(t, "https://pv.example.com", got.Website)
		assertSigned(t, got.PhotoURL, "workspaces/pv.webp")
		require.Equal(t, 3, got.MemberCount)
		require.Equal(t, 2, got.NonReaderMemberCount)
		require.Len(t, got.Members, 3)
	})

	t.Run("not found", func(t *testing.T) {
		_, err := c.WorkspaceRepo.FindPublicByAlias(ctx, "no-such-workspace")
		require.True(t, gqlworkspace.ErrWorkspaceNotFound(err), "got %v", err)
		_, err = c.WorkspaceRepo.FindPublicByID(ctx, id.NewWorkspaceID().String())
		require.True(t, gqlworkspace.ErrWorkspaceNotFound(err), "got %v", err)
	})
}

func TestGQLClient_PublicUsersWithoutToken(t *testing.T) {
	ctx := context.Background()
	repos := memory.New()
	require.NoError(t, seedPublicView(ctx, repos))
	url := startServerURL(t, &app.Config{}, repos, nil, false)
	c := gqlclient.NewClient(url, 10, gqlclient.NewAccountsTransport(http.DefaultTransport, "dashboard-api"))

	got, err := c.UserRepo.FindPublicByIDs(ctx, []string{pvWriter.String(), pvGone.String()})
	require.NoError(t, err)
	require.Equal(t, []gqluser.PublicUser{{ID: pvWriter, Name: "PV Writer", Alias: "pv-writer"}}, got)
}
