package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"

	httpexpect "github.com/gavv/httpexpect/v2"
	"github.com/reearth/reearth-accounts/server/internal/app"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/mailprovider"
	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	mongorepo "github.com/reearth/reearth-accounts/server/internal/infrastructure/mongo"
	"github.com/reearth/reearth-accounts/server/internal/usecase/gateway"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/idx"
	"github.com/reearth/reearthx/mongox"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedRoles creates the required roles for RBAC
func seedRoles(ctx context.Context, r *repo.Container) error {
	selfRole := role.New().NewID().Name(interfaces.RoleSelf).MustBuild()
	ownerRole := role.New().NewID().Name(role.RoleOwner.String()).MustBuild()
	readerRole := role.New().NewID().Name(role.RoleReader.String()).MustBuild()
	writerRole := role.New().NewID().Name(role.RoleWriter.String()).MustBuild()

	if err := r.Role.Save(ctx, *selfRole); err != nil {
		return err
	}
	if err := r.Role.Save(ctx, *ownerRole); err != nil {
		return err
	}
	if err := r.Role.Save(ctx, *readerRole); err != nil {
		return err
	}
	if err := r.Role.Save(ctx, *writerRole); err != nil {
		return err
	}
	return nil
}

// createPermittable creates a permittable for a user with workspace roles
func createPermittable(ctx context.Context, r *repo.Container, userId user.ID, wsRoles []permittable.WorkspaceRole) error {
	// Find self role
	selfRole, err := r.Role.FindByName(ctx, interfaces.RoleSelf)
	if err != nil {
		return err
	}

	perm := permittable.New().
		NewID().
		UserID(userId).
		RoleIDs([]id.RoleID{selfRole.ID()}).
		WorkspaceRoles(wsRoles).
		MustBuild()

	return r.Permittable.Save(ctx, lo.FromPtr(perm))
}

//nolint:all
func baseSeederOneUser(ctx context.Context, r *repo.Container) error {
	// Seed roles first
	if err := seedRoles(ctx, r); err != nil {
		return err
	}

	auth := user.ReearthSub(uId.String())
	metadata := user.NewMetadata()
	metadata.LangFrom("ja")
	metadata.SetTheme(user.ThemeDark)

	u := user.New().ID(uId).
		Name("e2e").
		Email("e2e@e2e.com").
		Auths([]user.Auth{*auth}).
		Metadata(metadata).
		Workspace(wId).
		MustBuild()
	if err := r.User.Save(ctx, u); err != nil {
		return err
	}
	roleOwner := workspace.Member{
		Role:      role.RoleOwner,
		InvitedBy: uId,
	}

	w := workspace.New().ID(wId).
		Name("e2e").
		Personal(true).
		Members(map[idx.ID[id.User]]workspace.Member{
			uId: roleOwner,
		}).
		Integrations(map[idx.ID[id.Integration]]workspace.Member{
			iId: roleOwner,
		}).
		MustBuild()
	if err := r.Workspace.Save(ctx, w); err != nil {
		return err
	}

	// Create permittable for the user
	ownerRoleDoc, err := r.Role.FindByName(ctx, role.RoleOwner.String())
	if err != nil {
		return err
	}
	wsRole := permittable.NewWorkspaceRole(wId, ownerRoleDoc.ID())
	if err := createPermittable(ctx, r, uId, []permittable.WorkspaceRole{wsRole}); err != nil {
		return err
	}

	return nil
}

