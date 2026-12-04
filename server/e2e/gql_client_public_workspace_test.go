package e2e

import (
	"context"
	"net/http"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/pkg/gqlclient"
	gqlworkspace "github.com/reearth/reearth-accounts/server/pkg/gqlclient/workspace"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/stretchr/testify/require"
)

func TestGQLClient_PublicWorkspaceWithoutToken(t *testing.T) {
	ctx := context.Background()
	repos := memory.New()
	require.NoError(t, seedPrivacy(ctx, repos))
	url := startServerURL(t, &app.Config{}, repos, nil, false)
	c := gqlclient.NewClient(url, 10, gqlclient.NewAccountsTransport(http.DefaultTransport, "dashboard-api"))

	want := &gqlworkspace.PublicWorkspace{
		ID:    privTargetTeamWS,
		Name:  "target team",
		Alias: "privacy-target-team",
		Members: []gqlworkspace.PublicWorkspaceMember{
			{Name: privTargetName, Alias: privTargetAlias, PhotoURL: "https://target.example.com/photo.png"},
		},
	}

	t.Run("by id", func(t *testing.T) {
		got, err := c.WorkspaceRepo.FindPublicByID(ctx, privTargetTeamWS.String())
		require.NoError(t, err)
		require.Equal(t, want, got)
	})

	t.Run("by alias", func(t *testing.T) {
		got, err := c.WorkspaceRepo.FindPublicByAlias(ctx, "privacy-target-team")
		require.NoError(t, err)
		require.Equal(t, want, got)
	})

	t.Run("not found", func(t *testing.T) {
		_, err := c.WorkspaceRepo.FindPublicByAlias(ctx, "no-such-workspace")
		require.True(t, gqlworkspace.ErrWorkspaceNotFound(err), "got %v", err)
		_, err = c.WorkspaceRepo.FindPublicByID(ctx, id.NewWorkspaceID().String())
		require.True(t, gqlworkspace.ErrWorkspaceNotFound(err), "got %v", err)
	})
}
