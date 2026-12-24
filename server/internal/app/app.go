package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/pprof"

	"github.com/99designs/gqlgen/graphql/playground"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	adapterhttp "github.com/reearth/reearth-accounts/server/internal/adapter/http"
	"github.com/reearth/reearth-accounts/server/internal/adapter/http/handlers"
	"github.com/reearth/reearth-accounts/server/internal/adapter/ratelimit"
	scimadapter "github.com/reearth/reearth-accounts/server/internal/adapter/scim"
	"github.com/reearth/reearth-accounts/server/internal/app/clientip"
	otelapp "github.com/reearth/reearth-accounts/server/internal/app/otel"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interactor"
	"github.com/reearth/reearth-accounts/server/internal/usecase/maintenance"
	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/legal"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/appx"
	"github.com/reearth/reearthx/log"
	"github.com/reearth/reearthx/rerror"
)

func initEcho(ctx context.Context, cfg *ServerConfig, runner *maintenance.Runner) *echo.Echo {
	if cfg.Config == nil {
		applog.Fatal(ctx, "ServerConfig.Config is nil")
	}

	e := echo.New()
	e.Debug = cfg.Debug
	e.HideBanner = true
	e.HidePort = true
	e.Server.IdleTimeout = cfg.Config.ServerIdleTimeout
	e.Server.ReadHeaderTimeout = cfg.Config.ServerReadHeaderTimeout
	e.Server.ReadTimeout = cfg.Config.ServerReadTimeout
	e.IPExtractor = clientip.Extractor(cfg.Config.TrustedProxyPrefixes)

	logger := log.NewEcho()
	e.Logger = logger
	if cfg.Config.OtelEnabled {
		applog.Info(ctx, "OpenTelemetry tracing enabled", applog.Service(string(otelapp.OtelAccountsServiceName)))
		e.Use(otelapp.Middleware(string(otelapp.OtelAccountsServiceName)))
	} else {
		applog.Info(ctx, "OpenTelemetry tracing disabled", applog.Service(string(otelapp.OtelAccountsServiceName)))
	}
	e.Use(RequestLogger())

	if w := cfg.Config.MFARecoveryMaxAuthAge; w > 0 {
		applog.Info(ctx, "MFA recovery step-up window", applog.Window(w))
	} else {
		applog.Info(ctx, "MFA recovery step-up window: off")
	}

	origins := allowedOrigins(cfg)
	if len(origins) > 0 {
		e.Use(
			middleware.CORSWithConfig(middleware.CORSConfig{
				AllowOrigins: origins,
			}),
		)
	}

	if e.Debug {
		// enable pprof
		pprofGroup := e.Group("/debug/pprof")
		pprofGroup.Any("/cmdline", echo.WrapHandler(http.HandlerFunc(pprof.Cmdline)))
		pprofGroup.Any("/profile", echo.WrapHandler(http.HandlerFunc(pprof.Profile)))
		pprofGroup.Any("/symbol", echo.WrapHandler(http.HandlerFunc(pprof.Symbol)))
		pprofGroup.Any("/trace", echo.WrapHandler(http.HandlerFunc(pprof.Trace)))
		pprofGroup.Any("/*", echo.WrapHandler(http.HandlerFunc(pprof.Index)))
	}

	e.HTTPErrorHandler = func(err error, c echo.Context) {
		if c.Response().Committed {
			return
		}

		code, msg := errorMessage(err, func(internal error) {
			applog.Error(c.Request().Context(), "echo internal error", applog.Err(internal))
		})
		if err := c.JSON(code, map[string]string{
			"error": msg,
		}); err != nil {
			e.DefaultHTTPErrorHandler(err, c)
		}
	}

	// GraphQL Playground without auth
	if cfg.Debug || cfg.Config.Dev {
		e.GET("/graphql", echo.WrapHandler(
			playground.Handler("reearth-cloud", "/api/graphql"),
		))
		applog.Info(ctx, "gql: GraphQL Playground is available")
	}

	allowedISS := make([]string, 0)
	for _, a := range cfg.Config.Auths() {
		if a.ISS != "" {
			allowedISS = append(allowedISS, a.ISS)
		}
	}

	emailChecks := ratelimit.NewEmailChecks()
	usecaseMiddleware := UsecaseMiddleware(
		cfg.Repos,
		cfg.Gateways,
		nil,
		cfg.CerbosAdapter,
		interactor.NewPolicyCatalog(cfg.Repos.PolicyVersion, interactor.PolicyCatalogTTL),
		interactor.ContainerConfig{
			AllowedISS:            allowedISS,
			AnonMailResponseFloor: cfg.Config.AnonMailResponseFloor,
			AuthSrvUIDomain:       cfg.Config.HostWeb,
			EmailCheck: interactor.NewEmailCheck(interactor.EmailCheckConfig{
				AllowedISS: allowedISS,
				AllowIssuerCall: func(ctx context.Context, uid user.ID) bool {
					return emailChecks.Allow(ctx, "user:"+uid.String(), "acceptPolicies", 1)
				},
				Off: cfg.Config.Mock_Auth,
			}),
			MFARecoveryMaxAuthAge: cfg.Config.MFARecoveryMaxAuthAge,
			PolicySecret:          legal.NewSecret(cfg.Config.PolicyWebhookSecret),
			SignupSecret:          cfg.Config.SignupSecret,
		})

	// API
	api := e.Group("/api")

	// Prepare middlewares based on Mock_Auth setting
	var middlewares []echo.MiddlewareFunc
	middlewares = append(middlewares,
		middleware.CORSWithConfig(middleware.CORSConfig{AllowOrigins: origins}),
		usecaseMiddleware,
	)

	// Only apply JWT validation middleware if not using mock auth
	if !cfg.Config.Mock_Auth {
		jwt, err := appx.AuthMiddleware(cfg.Config.Auths(), adapter.AuthInfoKey, true)
		if err != nil {
			applog.Panic(ctx, "jwt middleware", applog.Err(err))
		}
		middlewares = append(middlewares, echo.WrapMiddleware(jwt))
	}

	// Always apply the app's auth middleware (handles both mock and real auth)
	middlewares = append(middlewares,
		echo.WrapMiddleware(authMiddleware(cfg)),
		cacheControl,
	)

	photos, err := adapter.NewPhotoSigner(newPhotoStorage(cfg.Config))
	if err != nil {
		applog.Fatal(ctx, "photo signer", applog.Err(err))
	}
	loginTime, err := adapter.NewLoginTimeSource(cfg.Config.AuthTimeClaim)
	if err != nil {
		applog.Panic(ctx, "invalid REEARTH_ACCOUNTS_AUTH_TIME_CLAIM", applog.Err(err))
	}
	lookups := ratelimit.New(cfg.Config.UserLookupLimit)
	mailRequests := ratelimit.NewMailRequests(ratelimit.Config(cfg.Config.AnonMailLimit))
	api.POST("/graphql", GraphqlAPI(cfg.Config, photos, loginTime, lookups, mailRequests, cfg.Config.Dev), middlewares...)

	// REST API (additive; GraphQL above is unchanged). Reuses the usecase middleware
	// and, in non-mock mode, an optional JWT middleware that parses a bearer token into
	// adapter.AuthInfoKey without rejecting token-less requests (so public and
	// optional-auth routes work). RequiredAuth/OptionalAuth enforce presence per-route.
	var restJWT echo.MiddlewareFunc
	if !cfg.Config.Mock_Auth {
		jwt, err := appx.AuthMiddleware(cfg.Config.Auths(), adapter.AuthInfoKey, true)
		if err != nil {
			applog.Panic(ctx, "rest jwt middleware", applog.Err(err))
		}
		restJWT = echo.WrapMiddleware(jwt)
	}
	adapterhttp.RegisterRESTRouter(e, adapterhttp.RouterConfig{
		AuthResolver:       restAuthResolver(cfg),
		UserResolver:       restUserResolver(cfg),
		ClientResolver:     restClientResolver(cfg),
		CacheControl:       cacheControl,
		UsecaseMiddleware:  usecaseMiddleware,
		JWTMiddleware:      restJWT,
		LoginTime:          loginTime,
		AuthConfigProvider: cfg.Config,
		Photos:             photos,
		UserLookupLimit:    lookups,
		AnonMailLimit:      mailRequests,
		APIKey:             cfg.Config.RestAPIKey,
		SyncSSOAPIKey:      cfg.Config.SyncSSOAPIKey,
		SwaggerUser:        cfg.Config.SwaggerBasicUser,
		SwaggerPass:        cfg.Config.SwaggerBasicPass,
		Debug:              cfg.Debug || cfg.Config.Dev,
		Maintenance:        maintenanceRoute(cfg.Config, runner),
	})

	scimUC := interactor.NewScim(cfg.Repos, nil)
	scimadapter.RegisterSCIMRouter(e, cfg.Repos.Workspace, cfg.Repos.User, scimUC)

	return e
}

