package gql

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/99designs/gqlgen/graphql"
	"github.com/reearth/reearth-accounts/server/internal/adapter"
	"github.com/reearth/reearth-accounts/server/internal/adapter/gql/gqlmodel"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/idx"
	"github.com/stretchr/testify/assert"
	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"
)

// noUserDataTypes are the object types that carry no user-owned data. Every
// other object type carries user data, so each of its fields must declare
// @visibility. A type that wraps a user-data type is listed here because the
// wrapped type declares its own visibility.
var noUserDataTypes = map[string]bool{
	// Roots: each field resolves to a type that is classified on its own.
	"Query": true, "Mutation": true,

	// Payloads and pagination: they wrap other types, IDs or counts.
	"AcceptPoliciesPayload": true, "AddUsersToWorkspacePayload": true, "CreateWorkspacePayload": true,
	"DeleteMePayload": true, "DeleteWorkspacePayload": true, "LeaveAllWorkspacesPayload": true,
	"RemoveIntegrationsFromWorkspacePayload": true, "RemoveMemberFromWorkspacePayload": true,
	"RemoveMultipleMembersFromWorkspacePayload": true, "UpdateMePayload": true,
	"UpdateMemberOfWorkspacePayload": true, "UpdateWorkspacePayload": true, "UserPayload": true,
	"UsersWithPagination": true, "WorkspacesWithPagination": true,

	// Workspace-owned data.
	"Workspace": true, "PublicWorkspace": true,
	// WorkspaceMetadata.billingEmail belongs to a workspace, and its resolver
	// hides it from non-members. @visibility levels are relative to an owning
	// user, so the directive does not fit.
	"WorkspaceMetadata": true,

	// MFA results, returned only to the calling user.
	"MFAEnrollResult": true, "MFARecoveryCodeResult": true, "MFAStatus": true,

	// Policy, auth and permission configuration.
	"PolicyVersion": true, "AuthConfig": true, "CheckPermissionPayload": true,

	// Integration data.
	"ActingIntegration": true, "IntegrationWorkspace": true, "WorkspaceIntegrationMember": true,
}

func visibilityViolations(s *ast.Schema, exempt map[string]bool) []string {
	var res []string
	for name := range exempt {
		if def := s.Types[name]; def == nil || def.Kind != ast.Object {
			res = append(res, fmt.Sprintf("%s is in noUserDataTypes but is not an object type in the schema: remove it", name))
		}
	}
	for name, def := range s.Types {
		if def.Kind != ast.Object || strings.HasPrefix(name, "__") {
			continue
		}
		var annotated, bare []string
		for _, f := range def.Fields {
			if strings.HasPrefix(f.Name, "__") {
				continue
			}
			if f.Directives.ForName("visibility") != nil {
				annotated = append(annotated, f.Name)
			} else {
				bare = append(bare, f.Name)
			}
		}
		switch {
		case exempt[name] && len(annotated) > 0:
			res = append(res, fmt.Sprintf("%s is in noUserDataTypes but declares @visibility on %v: annotate every field and remove it from noUserDataTypes", name, annotated))
		case exempt[name]:
		case len(annotated) == 0:
			res = append(res, fmt.Sprintf("%s is unclassified: declare @visibility on every field, or add it to noUserDataTypes with a reason", name))
		default:
			for _, f := range bare {
				res = append(res, fmt.Sprintf("%s.%s has no @visibility", name, f))
			}
		}
	}
	sort.Strings(res)
	return res
}

func TestSchema_UserDataFieldsDeclareVisibility(t *testing.T) {
	assert.Empty(t, visibilityViolations(NewExecutableSchema(Config{}).Schema(), noUserDataTypes))
}

