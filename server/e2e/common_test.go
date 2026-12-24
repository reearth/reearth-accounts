package e2e

import (
	"context"
	"net"
	"net/http"
	"testing"

	"github.com/cerbos/cerbos-sdk-go/cerbos"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/labstack/gommon/log"
	"github.com/reearth/reearth-accounts/server/internal/app"
	infraCerbos "github.com/reearth/reearth-accounts/server/internal/infrastructure/cerbos"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	gatewaymock "github.com/reearth/reearth-accounts/server/internal/usecase/gateway/mock"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearthx/mongox/mongotest"
	"go.uber.org/mock/gomock"
)

type Seeder func(ctx context.Context, r *repo.Container) error

func init() {
	mongotest.Env = "REEARTH_DB"
}

func StartServer(t *testing.T, cfg *app.Config, useMongo bool, seeder Seeder) (*httpexpect.Expect, *repo.Container) {
	e, r := StartServerAndRepos(t, cfg, useMongo, seeder)
	return e, r
}

func StartServerAndRepos(t *testing.T, cfg *app.Config, useMongo bool, seeder Seeder) (*httpexpect.Expect, *repo.Container) {
	ctx := context.Background()
	var repos *repo.Container

	if useMongo {
		db := mongorepo.Connect(t)(t)

		var err error
		repos, err = mongorepo.New(ctx, db, false, false, nil)
		if err != nil {
			log.Fatalf("Failed to init mongo: %+v\n", err)
		}
	} else {
		repos = memory.New()
	}

	if seeder != nil {
		if err := seeder(ctx, repos); err != nil {
			t.Fatalf("failed to seed the db: %s", err)
		}
	}

	return StartServerWithRepos(
		t,
		cfg,
		repos,
	), repos
}

type Mocks struct {
	Storage *gatewaymock.MockStorage
}

func NewMocks(ctrl *gomock.Controller) *Mocks {
	return &Mocks{
		Storage: gatewaymock.NewMockStorage(ctrl),
	}
}

func StartServerWithRepos(
	t *testing.T,
	cfg *app.Config,
	repos *repo.Container,
) *httpexpect.Expect {
	return StartServerWithGateways(t, cfg, repos, nil, true)
}

func StartServerNoDebug(t *testing.T, cfg *app.Config, useMongo bool, seeder Seeder) (*httpexpect.Expect, *repo.Container) {
	t.Helper()
	repos := seededRepos(t, useMongo, seeder)
	return StartServerWithGateways(t, cfg, repos, nil, false), repos
}

func seededRepos(t *testing.T, useMongo bool, seeder Seeder) *repo.Container {
	t.Helper()

	ctx := context.Background()
	var repos *repo.Container

	if useMongo {
		db := mongorepo.Connect(t)(t)
		var err error
		repos, err = mongorepo.New(ctx, db, false, false, nil)
		if err != nil {
			log.Fatalf("Failed to init mongo: %+v\n", err)
		}
	} else {
		repos = memory.New()
	}

	if seeder != nil {
		if err := seeder(ctx, repos); err != nil {
			t.Fatalf("failed to seed the db: %s", err)
		}
	}
	return repos
}

func StartServerWithAuthenticator(
	t *testing.T,
	cfg *app.Config,
	useMongo bool,
	seeder Seeder,
	authenticator gateway.Authenticator,
) (*httpexpect.Expect, *repo.Container) {
	t.Helper()

	ctx := context.Background()
	var repos *repo.Container

	if useMongo {
		db := mongorepo.Connect(t)(t)
		var err error
		repos, err = mongorepo.New(ctx, db, false, false, nil)
		if err != nil {
			log.Fatalf("Failed to init mongo: %+v\n", err)
		}
	} else {
		repos = memory.New()
	}

	if seeder != nil {
		if err := seeder(ctx, repos); err != nil {
			t.Fatalf("failed to seed the db: %s", err)
		}
	}

	return StartServerWithGateways(t, cfg, repos, &gateway.Container{
		Authenticators: map[gateway.Provider]gateway.Authenticator{gateway.ProviderAuth0: authenticator},
		Mail:           &mailprovider.Mock{},
		MailRenderer:   testMailRenderer,
	}, true), repos
}

func StartServerWithGateways(
	t *testing.T,
	cfg *app.Config,
	repos *repo.Container,
	gateways *gateway.Container,
	debug bool,
) *httpexpect.Expect {
	t.Helper()
	return httpexpect.Default(t, startServerURL(t, cfg, repos, gateways, debug))
}

func startServerURL(
	t *testing.T,
	cfg *app.Config,
	repos *repo.Container,
	gateways *gateway.Container,
	debug bool,
) string {
	t.Helper()

	if testing.Short() {
		t.SkipNow()
	}

	ctx := context.Background()
	if gateways == nil {
		gateways = &gateway.Container{
			Mail:         &mailprovider.Mock{},
			MailRenderer: testMailRenderer,
		}
	}

	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("server failed to listen: %v", err)
	}

	// Cerbos
	var cerbosAdapter gateway.CerbosGateway
	if cfg.CerbosHost != "" {
		cerbosClient, err := cerbos.New(cfg.CerbosHost, cerbos.WithPlaintext())
		if err != nil {
			log.Fatalf("Failed to create cerbos client: %v", err)
		}
		cerbosAdapter = infraCerbos.NewCerbosAdapter(cerbosClient)
	}

	srv := app.NewServer(ctx, &app.ServerConfig{
		Config:        cfg,
		Repos:         repos,
		Gateways:      gateways,
		Debug:         debug,
		CerbosAdapter: cerbosAdapter,
	})

	ch := make(chan error)
	go func() {
		if err := srv.Serve(l); err != http.ErrServerClosed {
			ch <- err
		}
		close(ch)
	}()
	t.Cleanup(func() {
		if err := srv.Shutdown(context.Background()); err != nil {
			t.Fatalf("server shutdown: %v", err)
		}

		if err := <-ch; err != nil {
			t.Fatalf("server serve: %v", err)
		}
	})
	return "http://" + l.Addr().String()
}

func StartServerWithGateway(
	t *testing.T,
	cfg *app.Config,
	repos *repo.Container,
	gw *gateway.Container,
) *httpexpect.Expect {
	return StartServerWithGateways(t, cfg, repos, gw, true)
}