// restClientResolver classifies a REST client call for the client gate.
func restClientResolver(cfg *ServerConfig) adapterhttp.ClientResolver {
	return func(c echo.Context, ai *appx.AuthInfo) (*adapter.ClientCall, error) {
		ctx := c.Request().Context()
		if cfg.Config.Mock_Auth {
			if refuseActAsUnderMockAuth(ctx, c.Request().Header) {
				return nil, echo.NewHTTPError(http.StatusUnauthorized)
			}
			return nil, nil
		}
		cc, err := resolveClientCall(ctx, cfg, ai, c.Request().Header.Values(ActAsHeader))
		if isClientRejected(err) {
			return nil, echo.NewHTTPError(http.StatusUnauthorized)
		}
		return cc, err
	}
}

// restAuthResolver reuses the existing auth pipeline (FindByName for mock auth,
// FindBySub for real auth) plus generateUserOperator to turn an AuthInfo into a
// domain user + operator for the REST middleware. It returns (nil, nil, nil) for an
// unauthenticated request (no token, or the resolved subject has no user) so that
// RequiredAuth can answer 401 and OptionalAuth can proceed anonymously. A client
// call was already classified and admitted by the client gate.
func restAuthResolver(cfg *ServerConfig) adapterhttp.AuthResolver {
	return restResolver(cfg, true)
}