func baseSeederSelfRoleChange(ctx context.Context, r *repo.Container) error {
	for _, roleName := range []string{"maintainer", "owner", "reader", "self", "writer"} {
		_ = r.Role.Save(ctx, *role.New().NewID().Name(roleName).MustBuild())
	}

	u := user.New().ID(uId).Name("e2e").Email("e2e@e2e.com").Workspace(wId).MustBuild()
	if err := r.User.Save(ctx, u); err != nil {
		return err
	}
	u3 := user.New().ID(uId3).Name("e2e3").Email("e2e3@e2e.com").Workspace(wId2).MustBuild()
	if err := r.User.Save(ctx, u3); err != nil {
		return err
	}

	ownerMember := workspace.Member{Role: role.RoleOwner, InvitedBy: uId}
	writerMember := workspace.Member{Role: role.RoleWriter, InvitedBy: uId}
	maintainerMember := workspace.Member{Role: role.RoleMaintainer, InvitedBy: uId}

	// wId: uId=owner, uId3=writer (used for self-promotion test)
	w := workspace.New().ID(wId).Name("e2e").
		Members(map[idx.ID[id.User]]workspace.Member{
			uId:  ownerMember,
			uId3: writerMember,
		}).
		MustBuild()
	if err := r.Workspace.Save(ctx, w); err != nil {
		return err
	}

	// wId2: uId=owner, uId3=maintainer (used for self-demotion test)
	w2 := workspace.New().ID(wId2).Name("e2e2").
		Members(map[idx.ID[id.User]]workspace.Member{
			uId:  ownerMember,
			uId3: maintainerMember,
		}).
		MustBuild()
	if err := r.Workspace.Save(ctx, w2); err != nil {
		return err
	}

	ownerRole, err := r.Role.FindByName(ctx, "owner")
	if err != nil {
		return err
	}
	writerRole, err := r.Role.FindByName(ctx, "writer")
	if err != nil {
		return err
	}
	maintainerRole, err := r.Role.FindByName(ctx, "maintainer")
	if err != nil {
		return err
	}

	p1, err := permittable.New().NewID().UserID(uId).Build()
	if err != nil {
		return err
	}
	p1.UpdateWorkspaceRole(wId, ownerRole.ID())
	p1.UpdateWorkspaceRole(wId2, ownerRole.ID())
	if err := r.Permittable.Save(ctx, *p1); err != nil {
		return err
	}

	p3, err := permittable.New().NewID().UserID(uId3).Build()
	if err != nil {
		return err
	}
	p3.UpdateWorkspaceRole(wId, writerRole.ID())
	p3.UpdateWorkspaceRole(wId2, maintainerRole.ID())
	if err := r.Permittable.Save(ctx, *p3); err != nil {
		return err
	}

	return nil
}

func baseSeederUser(ctx context.Context, r *repo.Container) error {
	// Seed roles first
	if err := seedRoles(ctx, r); err != nil {
		return err
	}

	auth := user.ReearthSub(uId.String())
	metadata := user.NewMetadata()
	metadata.LangFrom("ja")
	metadata.SetTheme(user.ThemeDark)

	u := user.New().ID(uId).
		Name("e2e").
		Email("e2e@e2e.com").
		Auths([]user.Auth{*auth}).
		Metadata(metadata).
		Workspace(wId).
		MustBuild()
	if err := r.User.Save(ctx, u); err != nil {
		return err
	}
	u2 := user.New().ID(uId2).
		Name("e2e2").
		Workspace(wId2).
		Metadata(metadata).
		Email("e2e2@e2e.com").
		MustBuild()
	if err := r.User.Save(ctx, u2); err != nil {
		return err
	}
	u3 := user.New().ID(uId3).
		Name("e2e3").
		Workspace(wId2).
		Metadata(metadata).
		Email("e2e3@e2e.com").
		MustBuild()
	if err := r.User.Save(ctx, u3); err != nil {
		return err
	}
	roleOwner := workspace.Member{
		Role:      role.RoleOwner,
		InvitedBy: uId,
	}
	roleReader := workspace.Member{
		Role:      role.RoleReader,
		InvitedBy: uId2,
	}

	w := workspace.New().ID(wId).
		Name("e2e").
		Members(map[idx.ID[id.User]]workspace.Member{
			uId: roleOwner,
		}).
		Integrations(map[idx.ID[id.Integration]]workspace.Member{
			iId: roleOwner,
		}).
		MustBuild()
	if err := r.Workspace.Save(ctx, w); err != nil {
		return err
	}

	w2 := workspace.New().ID(wId2).
		Name("e2e2").
		Members(map[idx.ID[id.User]]workspace.Member{
			uId:  roleOwner,
			uId3: roleReader,
		}).
		Integrations(map[idx.ID[id.Integration]]workspace.Member{
			iId: roleOwner,
		}).
		MustBuild()
	if err := r.Workspace.Save(ctx, w2); err != nil {
		return err
	}

	// Create permittables for all users
	ownerRoleDoc, err := r.Role.FindByName(ctx, role.RoleOwner.String())
	if err != nil {
		return err
	}
	readerRoleDoc, err := r.Role.FindByName(ctx, role.RoleReader.String())
	if err != nil {
		return err
	}

	// User 1: owner of wId
	wsRole1 := permittable.NewWorkspaceRole(wId, ownerRoleDoc.ID())
	if err := createPermittable(ctx, r, uId, []permittable.WorkspaceRole{wsRole1}); err != nil {
		return err
	}

	// User 1 also owner of wId2
	wsRole1_2 := permittable.NewWorkspaceRole(wId2, ownerRoleDoc.ID())
	// Update permittable to add second workspace role
	perm1, err := r.Permittable.FindByUserID(ctx, uId)
	if err != nil {
		return err
	}
	perm1.EditWorkspaceRoles(append(perm1.WorkspaceRoles(), wsRole1_2))
	if err := r.Permittable.Save(ctx, *perm1); err != nil {
		return err
	}

	// User 2: owner of wId2 (only has workspace wId2)
	wsRole2 := permittable.NewWorkspaceRole(wId2, ownerRoleDoc.ID())
	if err := createPermittable(ctx, r, uId2, []permittable.WorkspaceRole{wsRole2}); err != nil {
		return err
	}

	// User 3: reader of wId2
	wsRole3 := permittable.NewWorkspaceRole(wId2, readerRoleDoc.ID())
	if err := createPermittable(ctx, r, uId3, []permittable.WorkspaceRole{wsRole3}); err != nil {
		return err
	}

	return nil
}

