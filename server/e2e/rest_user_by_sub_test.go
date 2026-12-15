package e2e

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
)

var restDeletedUID = id.NewUserID()

func seedUsersBySub(ctx context.Context, r *repo.Container) error {
	if err := seedUsersWithAuths(ctx, r); err != nil {
		return err
	}
	deleted := user.New().ID(restDeletedUID).Name("Deleted REST User").Email("deleted-rest@example.com").
		Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom("auth0|deleted"), user.AuthFrom("google-oauth2|deleted")}).MustBuild()
	deleted.Deactivate()
	return r.User.Save(ctx, deleted)
}

func TestREST_FindUsersBySubs(t *testing.T) {
	exp, _ := StartServer(t, &app.Config{Mock_Auth: true}, false, seedUsersBySub)

	t.Run("one entry per known sub, deleted users included", func(t *testing.T) {
		res := exp.GET("/api/users/by-sub").
			WithQuery("subs", "auth0|demo, auth0|missing,auth0|deleted ,auth0|demo").
			Expect().Status(http.StatusOK).JSON().Array()
		res.Length().IsEqual(2)
		own := res.Value(0).Object().HasValue("sub", "auth0|demo").Value("user").Object()
		own.HasValue("id", restDemoUID.String()).HasValue("email", "demo@example.com")
		res.Value(1).Object().HasValue("sub", "auth0|deleted").Value("user").Object().
			HasValue("id", restDeletedUID.String()).HasValue("is_deleted", true)
	})

	t.Run("subs is required", func(t *testing.T) {
		exp.GET("/api/users/by-sub").Expect().Status(http.StatusBadRequest)
	})

	t.Run("at most 100 subs", func(t *testing.T) {
		subs := make([]string, 101)
		for i := range subs {
			subs[i] = "auth0|" + id.NewUserID().String()
		}
		exp.GET("/api/users/by-sub").WithQuery("subs", strings.Join(subs[:100], ",")).
			Expect().Status(http.StatusOK)
		exp.GET("/api/users/by-sub").WithQuery("subs", strings.Join(subs, ",")).
			Expect().Status(http.StatusBadRequest)
	})
}

func TestREST_ListAllUsersShowsSubsToMaintainers(t *testing.T) {
	exp, _ := StartServer(t, &app.Config{Mock_Auth: true}, false, func(ctx context.Context, r *repo.Container) error {
		if err := seedUsersWithAuths(ctx, r); err != nil {
			return err
		}
		rl := role.New().NewID().Name(string(role.RoleMaintainer)).MustBuild()
		if err := r.Role.Save(ctx, *rl); err != nil {
			return err
		}
		p := permittable.New().NewID().UserID(restDemoUID).RoleIDs([]id.RoleID{rl.ID()}).MustBuild()
		return r.Permittable.Save(ctx, *p)
	})

	items := exp.GET("/api/users/all").Expect().Status(http.StatusOK).JSON().Object().Value("items").Array()
	findByID(t, items, restOtherUID.String()).HasValue("subs", []string{"google-oauth2|other"})
}