func TestVisibilityViolations(t *testing.T) {
	load := func(types string) *ast.Schema {
		return gqlparser.MustLoadSchema(&ast.Source{Input: `
directive @visibility(level: String!) on FIELD_DEFINITION
type Query { a: A, b: B }
type A { x: String @visibility(level: "PUBLIC"), y: String @visibility(level: "SELF") }
type B { x: String }
` + types})
	}
	exempt := map[string]bool{"Query": true, "B": true}

	tests := []struct {
		name   string
		types  string
		exempt map[string]bool
		want   []string
	}{
		{"annotated and exempt types pass", "", exempt, nil},
		{"a user-data type with an unannotated field fails", "type C { x: String @visibility(level: \"SELF\"), y: String }", exempt, []string{"C.y has no @visibility"}},
		{"an unannotated type that is not exempt fails", "type C { x: String }", exempt, []string{"C is unclassified"}},
		{"an exempt type with an annotated field fails", "type C { x: String @visibility(level: \"SELF\") }", map[string]bool{"Query": true, "B": true, "C": true}, []string{"C is in noUserDataTypes but declares @visibility"}},
		{"an exempt type missing from the schema fails", "", map[string]bool{"Query": true, "B": true, "Gone": true}, []string{"Gone is in noUserDataTypes but is not an object type"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := visibilityViolations(load(tt.types), tt.exempt)
			if !assert.Len(t, got, len(tt.want), got) {
				return
			}
			for i, w := range tt.want {
				assert.Contains(t, got[i], w)
			}
		})
	}
}

type workspacesByID struct {
	interfaces.Workspace
	all workspace.List
}

func (u workspacesByID) Fetch(_ context.Context, ids workspace.IDList, _ *workspace.Operator) (workspace.List, error) {
	res := make(workspace.List, 0, len(ids))
	for _, i := range ids {
		for _, w := range u.all {
			if w.ID() == i {
				res = append(res, w)
			}
		}
	}
	return res, nil
}

type allUsersExist struct{ interfaces.User }

func (allUsersExist) FetchByID(_ context.Context, ids user.IDList) (user.List, error) {
	res := make(user.List, len(ids))
	for i, uid := range ids {
		res[i] = user.New().ID(uid).Name("u").Email("u@example.com").Workspace(id.NewWorkspaceID()).MustBuild()
	}
	return res, nil
}

func memberOf(users ...user.ID) *workspace.Workspace {
	m := map[idx.ID[id.User]]workspace.Member{}
	for _, u := range users {
		m[u] = workspace.Member{Role: role.RoleReader, InvitedBy: u}
	}
	return workspace.New().NewID().Name("w").Members(m).MustBuild()
}

func viewerCtx(viewer *user.User, all ...*workspace.Workspace) context.Context {
	uc := &interfaces.Container{Workspace: workspacesByID{all: all}, User: allUsersExist{}}
	ctx := AttachUsecases(adapter.AttachUsecases(context.Background(), uc), uc, adapter.PhotoSigner{}, true)
	if viewer == nil {
		return ctx
	}
	var mine id.WorkspaceIDList
	for _, w := range all {
		if w.Members().HasUser(viewer.ID()) {
			mine = append(mine, w.ID())
		}
	}
	ctx = adapter.AttachUser(ctx, viewer)
	vid := viewer.ID()
	return adapter.AttachOperator(ctx, &workspace.Operator{User: &vid, ReadableWorkspaces: mine})
}

func resolveEmail(ctx context.Context, owner *gqlmodel.User, level gqlmodel.VisibilityLevel) any {
	res, err := visibility(ctx, owner, func(context.Context) (any, error) { return owner.Email, nil }, level)
	if err != nil {
		panic(err)
	}
	return res
}