func TestUpdateMe(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)
	query := `mutation { updateMe(input: {name: "updated",email:"E2E@e2e.com",lang:"ja",theme:DEFAULT,password: "Ajsownndww1",passwordConfirmation: "Ajsownndww1"}){ me{ id name email metadata { lang theme } } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()
	o.Value("name").String().IsEqual("updated")
	o.Value("email").String().IsEqual("e2e@e2e.com")
	o.Value("metadata").Object().Value("lang").String().IsEqual("ja")
	o.Value("metadata").Object().Value("theme").String().IsEqual("default")
}

func TestUpdateMe_AnotherEmailIsRefused(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederUser)
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithJSON(GraphQLRequest{Query: `mutation { updateMe(input: {name: "updated", email: "hoge@test.com"}) { me { id } } }`}).
		Expect().Status(http.StatusOK).JSON().Object()
	o.Value("errors").Array().Value(0).Object().HasValue("message", "changing the email is not available")

	saved, err := r.User.FindByID(context.Background(), uId)
	require.NoError(t, err)
	assert.Equal(t, "e2e@e2e.com", saved.Email())
	assert.Equal(t, "e2e", saved.Name())
}

func TestUpdateMe_Alias(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederOneUser)

	query := `mutation { updateMe(input: {alias: "mynewalias"}){ me{ id alias } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()
	o.Value("alias").String().IsEqual("mynewalias")

	// Verify in database
	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.Equal(t, "mynewalias", u.Alias())
}

func TestUpdateMe_AliasAlreadyExists(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)

	// First, update user2's alias
	query1 := `mutation { updateMe(input: {alias: "existingalias"}){ me{ id alias } }}`
	request1 := GraphQLRequest{
		Query: query1,
	}
	jsonData1, err := json.Marshal(request1)
	assert.NoError(t, err)

	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId2.String()).
		WithBytes(jsonData1).Expect().Status(http.StatusOK)

	// Now try to update user1 with the same alias - should fail
	query2 := `mutation { updateMe(input: {alias: "existingalias"}){ me{ id alias } }}`
	request2 := GraphQLRequest{
		Query: query2,
	}
	jsonData2, err := json.Marshal(request2)
	assert.NoError(t, err)

	resp := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData2).Expect().Status(http.StatusOK).JSON().Object()

	// Should have errors
	resp.Value("errors").Array().NotEmpty()
}

func TestUpdateMe_Description(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederOneUser)

	query := `mutation { updateMe(input: {description: "My new description"}){ me{ id metadata { description } } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()
	o.Value("metadata").Object().Value("description").String().IsEqual("My new description")

	// Verify user metadata in database
	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.Equal(t, "My new description", u.Metadata().Description())

	// Verify workspace metadata is also updated (personal workspace)
	ws, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, "My new description", ws.Metadata().Description())
}

func TestUpdateMe_Website(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederOneUser)

	query := `mutation { updateMe(input: {website: "https://mywebsite.com"}){ me{ id metadata { website } } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()
	o.Value("metadata").Object().Value("website").String().IsEqual("https://mywebsite.com")

	// Verify workspace metadata is also updated (personal workspace)
	ws, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, "https://mywebsite.com", ws.Metadata().Website())
}