// restUserResolver is restAuthResolver without the operator: building it loads
// every workspace the user belongs to, which routes that only read the user skip.
func restUserResolver(cfg *ServerConfig) adapterhttp.AuthResolver {
	return restResolver(cfg, false)
}

func restResolver(cfg *ServerConfig, withOperator bool) adapterhttp.AuthResolver {
	return func(c echo.Context, ai *appx.AuthInfo) (*user.User, *workspace.Operator, error) {
		ctx := c.Request().Context()
		if cc := adapter.ClientCallOf(ctx); cc != nil {
			return cc.User, cc.Operator, nil
		}
		var u *user.User
		var err error
		if cfg.Config.Mock_Auth {
			u, err = cfg.Repos.User.FindByName(ctx, FIXED_MOCK_USERNAME)
		} else {
			if ai == nil || ai.Sub == "" {
				return nil, nil, nil
			}
			u, err = cfg.Repos.User.FindBySub(ctx, ai.Sub)
		}
		if err != nil {
			if errors.Is(err, rerror.ErrNotFound) {
				return nil, nil, nil
			}
			return nil, nil, err
		}
		if !withOperator {
			return u, nil, nil
		}
		op, err := generateUserOperator(ctx, cfg, u)
		if err != nil {
			return nil, nil, err
		}
		return u, op, nil
	}
}

func allowedOrigins(cfg *ServerConfig) []string {
	if cfg == nil {
		return nil
	}
	origins := append([]string{}, cfg.Config.Origins...)
	if cfg.Debug {
		origins = append(origins, "http://localhost:3000")
	}
	return origins
}

func errorMessage(err error, logInternal func(error)) (int, string) {
	code := http.StatusBadRequest
	msg := err.Error()

	if err2, ok := err.(*echo.HTTPError); ok {
		code = err2.Code
		if msg2, ok := err2.Message.(string); ok {
			msg = msg2
		} else if msg2, ok := err2.Message.(error); ok {
			msg = msg2.Error()
		} else {
			msg = "error"
		}
		if err2.Internal != nil {
			logInternal(err2)
		}
	} else if errors.Is(err, rerror.ErrNotFound) {
		code = http.StatusNotFound
		msg = "not found"
	} else if errors.Is(err, adapterhttp.ErrForbidden) {
		code = http.StatusForbidden
	} else if errors.Is(err, adapterhttp.ErrUnauthorized) {
		code = http.StatusUnauthorized
	} else {
		if ierr := rerror.UnwrapErrInternal(err); ierr != nil {
			code = http.StatusInternalServerError
			msg = "internal server error"
		}
	}

	return code, msg
}

func cacheControl(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		c.Response().Header().Set("Cache-Control", "private")
		return next(c)
	}
}

func maintenanceRoute(c *Config, runner *maintenance.Runner) *handlers.MaintenanceHandler {
	if c.MaintenanceKey == "" {
		return nil
	}
	return &handlers.MaintenanceHandler{Key: maintenance.NewKey(c.MaintenanceKey), Runner: runner}
}
