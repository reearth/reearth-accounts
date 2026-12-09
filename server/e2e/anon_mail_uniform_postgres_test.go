//go:build integration

package e2e

import (
	"context"
	"fmt"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/postgres"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/postgres/migration"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

func init() {
	anonMailBackends = append(anonMailBackends, repoBackend{name: "postgres", open: openPostgresBackend})
}

func openPostgresBackend(t *testing.T) func(*testing.T) *repo.Container {
	ctx := context.Background()
	c, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("test"), tcpostgres.WithUsername("test"), tcpostgres.WithPassword("test"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(ctx) })

	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	admin, err := pgxpool.New(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(admin.Close)

	var n atomic.Int64
	return func(t *testing.T) *repo.Container {
		name := fmt.Sprintf("case_%d", n.Add(1))
		_, err := admin.Exec(ctx, "CREATE DATABASE "+name)
		require.NoError(t, err)

		// migration.Migrate reconnects from the pool's DSN, so the case database
		// has to be in the DSN itself.
		u, err := url.Parse(dsn)
		require.NoError(t, err)
		u.Path = "/" + name
		pool, err := pgxpool.New(ctx, u.String())
		require.NoError(t, err)
		t.Cleanup(pool.Close)
		require.NoError(t, migration.Migrate(ctx, pool))

		r, err := postgres.New(ctx, pool, nil)
		require.NoError(t, err)
		return r
	}
}