func TestUpdateMe_PhotoURL(t *testing.T) {
	e, r := StartServer(t, &app.Config{StorageIsLocal: true}, true, baseSeederOneUser)

	query := `mutation { updateMe(input: {photoURL: "users/me/photo.jpg"}){ me{ id metadata { photoURL } } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()
	assertSigned(t, o.Value("metadata").Object().Value("photoURL").String().Raw(), "users/me/photo.jpg")

	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.Equal(t, "users/me/photo.jpg", u.Metadata().PhotoURL())

	// Verify workspace metadata is also updated (personal workspace)
	ws, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, "users/me/photo.jpg", ws.Metadata().PhotoURL())
}

func TestUpdateMe_RejectsAbsolutePhotoURL(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederOneUser)

	jsonData, err := json.Marshal(GraphQLRequest{
		Query: `mutation { updateMe(input: {photoURL: "https://example.com/photo.jpg"}){ me{ id } }}`,
	})
	assert.NoError(t, err)

	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().
		Value("errors").Array().NotEmpty()

	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.Empty(t, u.Metadata().PhotoURL())
	ws, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Empty(t, ws.Metadata().PhotoURL())
}

func TestUpdateMe_AllMetadataFields(t *testing.T) {
	e, r := StartServer(t, &app.Config{StorageIsLocal: true}, true, baseSeederOneUser)

	query := `mutation {
		updateMe(input: {
			alias: "fullalias",
			description: "Full description",
			website: "https://fullsite.com",
			photoURL: "users/me/avatar.png"
		}){
			me{
				id
				alias
				metadata { description website photoURL }
			}
		}
	}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()

	o.Value("alias").String().IsEqual("fullalias")
	o.Value("metadata").Object().Value("description").String().IsEqual("Full description")
	o.Value("metadata").Object().Value("website").String().IsEqual("https://fullsite.com")
	assertSigned(t, o.Value("metadata").Object().Value("photoURL").String().Raw(), "users/me/avatar.png")

	// Verify user in database
	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.Equal(t, "users/me/avatar.png", u.Metadata().PhotoURL())
	assert.Equal(t, "fullalias", u.Alias())
	assert.Equal(t, "Full description", u.Metadata().Description())

	// Verify workspace metadata is also updated
	ws, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, "Full description", ws.Metadata().Description())
	assert.Equal(t, "https://fullsite.com", ws.Metadata().Website())
	assert.Equal(t, "users/me/avatar.png", ws.Metadata().PhotoURL())
}