func TestVisibility(t *testing.T) {
	viewer := user.New().NewID().Name("viewer").Email("viewer@example.com").Workspace(id.NewWorkspaceID()).MustBuild()
	ownerID := user.NewID()
	stranger := user.NewID()
	owner := &gqlmodel.User{ID: gqlmodel.IDFrom(ownerID), Email: "owner@example.com"}
	shared := memberOf(viewer.ID(), ownerID)
	viewersOnly := memberOf(viewer.ID(), stranger)
	ownersOnly := memberOf(ownerID, stranger)

	tests := []struct {
		name  string
		ctx   context.Context
		level gqlmodel.VisibilityLevel
		want  any
	}{
		{"PUBLIC shows to anonymous", viewerCtx(nil), gqlmodel.VisibilityLevelPublic, "owner@example.com"},
		{"SELF hides from anonymous", viewerCtx(nil), gqlmodel.VisibilityLevelSelf, ""},
		{"SELF hides from a co-member", viewerCtx(viewer, shared), gqlmodel.VisibilityLevelSelf, ""},
		{"WORKSPACE hides from anonymous", viewerCtx(nil, shared), gqlmodel.VisibilityLevelWorkspace, ""},
		{"WORKSPACE shows to a co-member", viewerCtx(viewer, viewersOnly, shared), gqlmodel.VisibilityLevelWorkspace, "owner@example.com"},
		{"WORKSPACE hides when workspaces do not overlap", viewerCtx(viewer, viewersOnly, ownersOnly), gqlmodel.VisibilityLevelWorkspace, ""},
		{"WORKSPACE hides from a viewer with no workspace", viewerCtx(viewer, ownersOnly), gqlmodel.VisibilityLevelWorkspace, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, resolveEmail(tt.ctx, owner, tt.level))
		})
	}

	t.Run("SELF and WORKSPACE show to the owner", func(t *testing.T) {
		self := &gqlmodel.User{ID: gqlmodel.IDFrom(viewer.ID()), Email: "viewer@example.com"}
		assert.Equal(t, "viewer@example.com", resolveEmail(viewerCtx(viewer), self, gqlmodel.VisibilityLevelSelf))
		assert.Equal(t, "viewer@example.com", resolveEmail(viewerCtx(viewer), self, gqlmodel.VisibilityLevelWorkspace))
	})

	t.Run("a client acting for the viewer sees the viewer's own fields but no co-member's", func(t *testing.T) {
		ctx := viewerCtx(viewer, viewersOnly, shared)
		op := *adapter.Operator(ctx)
		op.Client = &workspace.Client{ID: "svc", Name: "svc"}
		ctx = adapter.AttachOperator(ctx, &op)
		self := &gqlmodel.User{ID: gqlmodel.IDFrom(viewer.ID()), Email: "viewer@example.com"}
		assert.Equal(t, "", resolveEmail(ctx, owner, gqlmodel.VisibilityLevelWorkspace))
		assert.Equal(t, "", resolveEmail(ctx, owner, gqlmodel.VisibilityLevelSelf))
		assert.Equal(t, "viewer@example.com", resolveEmail(ctx, self, gqlmodel.VisibilityLevelWorkspace))
		assert.Equal(t, "viewer@example.com", resolveEmail(ctx, self, gqlmodel.VisibilityLevelSelf))
	})

	t.Run("a field below the owner finds it through the parent field", func(t *testing.T) {
		ctx := graphql.WithFieldContext(viewerCtx(nil), &graphql.FieldContext{Result: &owner})
		meta := &gqlmodel.UserMetadata{Lang: "ja"}
		res, err := visibility(ctx, meta, func(context.Context) (any, error) { return meta.Lang, nil }, gqlmodel.VisibilityLevelSelf)
		assert.NoError(t, err)
		assert.Zero(t, res)
	})

	t.Run("a non-null object is hidden as an empty object", func(t *testing.T) {
		ctx := graphql.WithFieldContext(viewerCtx(nil), &graphql.FieldContext{Field: graphql.CollectedField{Field: &ast.Field{Definition: &ast.FieldDefinition{Type: ast.NonNullNamedType("UserMetadata", nil)}}}})
		meta := &gqlmodel.UserMetadata{Description: "secret"}
		res, err := visibility(ctx, owner, func(context.Context) (any, error) { return meta, nil }, gqlmodel.VisibilityLevelSelf)
		assert.NoError(t, err)
		assert.Equal(t, &gqlmodel.UserMetadata{}, res)
	})
}
