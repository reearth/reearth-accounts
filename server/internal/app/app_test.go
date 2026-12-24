package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
	adapterhttp "github.com/reearth/reearth-accounts/server/internal/adapter/http"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/appx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrorMessageMapsRESTRefusals(t *testing.T) {
	code, msg := errorMessage(fmt.Errorf("%w: closed", adapterhttp.ErrForbidden), func(error) {})
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, "forbidden: closed", msg)

	code, _ = errorMessage(adapterhttp.ErrUnauthorized, func(error) {})
	assert.Equal(t, http.StatusUnauthorized, code)
}

func TestRestUserResolver_SkipsWorkspaceLookup(t *testing.T) {
	ctx := context.Background()
	repos := memory.New()
	u := user.New().NewID().Name("u1").Email("u1@example.com").
		Auths([]user.Auth{{Provider: "auth0", Sub: "auth0|u1"}}).MustBuild()
	require.NoError(t, repos.User.Save(ctx, u))
	memory.SetWorkspaceError(repos.Workspace, errors.New("workspace read"))
	cfg := &ServerConfig{Config: &Config{}, Repos: repos}
	c := echo.New().NewContext(httptest.NewRequest(http.MethodPost, "/api/permissions/check", nil), httptest.NewRecorder())
	ai := &appx.AuthInfo{Sub: "auth0|u1"}

	_, _, err := restAuthResolver(cfg)(c, ai)
	assert.Error(t, err)

	got, op, err := restUserResolver(cfg)(c, ai)
	require.NoError(t, err)
	assert.Equal(t, u.ID(), got.ID())
	assert.Nil(t, op)
}