func TestUpdateMe_NameUpdatesWorkspace(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederOneUser)

	// Verify initial workspace name matches user name
	ws, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, "e2e", ws.Name())

	query := `mutation { updateMe(input: {name: "newname"}){ me{ id name } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("updateMe").Object().Value("me").Object()
	o.Value("name").String().IsEqual("newname")

	// Verify workspace name is also updated
	ws, err = r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, "newname", ws.Name())
}

func TestRemoveMyAuth(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederUser)

	u, err := r.User.FindByID(context.Background(), uId)
	assert.Nil(t, err)
	assert.Equal(t, &user.Auth{Provider: "reearth", Sub: "reearth|" + uId.String()}, u.Auths().GetByProvider("reearth"))

	query := `mutation { removeMyAuth(input: {auth: "reearth"}){ me{ id name email metadata { lang theme } } }}`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object()

	u, err = r.User.FindByID(context.Background(), uId)
	assert.Nil(t, err)
	assert.Nil(t, u.Auths().Get("sub"))
}

func TestDeleteMe(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederUser)

	u, err := r.User.FindByID(context.Background(), uId)
	assert.Nil(t, err)
	assert.NotNil(t, u)

	query := fmt.Sprintf(`mutation { deleteMe(input: {userId: "%s"}){ userId }}`, uId)
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object()

	_, err = r.User.FindByID(context.Background(), uId)
	assert.Equal(t, rerror.ErrNotFound, err)
}

func TestDeleteMe_LeavesSharedWorkspace(t *testing.T) {
	ctx := context.Background()

	sharedWID := id.NewWorkspaceID()

	seeder := func(ctx context.Context, r *repo.Container) error {
		if err := seedRoles(ctx, r); err != nil {
			return err
		}

		auth := user.ReearthSub(uId.String())
		u := user.New().ID(uId).Name("e2e").Email("e2e@e2e.com").Auths([]user.Auth{*auth}).Workspace(wId).MustBuild()
		if err := r.User.Save(ctx, u); err != nil {
			return err
		}
		u2 := user.New().ID(uId2).Name("e2e2").Email("e2e2@e2e.com").Workspace(wId2).MustBuild()
		if err := r.User.Save(ctx, u2); err != nil {
			return err
		}

		// Personal workspace for uId (will be deleted on DeleteMe)
		personalWS := workspace.New().ID(wId).Name("e2e").Personal(true).
			Members(map[idx.ID[id.User]]workspace.Member{
				uId: {Role: role.RoleOwner, InvitedBy: uId},
			}).MustBuild()
		if err := r.Workspace.Save(ctx, personalWS); err != nil {
			return err
		}

		// Shared workspace: uId2 is owner, uId is a writer
		sharedWS := workspace.New().ID(sharedWID).Name("shared").
			Members(map[idx.ID[id.User]]workspace.Member{
				uId2: {Role: role.RoleOwner, InvitedBy: uId2},
				uId:  {Role: role.RoleWriter, InvitedBy: uId2},
			}).MustBuild()
		if err := r.Workspace.Save(ctx, sharedWS); err != nil {
			return err
		}

		return nil
	}

	e, r := StartServer(t, &app.Config{}, true, seeder)

	query := fmt.Sprintf(`mutation { deleteMe(input: {userId: "%s"}){ userId }}`, uId)
	request := GraphQLRequest{Query: query}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object()

	// User deleted
	_, err = r.User.FindByID(ctx, uId)
	assert.Equal(t, rerror.ErrNotFound, err)

	// Personal workspace deleted
	_, err = r.Workspace.FindByID(ctx, wId)
	assert.Equal(t, rerror.ErrNotFound, err)

	// Shared workspace still exists, but uId is no longer a member
	sharedWS, err := r.Workspace.FindByID(ctx, sharedWID)
	assert.NoError(t, err)
	assert.False(t, sharedWS.Members().HasUser(uId), "deleted user should not remain in shared workspace")
	assert.True(t, sharedWS.Members().HasUser(uId2), "other owner should still be in shared workspace")
}

func TestMe(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)
	query := ` { me{ id name email metadata { lang theme } myWorkspaceId } }`
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("me").Object()
	o.Value("id").String().IsEqual(uId.String())
	o.Value("name").String().IsEqual("e2e")
	o.Value("email").String().IsEqual("e2e@e2e.com")
	o.Value("metadata").Object().Value("lang").String().IsEqual("ja")
	o.Value("metadata").Object().Value("theme").String().IsEqual("dark")
	o.Value("myWorkspaceId").String().IsEqual(wId.String())
}

func TestUserByNameOrEmail(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)
	query := fmt.Sprintf(` { userByNameOrEmail(nameOrEmail: "%s"){ id name email } }`, "e2e")
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("userByNameOrEmail").Object()
	o.Value("id").String().IsEqual(uId.String())
	o.Value("name").String().IsEqual("e2e")
	o.Value("email").String().IsEqual("e2e@e2e.com")
}

func TestNode(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)
	query := fmt.Sprintf(` { node(id: "%s", type: USER){ id } }`, uId.String())
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("node").Object()
	o.Value("id").String().IsEqual(uId.String())
}

func TestNodes(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)
	query := fmt.Sprintf(` { nodes(id: "%s", type: USER){ id } }`, uId.String())
	request := GraphQLRequest{
		Query: query,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("nodes")
	o.Array().ConsistsOf(map[string]string{"id": uId.String()})
}

func TestNodes_MultipleUsersOrderPreserved(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, baseSeederUser)
	// Request IDs in reverse insertion order to verify filterUsers preserves the requested order.
	query := fmt.Sprintf(
		`{ nodes(id: ["%s", "%s", "%s"], type: USER){ id } }`,
		uId3.String(), uId2.String(), uId.String(),
	)
	request := GraphQLRequest{Query: query}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	arr := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).
		JSON().Object().Value("data").Object().Value("nodes").Array()

	arr.Length().IsEqual(3)
	arr.Value(0).Object().Value("id").String().IsEqual(uId3.String())
	arr.Value(1).Object().Value("id").String().IsEqual(uId2.String())
	arr.Value(2).Object().Value("id").String().IsEqual(uId.String())
}

func TestSignup(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, seedRoles)
	email := "newuser@example.com"
	query := `mutation($input: SignupInput!) {
		signup(input: $input) {
			user { id name email }
		}
	}`
	vars := map[string]interface{}{
		"input": map[string]interface{}{
			"email":    email,
			"name":     "new user",
			"password": "StrongPassw0rd!",
		},
	}
	request := GraphQLRequest{
		Query:     query,
		Variables: vars,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("signup").Object().Value("user").Object()
	o.Value("id").String().NotEmpty()
	o.Value("name").String().IsEqual("new user")
	o.Value("email").String().IsEqual(email)
}

func TestSignupOIDC(t *testing.T) {
	e, _ := StartServer(t, &app.Config{}, true, seedRoles)
	email := "testSignupOIDC@example.com"
	auth := user.ReearthSub(uId.String())
	query := `mutation($input: SignupOIDCInput!) {
		signupOIDC(input: $input) {
			user { id name email }
		}
	}`
	vars := map[string]interface{}{
		"input": map[string]interface{}{
			"email": email,
			"name":  "new user",
			"sub":   auth.Sub,
		},
	}
	request := GraphQLRequest{
		Query:     query,
		Variables: vars,
	}
	jsonData, err := json.Marshal(request)
	if err != nil {
		assert.NoError(t, err)
	}
	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithHeader("X-Reearth-Debug-Auth-Sub", "oidc|1234567890").
		WithHeader("X-Reearth-Debug-Auth-Iss", "https://issuer.example.com").
		WithHeader("X-Reearth-Debug-Auth-Token", "dummy").
		WithHeader("X-Reearth-Debug-Auth-Name", "new user").
		WithHeader("X-Reearth-Debug-Auth-Email", email).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object().Value("data").Object().Value("signupOIDC").Object().Value("user").Object()
	o.Value("id").String().NotEmpty()
	o.Value("name").String().IsEqual("new user")
	o.Value("email").String().IsEqual(email)
}

func TestSignupOIDC_EmptyDatabase(t *testing.T) {
	ctx := context.Background()
	e, r := StartServer(t, &app.Config{}, true, nil)
	email := "empty-db-signup-oidc@example.com"
	wsID := id.NewWorkspaceID()
	input := map[string]any{
		"email":       email,
		"name":        "empty db user",
		"sub":         "oidc|empty-db",
		"workspaceId": wsID.String(),
	}

	signupError := func() *httpexpect.String {
		return signupOIDC(e, input).Value("errors").Array().Value(0).Object().Value("message").String()
	}

	signupError().IsEqual("not found")

	_, err := r.User.FindByEmail(ctx, email)
	assert.ErrorIs(t, err, rerror.ErrNotFound, "a failed signup must not leave the user behind")
	_, err = r.Workspace.FindByID(ctx, wsID)
	assert.ErrorIs(t, err, rerror.ErrNotFound, "a failed signup must not leave a workspace behind")

	signupError().IsEqual("not found")
}

func TestSignupOIDC_EmptyDatabaseAfterEnsureRoles(t *testing.T) {
	ctx := context.Background()
	db := mongorepo.Connect(t)(t)
	require.NoError(t, app.EnsureMongoRoles(ctx, mongox.NewClientWithDatabase(db)))
	r, err := mongorepo.New(ctx, db, false, false, nil)
	require.NoError(t, err)
	e := StartServerWithRepos(t, &app.Config{}, r)

	email := "ensured-roles-signup-oidc@example.com"
	input := map[string]any{
		"email": email,
		"name":  "ensured roles user",
		"sub":   "oidc|ensured-roles",
	}

	first := signupOIDC(e, input)
	first.NotContainsKey("errors")
	first.Value("data").Object().Value("signupOIDC").Object().Value("user").Object().Value("email").String().IsEqual(email)

	u, err := r.User.FindByEmail(ctx, email)
	require.NoError(t, err)
	p, err := r.Permittable.FindByUserID(ctx, u.ID())
	require.NoError(t, err)
	assert.Len(t, p.WorkspaceRoles(), 1, "the new user owns its personal workspace")

	signupOIDC(e, input).Value("errors").Array().Value(0).Object().Value("message").String().IsEqual("duplicated user")
}

func signupOIDC(e *httpexpect.Expect, input map[string]any) *httpexpect.Object {
	return e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithJSON(GraphQLRequest{
			Query:     `mutation($input: SignupOIDCInput!) { signupOIDC(input: $input) { user { id email } } }`,
			Variables: map[string]any{"input": input},
		}).
		Expect().Status(http.StatusOK).JSON().Object()
}

func TestUpdateUserOfWorkspace_MaintainerCanSelfDemoteToWriter(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederSelfRoleChange)

	w, err := r.Workspace.FindByID(context.Background(), wId2)
	assert.NoError(t, err)
	assert.Equal(t, role.RoleMaintainer, w.Members().User(uId3).Role)

	query := fmt.Sprintf(`mutation { updateUserOfWorkspace(input: {workspaceId: "%s", userId: "%s", role: writer}){ workspace{ id } }}`, wId2, uId3)
	request := GraphQLRequest{Query: query}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId3.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).
		JSON().Object().
		Value("data").Object().
		Value("updateUserOfWorkspace").Object().
		Value("workspace").Object().
		Value("id").String().IsEqual(wId2.String())

	w, err = r.Workspace.FindByID(context.Background(), wId2)
	assert.NoError(t, err)
	assert.Equal(t, role.RoleWriter, w.Members().User(uId3).Role)
}

func TestUpdateUserOfWorkspace_WriterCannotSelfPromoteToOwner(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederSelfRoleChange)

	w, err := r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, role.RoleWriter, w.Members().User(uId3).Role)

	query := fmt.Sprintf(`mutation { updateUserOfWorkspace(input: {workspaceId: "%s", userId: "%s", role: owner}){ workspace{ id } }}`, wId, uId3)
	request := GraphQLRequest{Query: query}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	resp := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId3.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).JSON().Object()

	resp.Value("errors").Array().NotEmpty()

	w, err = r.Workspace.FindByID(context.Background(), wId)
	assert.NoError(t, err)
	assert.Equal(t, role.RoleWriter, w.Members().User(uId3).Role)
}

func TestVerifyUser(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederUser)

	email := "e2e@e2e.com"
	query1 := `mutation($input: CreateVerificationInput!) {
		createVerification(input: $input)
	}`
	vars1 := map[string]interface{}{
		"input": map[string]interface{}{
			"email": email,
		},
	}
	request1 := GraphQLRequest{
		Query:     query1,
		Variables: vars1,
	}
	jsonData1, err := json.Marshal(request1)
	if err != nil {
		assert.NoError(t, err)
	}
	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData1).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("data").Object().Value("createVerification").Boolean().IsTrue()

	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.NotNil(t, u.Verification())
	code := u.Verification().Code()

	query2 := `mutation($input: VerifyUserInput!) {
		verifyUser(input: $input) {
			user { id name email }
		}
	}`
	vars2 := map[string]interface{}{
		"input": map[string]interface{}{
			"code": code,
		},
	}
	request2 := GraphQLRequest{
		Query:     query2,
		Variables: vars2,
	}
	jsonData2, err := json.Marshal(request2)
	if err != nil {
		assert.NoError(t, err)
	}

	o2 := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData2).
		Expect().Status(http.StatusOK).
		JSON().Object().Value("data").Object().Value("verifyUser").Object().Value("user").Object()
	o2.Value("id").String().IsEqual(uId.String())
	o2.Value("name").String().IsEqual("e2e")
	o2.Value("email").String().IsEqual(email)

	u2, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.True(t, u2.Verification().IsVerified())
}

// TestMe_MyWorkspace verifies that querying myWorkspace through the me query
// correctly propagates the request context (SCA-01: context.Background() was replaced
// with the caller's ctx in ToWorkspace so timeouts/cancellations propagate properly).
// It also exercises the GCS singleton path when a workspace has a photoURL.
func TestMe_MyWorkspace(t *testing.T) {
	seeder := func(ctx context.Context, r *repo.Container) error {
		if err := seedRoles(ctx, r); err != nil {
			return err
		}

		auth := user.ReearthSub(uId.String())
		u := user.New().ID(uId).
			Name("e2e").
			Email("e2e@e2e.com").
			Auths([]user.Auth{*auth}).
			Workspace(wId).
			MustBuild()
		if err := r.User.Save(ctx, u); err != nil {
			return err
		}

		wsMetadata := workspace.MetadataFrom(
			"personal ws",
			"https://example.com",
			"",
			"",
			"https://example.com/photo.jpg",
		)
		roleOwner := workspace.Member{
			Role:      role.RoleOwner,
			InvitedBy: uId,
		}
		w := workspace.New().ID(wId).
			Name("e2e").
			Personal(true).
			Members(map[idx.ID[id.User]]workspace.Member{
				uId: roleOwner,
			}).
			Metadata(wsMetadata).
			MustBuild()
		if err := r.Workspace.Save(ctx, w); err != nil {
			return err
		}

		ownerRoleDoc, err := r.Role.FindByName(ctx, role.RoleOwner.String())
		if err != nil {
			return err
		}
		wsRole := permittable.NewWorkspaceRole(wId, ownerRoleDoc.ID())
		return createPermittable(ctx, r, uId, []permittable.WorkspaceRole{wsRole})
	}

	e, _ := StartServer(t, &app.Config{}, true, seeder)

	query := `{
		me {
			id
			myWorkspace {
				id
				name
				personal
				metadata {
					photoURL
				}
			}
		}
	}`
	request := GraphQLRequest{Query: query}
	jsonData, err := json.Marshal(request)
	assert.NoError(t, err)

	o := e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(jsonData).Expect().Status(http.StatusOK).
		JSON().Object().Value("data").Object().Value("me").Object()

	o.Value("id").String().IsEqual(uId.String())
	ws := o.Value("myWorkspace").Object()
	ws.Value("id").String().IsEqual(wId.String())
	ws.Value("name").String().IsEqual("e2e")
	ws.Value("personal").Boolean().IsTrue()
	// GCS is unavailable in test env so photoURL is empty, but the query must complete without error
	ws.Value("metadata").Object().Value("photoURL").String().IsEqual("")
}

func TestPasswordReset(t *testing.T) {
	e, r := StartServer(t, &app.Config{}, true, baseSeederUser)

	startQuery := `mutation($input: StartPasswordResetInput!) {
		startPasswordReset(input: $input)
	}`
	startVars := map[string]any{
		"input": map[string]any{
			"email": "e2e@e2e.com",
		},
	}
	startReq := GraphQLRequest{
		Query:     startQuery,
		Variables: startVars,
	}
	startBody, err := json.Marshal(startReq)
	assert.NoError(t, err)
	e.POST("/api/graphql").
		WithHeader("Content-Type", "application/json").
		WithBytes(startBody).
		Expect().Status(http.StatusOK).
		JSON().Object().
		Value("data").Object().
		Value("startPasswordReset").Boolean().IsTrue()

	u, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	pr := u.PasswordReset()
	if !assert.NotNil(t, pr) {
		t.Fatal("password reset request not set")
	}
	token := pr.Token
	assert.NotEmpty(t, token)

	newPass := "N3wStr0ngPass!"
	resetQuery := `mutation($input: PasswordResetInput!) {
		passwordReset(input: $input)
	}`
	resetVars := map[string]any{
		"input": map[string]any{
			"password": newPass,
			"token":    token,
		},
	}
	resetReq := GraphQLRequest{
		Query:     resetQuery,
		Variables: resetVars,
	}
	resetBody, err := json.Marshal(resetReq)
	assert.NoError(t, err)

	e.POST("/api/graphql").
		WithHeader("authorization", "Bearer test").
		WithHeader("Content-Type", "application/json").
		WithHeader("X-Reearth-Debug-User", uId.String()).
		WithBytes(resetBody).
		Expect().Status(http.StatusOK).
		JSON().Object().
		Value("data").Object().
		Value("passwordReset").Boolean().IsTrue()

	u2, err := r.User.FindByID(context.Background(), uId)
	assert.NoError(t, err)
	assert.Nil(t, u2.PasswordReset())

	ok, err := u2.MatchPassword(newPass)
	assert.NoError(t, err)
	assert.True(t, ok, "password should be updated")
}

// TestStartPasswordReset_TokenPersistedOnMailerFailure verifies that the
// password-reset token is committed to the DB before SendMail is called,
// so a mailer failure does not leave the user with an emailed token that
// the DB no longer recognises (REL-04). The caller still sees success, since
// a failure only an existing account can produce would reveal the account.
func TestStartPasswordReset_TokenPersistedOnMailerFailure(t *testing.T) {
	ctx := context.Background()
	repos := memory.New()
	if err := baseSeederUser(ctx, repos); err != nil {
		t.Fatalf("seed: %v", err)
	}

	smtpErr := errors.New("smtp unavailable")
	e := StartServerWithGateway(t, &app.Config{}, repos, &gateway.Container{
		Mail:         &mailprovider.Mock{Err: smtpErr},
		MailRenderer: testMailRenderer,
	})

	body, err := json.Marshal(GraphQLRequest{
		Query: `mutation($input: StartPasswordResetInput!) { startPasswordReset(input: $input) }`,
		Variables: map[string]any{
			"input": map[string]any{"email": "e2e@e2e.com"},
		},
	})
	assert.NoError(t, err)

	resp := e.POST("/api/graphql").
		WithHeader("Content-Type", "application/json").
		WithBytes(body).
		Expect().Status(http.StatusOK).JSON().Object()

	resp.NotContainsKey("errors")
	resp.Value("data").Object().Value("startPasswordReset").Boolean().IsTrue()

	// Token must be committed even though the mailer failed.
	saved, dbErr := repos.User.FindByID(ctx, uId)
	assert.NoError(t, dbErr)
	assert.NotNil(t, saved.PasswordReset(), "token must be persisted even when mailer fails")
}
