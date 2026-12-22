package interactor

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/rbac"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeCerbos is a hand-rolled interfaces.Cerbos double so tests can exercise the
// Cerbos-configured branch of permission checks without a gRPC gateway.
type fakeCerbos struct {
	allowed bool
	err     error
}

func (f *fakeCerbos) CheckPermission(context.Context, user.ID, interfaces.CheckPermissionParam) (*interfaces.CheckPermissionResult, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &interfaces.CheckPermissionResult{Allowed: f.allowed}, nil
}

// recordingCerbos is a fakeCerbos variant that records the params it was
// called with, so tests can assert *what* was asked (e.g. the exact action
// requested), not just the outcome.
type recordingCerbos struct {
	allowed bool
	calls   []interfaces.CheckPermissionParam
}

func (r *recordingCerbos) CheckPermission(_ context.Context, _ user.ID, p interfaces.CheckPermissionParam) (*interfaces.CheckPermissionResult, error) {
	r.calls = append(r.calls, p)
	return &interfaces.CheckPermissionResult{Allowed: r.allowed}, nil
}

func TestWorkspace_Create(t *testing.T) {
	ctx := context.Background()

	db := memory.New()
	for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
		_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
	}

	u := user.New().NewID().Name("aaa").Email("aaa@bbb.com").Workspace(id.NewWorkspaceID()).MustBuild()
	_ = db.User.Save(ctx, u)
	workspaceUC := NewWorkspace(db, nil, nil)
	op := &workspace.Operator{User: lo.ToPtr(u.ID())}
	ws, err := workspaceUC.Create(ctx, "alias", "name", "description", u.ID(), false, op)

	assert.NoError(t, err)
	assert.NotNil(t, ws)

	resultWorkspaces, _ := workspaceUC.Fetch(ctx, []workspace.ID{ws.ID()}, &workspace.Operator{
		ReadableWorkspaces: []workspace.ID{ws.ID()},
	})

	assert.NotNil(t, resultWorkspaces)
	assert.NotEmpty(t, resultWorkspaces)
	assert.Equal(t, resultWorkspaces[0].ID(), ws.ID())
	assert.Equal(t, resultWorkspaces[0].Alias(), "alias")
	assert.Equal(t, resultWorkspaces[0].Name(), "name")
	assert.Equal(t, resultWorkspaces[0].Metadata().Description(), "description")
	assert.Equal(t, workspace.IDList{resultWorkspaces[0].ID()}, op.OwningWorkspaces)

	// mock workspace error
	wantErr := errors.New("test")
	memory.SetWorkspaceError(db.Workspace, wantErr)
	workspace2, err := workspaceUC.Create(ctx, "alias2", "name2", "description2", u.ID(), false, op)
	assert.Nil(t, workspace2)
	assert.Equal(t, wantErr, err)
}

func TestWorkspace_Create_FirstUserNotFound(t *testing.T) {
	ctx := context.Background()
	db := memory.New()
	op := &workspace.Operator{User: lo.ToPtr(user.NewID())}

	ws, err := NewWorkspace(db, nil, nil).Create(ctx, "alias", "name", "", user.NewID(), false, op)
	assert.Nil(t, ws)
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func TestWorkspace_Create_SkipOwnerMembership(t *testing.T) {
	ctx := context.Background()

	db := memory.New()
	for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
		_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
	}

	u := user.New().NewID().Name("veda").Email("veda@bbb.com").Workspace(id.NewWorkspaceID()).MustBuild()
	_ = db.User.Save(ctx, u)
	workspaceUC := NewWorkspace(db, nil, nil)
	op := &workspace.Operator{User: lo.ToPtr(u.ID())}

	ws, err := workspaceUC.Create(ctx, "no-owner", "no-owner", "", u.ID(), true, op)
	assert.NoError(t, err)
	assert.NotNil(t, ws)

	// No member was joined, and the operator/permittable were not updated as if
	// the caller now owns this workspace.
	assert.Empty(t, ws.Members().Users())
	assert.Empty(t, op.OwningWorkspaces)

	p, err := db.Permittable.FindByUserID(ctx, u.ID())
	if err == nil {
		for _, wr := range p.WorkspaceRoles() {
			assert.NotEqual(t, ws.ID(), wr.ID())
		}
	} else {
		assert.ErrorIs(t, err, rerror.ErrNotFound)
	}
}

func TestWorkspace_Create_AliasValidation(t *testing.T) {
	ctx := context.Background()

	db := memory.New()
	for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
		_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
	}
	u := user.New().NewID().Name("aaa").Email("aaa@bbb.com").Workspace(id.NewWorkspaceID()).MustBuild()
	_ = db.User.Save(ctx, u)
	workspaceUC := NewWorkspace(db, nil, nil)
	op := &workspace.Operator{User: lo.ToPtr(u.ID())}

	tests := []struct {
		name    string
		alias   string
		wantErr error
	}{
		{name: "empty alias", alias: "", wantErr: user.ErrInvalidAlias},
		{name: "too short (4 chars)", alias: "abcd", wantErr: user.ErrInvalidAlias},
		{name: "too long (33 chars)", alias: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", wantErr: user.ErrInvalidAlias},
		{name: "leading hyphen", alias: "-myalias", wantErr: user.ErrInvalidAlias},
		{name: "trailing hyphen", alias: "myalias-", wantErr: user.ErrInvalidAlias},
		{name: "consecutive hyphens", alias: "my--alias", wantErr: user.ErrInvalidAlias},
		{name: "special characters", alias: "my_alias!", wantErr: user.ErrInvalidAlias},
		{name: "uppercase letters", alias: "MyAlias", wantErr: nil},
		{name: "valid lowercase with hyphens", alias: "my-valid-alias", wantErr: nil},
		{name: "minimum length (5 chars)", alias: "abcde", wantErr: nil},
		{name: "numbers only", alias: "12345", wantErr: nil},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := workspaceUC.Create(ctx, tc.alias, "workspace name", "", u.ID(), false, op)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Nil(t, ws)
			} else {
				assert.NoError(t, err)
				assert.NotNil(t, ws)
			}
		})
	}
}

func TestWorkspace_Update(t *testing.T) {
	ctx := context.Background()

	seedRoles := func(db *repo.Container) {
		for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
			_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
		}
	}

	t.Run("success", func(t *testing.T) {
		t.Run("update all fields", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Original Name").
				Alias("original-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Metadata(workspace.MetadataFrom("original desc", "https://original.com", "", "", "")).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:          wsID,
				Name:        lo.ToPtr("Updated Name"),
				Alias:       lo.ToPtr("updated-alias"),
				Description: lo.ToPtr("updated description"),
				Website:     lo.ToPtr("https://updated.com"),
				PhotoURL:    lo.ToPtr("workspaces/test/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.NoError(t, err)
			assert.NotNil(t, result)
			assert.Equal(t, "Updated Name", result.Name())
			assert.Equal(t, "updated-alias", result.Alias())
			assert.Equal(t, "updated description", result.Metadata().Description())
			assert.Equal(t, "https://updated.com", result.Metadata().Website())
			assert.Equal(t, "workspaces/test/photo.webp", result.Metadata().PhotoURL())

			// Verify persistence
			persisted, err := db.Workspace.FindByID(ctx, wsID)
			assert.NoError(t, err)
			assert.Equal(t, "Updated Name", persisted.Name())
			assert.Equal(t, "updated-alias", persisted.Alias())
		})

		t.Run("update name only", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Original Name").
				Alias("original-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:   wsID,
				Name: lo.ToPtr("New Name"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.NoError(t, err)
			assert.NotNil(t, result)
			assert.Equal(t, "New Name", result.Name())
			assert.Equal(t, "original-alias", result.Alias())
		})

		t.Run("update metadata only", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Test").
				Alias("test-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Metadata(workspace.MetadataFrom("", "", "", "", "")).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:          wsID,
				Description: lo.ToPtr("New description"),
				Website:     lo.ToPtr("https://example.com"),
				PhotoURL:    lo.ToPtr("workspaces/wsid/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.NoError(t, err)
			assert.NotNil(t, result)
			assert.Equal(t, "Test", result.Name())
			assert.Equal(t, "test-alias", result.Alias())
			assert.Equal(t, "New description", result.Metadata().Description())
			assert.Equal(t, "https://example.com", result.Metadata().Website())
			assert.Equal(t, "workspaces/wsid/photo.webp", result.Metadata().PhotoURL())
		})

		t.Run("same alias does not trigger duplicate check", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Test").
				Alias("same-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:    wsID,
				Alias: lo.ToPtr("same-alias"),
				Name:  lo.ToPtr("Updated Name"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.NoError(t, err)
			assert.NotNil(t, result)
			assert.Equal(t, "Updated Name", result.Name())
			assert.Equal(t, "same-alias", result.Alias())
		})
	})

	t.Run("error", func(t *testing.T) {
		t.Run("invalid operator - nil user", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Test").
				Alias("test-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:   wsID,
				Name: lo.ToPtr("New Name"),
			}, &workspace.Operator{
				User: nil,
			})

			assert.ErrorIs(t, err, interfaces.ErrInvalidOperator)
			assert.Nil(t, result)
		})

		t.Run("cannot modify personal workspace", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Personal WS").
				Alias("personal-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(true).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:   wsID,
				Name: lo.ToPtr("New Name"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.ErrorIs(t, err, workspace.ErrCannotModifyPersonalWorkspace)
			assert.Nil(t, result)
		})

		t.Run("operation denied - not owner", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			otherUserID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Test").
				Alias("test-alias").
				Members(map[user.ID]workspace.Member{
					ownerID:     {Role: role.RoleOwner},
					otherUserID: {Role: role.RoleWriter},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:   wsID,
				Name: lo.ToPtr("New Name"),
			}, &workspace.Operator{
				User:               lo.ToPtr(otherUserID),
				WritableWorkspaces: []workspace.ID{wsID},
			})

			assert.ErrorIs(t, err, interfaces.ErrOperationDenied)
			assert.Nil(t, result)
		})

		t.Run("empty name validation error", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Original Name").
				Alias("original-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:   wsID,
				Name: lo.ToPtr("   "),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.ErrorIs(t, err, user.ErrInvalidName)
			assert.Nil(t, result)
		})

		t.Run("alias already exists", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			wsID2 := id.NewWorkspaceID()

			ws := workspace.New().
				ID(wsID).
				Name("Test").
				Alias("test-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			// Create another workspace with the alias we want to use
			other := workspace.New().
				ID(wsID2).
				Name("Other").
				Alias("existing-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, other))

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:    wsID,
				Alias: lo.ToPtr("existing-alias"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.ErrorIs(t, err, interfaces.ErrWorkspaceAliasAlreadyExists)
			assert.Nil(t, result)
		})

		t.Run("workspace not found", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()

			workspaceUC := NewWorkspace(db, nil, nil)
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:   wsID,
				Name: lo.ToPtr("New Name"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})

			assert.ErrorIs(t, err, rerror.ErrNotFound)
			assert.Nil(t, result)
		})

		t.Run("reject full URL in photoURL", func(t *testing.T) {
			db := memory.New()
			seedRoles(db)

			ownerID := id.NewUserID()
			wsID := id.NewWorkspaceID()
			ws := workspace.New().
				ID(wsID).
				Name("Test").
				Alias("test-alias").
				Members(map[user.ID]workspace.Member{
					ownerID: {Role: role.RoleOwner},
				}).
				Personal(false).
				MustBuild()
			assert.NoError(t, db.Workspace.Save(ctx, ws))

			workspaceUC := NewWorkspace(db, nil, nil)

			// Test https URL
			result, err := workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:       wsID,
				PhotoURL: lo.ToPtr("https://example.com/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})
			assert.ErrorIs(t, err, interfaces.ErrInvalidPhotoURL)
			assert.Nil(t, result)

			// Test http URL
			result, err = workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:       wsID,
				PhotoURL: lo.ToPtr("http://example.com/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})
			assert.ErrorIs(t, err, interfaces.ErrInvalidPhotoURL)
			assert.Nil(t, result)

			// Test case-insensitive (HTTPS)
			result, err = workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:       wsID,
				PhotoURL: lo.ToPtr("HTTPS://example.com/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})
			assert.ErrorIs(t, err, interfaces.ErrInvalidPhotoURL)
			assert.Nil(t, result)

			// Test with leading whitespace
			result, err = workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:       wsID,
				PhotoURL: lo.ToPtr("  https://example.com/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})
			assert.ErrorIs(t, err, interfaces.ErrInvalidPhotoURL)
			assert.Nil(t, result)

			// Valid path should succeed
			result, err = workspaceUC.Update(ctx, interfaces.UpdateWorkspaceParam{
				ID:       wsID,
				PhotoURL: lo.ToPtr("workspaces/test/photo.webp"),
			}, &workspace.Operator{
				User:             lo.ToPtr(ownerID),
				OwningWorkspaces: []workspace.ID{wsID},
			})
			assert.NoError(t, err)
			assert.NotNil(t, result)
			assert.Equal(t, "workspaces/test/photo.webp", result.Metadata().PhotoURL())
		})
	})
}

func TestWorkspace_Fetch(t *testing.T) {
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).MustBuild()

	u := user.New().NewID().Name("aaa").Email("aaa@bbb.com").Workspace(id1).MustBuild()
	op := &workspace.Operator{
		User:               lo.ToPtr(u.ID()),
		ReadableWorkspaces: []workspace.ID{id1, id2},
	}

	tests := []struct {
		name  string
		seeds workspace.List
		args  struct {
			ids      []workspace.ID
			operator *workspace.Operator
		}
		want             workspace.List
		mockWorkspaceErr bool
		wantErr          error
	}{
		{
			name:  "Fetch 1 of 2",
			seeds: workspace.List{w1, w2},
			args: struct {
				ids      []workspace.ID
				operator *workspace.Operator
			}{
				ids:      []workspace.ID{id1},
				operator: op,
			},
			want:    workspace.List{w1},
			wantErr: nil,
		},
		{
			name:  "Fetch 2 of 2",
			seeds: workspace.List{w1, w2},
			args: struct {
				ids      []workspace.ID
				operator *workspace.Operator
			}{
				ids:      []workspace.ID{id1, id2},
				operator: op,
			},
			want:    workspace.List{w1, w2},
			wantErr: nil,
		},
		{
			name:  "Fetch 1 of 0",
			seeds: workspace.List{},
			args: struct {
				ids      []workspace.ID
				operator *workspace.Operator
			}{
				ids:      []workspace.ID{id1},
				operator: op,
			},
			want:    nil,
			wantErr: nil,
		},
		{
			name:  "Fetch 2 of 0",
			seeds: workspace.List{},
			args: struct {
				ids      []workspace.ID
				operator *workspace.Operator
			}{
				ids:      []workspace.ID{id1, id2},
				operator: op,
			},
			want:    nil,
			wantErr: nil,
		},
		{
			name:             "mock error",
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			// t.Parallel()

			ctx := context.Background()
			db := memory.New()
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.Fetch(ctx, tc.args.ids, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWorkspace_Fetch_TooManyIDs(t *testing.T) {
	ctx := context.Background()
	db := memory.New()
	workspaceUC := NewWorkspace(db, nil, nil)

	ids := make([]workspace.ID, maxFetchWorkspaceIDs+1)
	for i := range ids {
		ids[i] = id.NewWorkspaceID()
	}

	got, err := workspaceUC.Fetch(ctx, ids, &workspace.Operator{})
	assert.Nil(t, got)
	assert.ErrorIs(t, err, interfaces.ErrTooManyWorkspaceIDs)
}

func TestWorkspace_FindByIntegrations(t *testing.T) {
	ctx := context.Background()
	uid := id.NewUserID()
	iid1, iid2, iidOther := id.NewIntegrationID(), id.NewIntegrationID(), id.NewIntegrationID()
	member := workspace.Member{Role: role.RoleReader, InvitedBy: uid}
	newWS := func(ints map[id.IntegrationID]workspace.Member) *workspace.Workspace {
		return workspace.New().NewID().Name("ws").
			Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).
			Integrations(ints).MustBuild()
	}
	wsA := newWS(map[id.IntegrationID]workspace.Member{iid1: member})               // iid1
	wsB := newWS(map[id.IntegrationID]workspace.Member{iid1: member, iid2: member}) // iid1 + iid2
	wsC := newWS(map[id.IntegrationID]workspace.Member{iid2: member})               // iid2, not readable by the user
	wsDisabled := newWS(map[id.IntegrationID]workspace.Member{iid1: {Role: role.RoleWriter, InvitedBy: uid, Disabled: true}})
	wsDeleted := workspace.New().NewID().Name("deleted").DeletedAt(lo.ToPtr(time.Now())).
		Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).
		Integrations(map[id.IntegrationID]workspace.Member{iid1: member}).MustBuild()
	wsOther := newWS(map[id.IntegrationID]workspace.Member{iidOther: member})
	seeds := workspace.List{wsA, wsB, wsC, wsDisabled, wsDeleted, wsOther}

	userOp := &workspace.Operator{
		User:               &uid,
		ReadableWorkspaces: id.WorkspaceIDList{wsA.ID(), wsB.ID(), wsDisabled.ID(), wsDeleted.ID(), wsOther.ID()},
	}
	// A service caller's operator lists the workspaces where its own
	// integration is a member (generateServiceOperator).
	serviceOp := &workspace.Operator{
		Integration:        &iid2,
		ReadableWorkspaces: id.WorkspaceIDList{wsB.ID(), wsC.ID()},
	}

	tests := []struct {
		name     string
		ids      workspace.IntegrationIDList
		operator *workspace.Operator
		want     workspace.List
	}{
		{
			name:     "user: one integration, including a disabled membership, excluding deleted",
			ids:      workspace.IntegrationIDList{iid1},
			operator: userOp,
			want:     workspace.List{wsA, wsB, wsDisabled},
		},
		{
			name:     "user: several integrations, deduplicated, unreadable dropped",
			ids:      workspace.IntegrationIDList{iid1, iid2},
			operator: userOp,
			want:     workspace.List{wsA, wsB, wsDisabled},
		},
		{
			name:     "user: integration with no workspace",
			ids:      workspace.IntegrationIDList{id.NewIntegrationID()},
			operator: userOp,
			want:     workspace.List{},
		},
		{
			name:     "service: its own integration",
			ids:      workspace.IntegrationIDList{iid2},
			operator: serviceOp,
			want:     workspace.List{wsB, wsC},
		},
		{
			name:     "service: another integration sees only shared workspaces",
			ids:      workspace.IntegrationIDList{iid1},
			operator: serviceOp,
			want:     workspace.List{wsB},
		},
		{
			name:     "service: an unrelated integration sees nothing",
			ids:      workspace.IntegrationIDList{iidOther},
			operator: serviceOp,
			want:     workspace.List{},
		},
		{
			name:     "no operator sees nothing",
			ids:      workspace.IntegrationIDList{iid1},
			operator: nil,
			want:     workspace.List{},
		},
		{
			name:     "empty id list",
			ids:      workspace.IntegrationIDList{},
			operator: userOp,
			want:     workspace.List{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := memory.New()
			for _, w := range seeds {
				require.NoError(t, db.Workspace.Save(ctx, w))
			}
			got, err := NewWorkspace(db, nil, nil).FindByIntegrations(ctx, tc.ids, tc.operator)
			assert.NoError(t, err)
			assert.ElementsMatch(t, tc.want.IDs(), workspace.List(got).IDs())
		})
	}
}

func TestWorkspace_FindByIntegrations_RepoError(t *testing.T) {
	db := memory.New()
	wantErr := errors.New("test")
	memory.SetWorkspaceError(db.Workspace, wantErr)
	uid := id.NewUserID()

	got, err := NewWorkspace(db, nil, nil).FindByIntegrations(context.Background(), workspace.IntegrationIDList{id.NewIntegrationID()}, &workspace.Operator{User: &uid})
	assert.Nil(t, got)
	assert.Equal(t, wantErr, err)
}

func TestWorkspace_FindByIntegrations_TooManyIDs(t *testing.T) {
	ids := make(workspace.IntegrationIDList, maxFindByIntegrationIDs+1)
	for i := range ids {
		ids[i] = id.NewIntegrationID()
	}
	uid := id.NewUserID()

	got, err := NewWorkspace(memory.New(), nil, nil).FindByIntegrations(context.Background(), ids, &workspace.Operator{User: &uid})
	assert.Nil(t, got)
	assert.ErrorIs(t, err, interfaces.ErrTooManyIntegrationIDs)
}

func TestWorkspace_FindByIntegrations_RepeatedIDsCountOnce(t *testing.T) {
	ctx := context.Background()
	uid, iid := id.NewUserID(), id.NewIntegrationID()
	w := workspace.New().NewID().
		Members(map[user.ID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).
		Integrations(map[workspace.IntegrationID]workspace.Member{iid: {Role: role.RoleReader, InvitedBy: uid}}).
		MustBuild()
	r := memory.New()
	require.NoError(t, r.Workspace.Save(ctx, w))

	ids := make(workspace.IntegrationIDList, maxFindByIntegrationIDs+1)
	for i := range ids {
		ids[i] = iid
	}
	got, err := NewWorkspace(r, nil, nil).FindByIntegrations(ctx, ids, &workspace.Operator{User: &uid, OwningWorkspaces: workspace.IDList{w.ID()}})
	require.NoError(t, err)
	assert.Equal(t, []workspace.ID{w.ID()}, got.IDs())
}

func TestWorkspace_FindByUser(t *testing.T) {
	userID := id.NewUserID()
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Members(map[user.ID]workspace.Member{userID: {Role: role.RoleReader}}).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).MustBuild()

	u := user.New().NewID().Name("aaa").Email("aaa@bbb.com").Workspace(id1).MustBuild()
	op := &workspace.Operator{
		User:               lo.ToPtr(u.ID()),
		ReadableWorkspaces: []workspace.ID{id1, id2},
	}

	tests := []struct {
		name  string
		seeds workspace.List
		args  struct {
			userID   user.ID
			operator *workspace.Operator
		}
		want             workspace.List
		mockWorkspaceErr bool
		wantErr          error
	}{
		{
			name:  "Fetch 1 of 2",
			seeds: workspace.List{w1, w2},
			args: struct {
				userID   user.ID
				operator *workspace.Operator
			}{
				userID:   userID,
				operator: op,
			},
			want:    workspace.List{w1},
			wantErr: nil,
		},
		{
			name:  "Fetch 1 of 0",
			seeds: workspace.List{},
			args: struct {
				userID   user.ID
				operator *workspace.Operator
			}{
				userID:   userID,
				operator: op,
			},
			want:    nil,
			wantErr: rerror.ErrNotFound,
		},
		{
			name:  "Fetch 0 of 1",
			seeds: workspace.List{w2},
			args: struct {
				userID   user.ID
				operator *workspace.Operator
			}{
				userID:   userID,
				operator: op,
			},
			want:    nil,
			wantErr: rerror.ErrNotFound,
		},
		{
			name:             "mock error",
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.FindByUser(ctx, tc.args.userID, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWorkspace_Remove(t *testing.T) {
	userID := id.NewUserID()
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).Name("W2").MustBuild()
	id3 := id.NewWorkspaceID()
	w3 := workspace.New().ID(id3).Name("W3").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleReader}}).MustBuild()
	id4 := id.NewWorkspaceID()
	w4 := workspace.New().ID(id4).Name("W4").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(true).MustBuild()
	id5 := id.NewWorkspaceID()
	id6 := id.NewWorkspaceID()

	op := &workspace.Operator{
		User:               &userID,
		ReadableWorkspaces: []workspace.ID{id1, id2, id3},
		OwningWorkspaces:   []workspace.ID{id1, id4, id5, id6},
	}

	tests := []struct {
		name  string
		seeds workspace.List
		args  struct {
			wId      workspace.ID
			operator *workspace.Operator
		}
		wantErr          error
		mockWorkspaceErr bool
		want             *workspace.Workspace
	}{
		{
			name:  "Remove 1",
			seeds: workspace.List{w1, w2},
			args: struct {
				wId      workspace.ID
				operator *workspace.Operator
			}{
				wId:      id1,
				operator: op,
			},
			wantErr: nil,
			want:    nil,
		},
		{
			name:  "Update 2",
			seeds: workspace.List{w1, w2},
			args: struct {
				wId      workspace.ID
				operator *workspace.Operator
			}{
				wId:      id2,
				operator: op,
			},
			wantErr: interfaces.ErrOperationDenied,
			want:    w2,
		},
		{
			name:  "Update 3",
			seeds: workspace.List{w3},
			args: struct {
				wId      workspace.ID
				operator *workspace.Operator
			}{
				wId:      id3,
				operator: op,
			},
			wantErr: interfaces.ErrOperationDenied,
			want:    w3,
		},
		{
			name:  "Remove 4",
			seeds: workspace.List{w4},
			args: struct {
				wId      workspace.ID
				operator *workspace.Operator
			}{
				wId:      id4,
				operator: op,
			},
			wantErr: workspace.ErrCannotModifyPersonalWorkspace,
			want:    w4,
		},
		{
			name: "mock workspace error",
			args: struct {
				wId      workspace.ID
				operator *workspace.Operator
			}{
				wId:      id5,
				operator: op,
			},
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
				_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
			}
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, nil, nil)
			err := workspaceUC.Remove(ctx, tc.args.wId, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}

			assert.NoError(t, err)
			got, err := db.Workspace.FindByID(ctx, tc.args.wId)
			if tc.want == nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestWorkspace_AddMember(t *testing.T) {
	userID := id.NewUserID()
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).Name("W2").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id3 := id.NewWorkspaceID()
	w3 := workspace.New().ID(id3).Name("W3").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(true).MustBuild()
	id4 := id.NewWorkspaceID()
	w4 := workspace.New().ID(id4).Name("W4").Members(map[user.ID]workspace.Member{id.NewUserID(): {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id5 := id.NewWorkspaceID()
	w5 := workspace.New().ID(id5).Name("W5").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()

	u := user.New().NewID().Name("aaa").Email("a@b.c").MustBuild()

	op := &workspace.Operator{
		User:               &userID,
		ReadableWorkspaces: []workspace.ID{id1, id2},
		OwningWorkspaces:   []workspace.ID{id1, id2, id3, id5},
	}

	tests := []struct {
		name       string
		seeds      workspace.List
		usersSeeds []*user.User
		enforcer   WorkspaceMemberCountEnforcer
		args       struct {
			wId      workspace.ID
			users    map[user.ID]role.RoleType
			operator *workspace.Operator
		}
		wantErr          error
		mockWorkspaceErr bool
		want             *workspace.Members
	}{
		{
			name:       "add a member",
			seeds:      workspace.List{w2},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: w2.ID(),
				users: map[user.ID]role.RoleType{
					u.ID(): role.RoleReader,
				},
				operator: op,
			},
			wantErr: nil,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID: {Role: role.RoleOwner},
				u.ID(): {Role: role.RoleReader, InvitedBy: userID}, // added
			}, nil, false),
		},
		{
			name:       "owner adds a member as a second owner",
			seeds:      workspace.List{w5},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: w5.ID(),
				users: map[user.ID]role.RoleType{
					u.ID(): role.RoleOwner,
				},
				operator: op,
			},
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID: {Role: role.RoleOwner},
				u.ID(): {Role: role.RoleOwner, InvitedBy: userID},
			}, nil, false),
		},
		{
			name:       "add a non existing member",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: w1.ID(),
				users: map[user.ID]role.RoleType{
					id.NewUserID(): role.RoleReader,
				},
				operator: op,
			},
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID: {Role: role.RoleOwner},
			}, nil, false),
		},
		{
			name:       "add a mamber to personal workspace",
			seeds:      workspace.List{w3},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: w3.ID(),
				users: map[user.ID]role.RoleType{
					u.ID(): role.RoleReader,
				},
				operator: op,
			},
			wantErr: workspace.ErrCannotModifyPersonalWorkspace,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID: {Role: role.RoleOwner},
			}, map[id.IntegrationID]workspace.Member{}, true),
		},
		{
			name:       "add member but enforcer rejects",
			seeds:      workspace.List{w2},
			usersSeeds: []*user.User{u},
			enforcer: func(_ context.Context, _ *workspace.Workspace, _ user.List, _ *workspace.Operator) error {
				return errors.New("test")
			},
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: w2.ID(),
				users: map[user.ID]role.RoleType{
					u.ID(): role.RoleReader,
				},
				operator: op,
			},
			wantErr: errors.New("test"),
		},
		{
			name:  "op denied",
			seeds: workspace.List{w4},
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: id4,
				users: map[user.ID]role.RoleType{
					id.NewUserID(): role.RoleReader,
				},
				operator: op,
			},
			wantErr:          interfaces.ErrOperationDenied,
			mockWorkspaceErr: false,
		},
		{
			name: "mock error",
			args: struct {
				wId      workspace.ID
				users    map[user.ID]role.RoleType
				operator *workspace.Operator
			}{
				wId: id3,
				users: map[user.ID]role.RoleType{
					u.ID(): role.RoleReader,
				},
				operator: op,
			},
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
				_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
			}
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			for _, p := range tc.usersSeeds {
				err := db.User.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, tc.enforcer, nil)

			got, err := workspaceUC.AddUserMember(ctx, tc.args.wId, tc.args.users, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assertMembers(t, tc.want, got.Members())

			got, err = db.Workspace.FindByID(ctx, tc.args.wId)
			if tc.want == nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assertMembers(t, tc.want, got.Members())
		})
	}
}

func TestWorkspace_AddIntegrationMember(t *testing.T) {
	userID := id.NewUserID()
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id2 := id.NewWorkspaceID()
	id3 := id.NewWorkspaceID()
	u := user.New().NewID().Name("aaa").Email("a@b.c").MustBuild()

	op := &workspace.Operator{
		User:               &userID,
		ReadableWorkspaces: []workspace.ID{id1, id2},
		OwningWorkspaces:   []workspace.ID{id1, id2, id3},
	}

	iid1 := id.NewIntegrationID()

	tests := []struct {
		name       string
		seeds      workspace.List
		usersSeeds []*user.User
		args       struct {
			wId           workspace.ID
			integrationID id.IntegrationID
			role          role.RoleType
			operator      *workspace.Operator
		}
		wantErr          error
		mockWorkspaceErr bool
		want             []id.IntegrationID
	}{
		{
			name:       "add non existing",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u},
			args: struct {
				wId           workspace.ID
				integrationID id.IntegrationID
				role          role.RoleType
				operator      *workspace.Operator
			}{
				wId:           id1,
				integrationID: iid1,
				role:          role.RoleReader,
				operator:      op,
			},
			want: []id.IntegrationID{iid1},
		},
		{
			name: "mock error",
			args: struct {
				wId           workspace.ID
				integrationID id.IntegrationID
				role          role.RoleType
				operator      *workspace.Operator
			}{
				wId:           id1,
				integrationID: iid1,
				role:          role.RoleReader,
				operator:      op,
			},
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			for _, p := range tc.usersSeeds {
				err := db.User.Save(ctx, p)
				assert.NoError(t, err)
			}

			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.AddIntegrationMember(ctx, tc.args.wId, tc.args.integrationID, tc.args.role, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.want, got.Members().IntegrationIDs())
		})
	}
}

func TestWorkspace_RemoveMember(t *testing.T) {
	userID := id.NewUserID()
	u := user.New().NewID().Name("aaa").Email("a@b.c").MustBuild()
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).Name("W2").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}).Personal(false).MustBuild()
	id3 := id.NewWorkspaceID()
	w3 := workspace.New().ID(id3).Name("W3").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(true).MustBuild()
	id4 := id.NewWorkspaceID()
	w4 := workspace.New().ID(id4).Name("W4").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()

	op := &workspace.Operator{
		User:                   &userID,
		ReadableWorkspaces:     []workspace.ID{id1, id2},
		OwningWorkspaces:       []workspace.ID{id1, id4},
		MaintainableWorkspaces: []workspace.ID{id2, id3, id4},
	}

	tests := []struct {
		name       string
		seeds      workspace.List
		usersSeeds []*user.User
		args       struct {
			wId      workspace.ID
			uId      user.ID
			operator *workspace.Operator
		}
		wantErr          error
		mockWorkspaceErr bool
		want             *workspace.Members
	}{
		{
			name:       "Remove non existing",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				operator *workspace.Operator
			}{
				wId:      id1,
				uId:      id.NewUserID(),
				operator: op,
			},
			wantErr: workspace.ErrTargetUserNotInTheWorkspace,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, map[id.IntegrationID]workspace.Member{}, false),
		},
		{
			name:       "Remove",
			seeds:      workspace.List{w2},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				operator *workspace.Operator
			}{
				wId:      id2,
				uId:      u.ID(),
				operator: op,
			},
			wantErr: nil,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, nil, false),
		},
		{
			name:       "Remove personal workspace",
			seeds:      workspace.List{w3},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				operator *workspace.Operator
			}{
				wId:      id3,
				uId:      userID,
				operator: op,
			},
			wantErr: workspace.ErrCannotModifyPersonalWorkspace,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, map[id.IntegrationID]workspace.Member{}, false),
		},
		{
			name:       "sole owner cannot leave",
			seeds:      workspace.List{w4},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				operator *workspace.Operator
			}{
				wId:      id4,
				uId:      userID,
				operator: op,
			},
			wantErr: interfaces.ErrOwnerCannotLeaveTheWorkspace,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, map[id.IntegrationID]workspace.Member{}, false),
		},
		{
			name: "mock error",
			args: struct {
				wId      workspace.ID
				uId      user.ID
				operator *workspace.Operator
			}{
				wId:      id1,
				uId:      userID,
				operator: op,
			},
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
				_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
			}
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			for _, p := range tc.usersSeeds {
				err := db.User.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.RemoveUserMember(ctx, tc.args.wId, tc.args.uId, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assertMembers(t, tc.want, got.Members())

			got, err = db.Workspace.FindByID(ctx, tc.args.wId)
			if tc.want == nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assertMembers(t, tc.want, got.Members())
		})
	}
}

func TestWorkspace_RemoveMultipleMembers(t *testing.T) {
	userID := id.NewUserID()
	userID2 := id.NewUserID()
	userID3 := id.NewUserID()
	userID4 := id.NewUserID()
	u := user.New().ID(userID).Name("aaa").Email("a@b.c").MustBuild()
	u2 := user.New().ID(userID2).Name("bbb").Email("b@b.c").MustBuild()
	u3 := user.New().ID(userID3).Name("ccc").Email("c@b.c").MustBuild()
	u4 := user.New().ID(userID4).Name("ddd").Email("d@b.c").MustBuild()

	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Name("W1").
		Members(map[user.ID]workspace.Member{
			userID:  {Role: role.RoleOwner},
			userID2: {Role: role.RoleReader},
			userID3: {Role: role.RoleReader},
			userID4: {Role: role.RoleReader},
		}).Personal(false).MustBuild()

	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).Name("W2").
		Members(map[user.ID]workspace.Member{
			userID:  {Role: role.RoleOwner},
			userID2: {Role: role.RoleReader},
		}).Personal(true).MustBuild()

	id3 := id.NewWorkspaceID()
	w3 := workspace.New().ID(id3).Name("W3").
		Members(map[user.ID]workspace.Member{
			userID:  {Role: role.RoleOwner},
			userID2: {Role: role.RoleReader},
		}).Personal(false).MustBuild()

	id4 := id.NewWorkspaceID()
	w4 := workspace.New().ID(id4).Name("W4").
		Members(map[user.ID]workspace.Member{
			userID:  {Role: role.RoleOwner},
			userID2: {Role: role.RoleReader},
		}).Personal(false).MustBuild()

	op := &workspace.Operator{
		User:               &userID,
		ReadableWorkspaces: []workspace.ID{id1},
		OwningWorkspaces:   []workspace.ID{id1, id2, id3, id4},
	}

	tests := []struct {
		name       string
		seeds      workspace.List
		usersSeeds []*user.User
		args       struct {
			wId      workspace.ID
			uIds     workspace.UserIDList
			operator *workspace.Operator
		}
		wantErr          error
		mockWorkspaceErr bool
		want             *workspace.Members
	}{
		{
			name:       "Remove non existing",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id1,
				uIds:     workspace.UserIDList{id.NewUserID()},
				operator: op,
			},
			wantErr: workspace.ErrTargetUserNotInTheWorkspace,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, map[id.IntegrationID]workspace.Member{}, false),
		},
		{
			name:       "Remove multiple existing members",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u, u2, u3, u4},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id1,
				uIds:     workspace.UserIDList{userID2, userID3},
				operator: op,
			},
			wantErr: nil,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID:  {Role: role.RoleOwner},
				userID4: {Role: role.RoleReader},
			}, nil, false),
		},
		{
			name:       "Invalid Operator",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u, u2, u3, u4},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id1,
				uIds:     workspace.UserIDList{userID2, userID3},
				operator: &workspace.Operator{},
			},
			wantErr: interfaces.ErrInvalidOperator,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID:  {Role: role.RoleOwner},
				userID4: {Role: role.RoleReader},
			}, nil, false),
		},
		{
			name:       "Operation Denied",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u, u2, u3, u4},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:  id1,
				uIds: workspace.UserIDList{userID2},
				operator: &workspace.Operator{
					User:               &userID3,
					ReadableWorkspaces: []workspace.ID{id1},
				},
			},
			wantErr: interfaces.ErrOperationDenied,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID:  {Role: role.RoleOwner},
				userID3: {Role: role.RoleReader},
				userID4: {Role: role.RoleReader},
			}, nil, false),
		},
		{
			name:       "Remove multiple members, cannot remove from personal workspace",
			seeds:      workspace.List{w2},
			usersSeeds: []*user.User{u, u2},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id2,
				uIds:     workspace.UserIDList{userID, userID2},
				operator: op,
			},
			wantErr: workspace.ErrCannotModifyPersonalWorkspace,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID:  {Role: role.RoleOwner},
				userID2: {Role: role.RoleReader},
			}, nil, false),
		},
		{
			name:       "Remove multiple members, cannot remove owner",
			seeds:      workspace.List{w3},
			usersSeeds: []*user.User{u, u2},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id3,
				uIds:     workspace.UserIDList{userID, userID2},
				operator: op,
			},
			wantErr: interfaces.ErrOwnerCannotLeaveTheWorkspace,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID:  {Role: role.RoleOwner},
				userID2: {Role: role.RoleReader},
			}, nil, false),
		},
		{
			name:       "Remove multiple members, empty user id list",
			seeds:      workspace.List{w4},
			usersSeeds: []*user.User{u, u2},
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id4,
				uIds:     workspace.UserIDList{},
				operator: op,
			},
			wantErr: workspace.ErrNoSpecifiedUsers,
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{
				userID:  {Role: role.RoleOwner},
				userID2: {Role: role.RoleReader},
			}, nil, false),
		},
		{
			name: "mock error",
			args: struct {
				wId      workspace.ID
				uIds     workspace.UserIDList
				operator *workspace.Operator
			}{
				wId:      id1,
				uIds:     workspace.UserIDList{userID2, userID3},
				operator: op,
			},
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
				_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
			}
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			for _, p := range tc.usersSeeds {
				err := db.User.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.RemoveMultipleUserMembers(ctx, tc.args.wId, tc.args.uIds, tc.args.operator)
			if tc.wantErr != nil {
				assert.ErrorIs(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assertMembers(t, tc.want, got.Members())

			got, err = db.Workspace.FindByID(ctx, tc.args.wId)
			if tc.want == nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assertMembers(t, tc.want, got.Members())
		})
	}
}

func TestWorkspace_UpdateMember(t *testing.T) {
	userID := id.NewUserID()
	u := user.New().NewID().Name("aaa").Email("a@b.c").MustBuild()
	id1 := id.NewWorkspaceID()
	w1 := workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(false).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).Name("W2").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}).Personal(false).MustBuild()
	id3 := id.NewWorkspaceID()
	w3 := workspace.New().ID(id3).Name("W3").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Personal(true).MustBuild()
	id4 := id.NewWorkspaceID()
	w4 := workspace.New().ID(id4).Name("W4").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}).Personal(false).MustBuild()
	id5 := id.NewWorkspaceID()
	w5 := workspace.New().ID(id5).Name("W5").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}).Personal(false).MustBuild()
	id6 := id.NewWorkspaceID()
	w6 := workspace.New().ID(id6).Name("W6").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}).Personal(false).MustBuild()
	id7 := id.NewWorkspaceID()
	w7 := workspace.New().ID(id7).Name("W7").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleMaintainer}}).Personal(false).MustBuild()
	id8 := id.NewWorkspaceID()
	w8 := workspace.New().ID(id8).Name("W8").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}).Personal(false).MustBuild()

	op := &workspace.Operator{
		User:               &userID,
		ReadableWorkspaces: []workspace.ID{id1, id2},
		OwningWorkspaces:   []workspace.ID{id1, id2, id3, id4, id5, id6, id8},
	}

	tests := []struct {
		name       string
		seeds      workspace.List
		usersSeeds []*user.User
		args       struct {
			wId      workspace.ID
			uId      user.ID
			role     role.RoleType
			operator *workspace.Operator
		}
		wantErr          error
		mockWorkspaceErr bool
		want             *workspace.Members
	}{
		{
			name:       "Update non existing",
			seeds:      workspace.List{w1},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id1,
				uId:      id.NewUserID(),
				role:     role.RoleWriter,
				operator: op,
			},
			wantErr: workspace.ErrTargetUserNotInTheWorkspace,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, map[id.IntegrationID]workspace.Member{}, false),
		},
		{
			name:       "Update",
			seeds:      workspace.List{w2},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id2,
				uId:      u.ID(),
				role:     role.RoleWriter,
				operator: op,
			},
			wantErr: nil,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleWriter}}, nil, false),
		},
		{
			name:       "Update personal workspace",
			seeds:      workspace.List{w3},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id3,
				uId:      userID,
				role:     role.RoleReader,
				operator: op,
			},
			wantErr: workspace.ErrCannotModifyPersonalWorkspace,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}, map[id.IntegrationID]workspace.Member{}, true),
		},
		{
			name:       "sole owner cannot demote themselves",
			seeds:      workspace.List{w4},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id4,
				uId:      userID,
				role:     role.RoleReader,
				operator: op,
			},
			wantErr: interfaces.ErrCannotChangeOwnerRole,
			want:    workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}, nil, false),
		},
		{
			name:       "owner setting their own role to owner is a no-op",
			seeds:      workspace.List{w5},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id5,
				uId:      userID,
				role:     role.RoleOwner,
				operator: op,
			},
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleReader}}, nil, false),
		},
		{
			name:       "owner grants owner to another member",
			seeds:      workspace.List{w8},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id8,
				uId:      u.ID(),
				role:     role.RoleOwner,
				operator: op,
			},
			want: workspace.NewMembersWith(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}, u.ID(): {Role: role.RoleOwner}}, nil, false),
		},
		{
			name:       "Non-owner (writer) cannot edit member roles — denied before self-promote check",
			seeds:      workspace.List{w6},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:  id6,
				uId:  u.ID(),
				role: role.RoleWriter,
				operator: &workspace.Operator{
					User:               lo.ToPtr(u.ID()),
					ReadableWorkspaces: []workspace.ID{id6},
					WritableWorkspaces: []workspace.ID{id6},
				},
			},
			// Writers no longer bypass checkOwnerLikePermission; edit_member
			// requires maintainer/owner per the RBAC matrix. Without Cerbos, the
			// fallback returns ErrOperationDenied.
			wantErr: interfaces.ErrOperationDenied,
		},
		{
			name:       "Non-owner (writer) cannot self-demote — edit_member requires maintainer/owner",
			seeds:      workspace.List{w7},
			usersSeeds: []*user.User{u},
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:  id7,
				uId:  u.ID(),
				role: role.RoleWriter,
				operator: &workspace.Operator{
					User:               lo.ToPtr(u.ID()),
					ReadableWorkspaces: []workspace.ID{id7},
					WritableWorkspaces: []workspace.ID{id7},
				},
			},
			// Writers no longer bypass checkOwnerLikePermission; even self-demotion
			// requires maintainer/owner permission per the RBAC matrix. Without
			// Cerbos, the fallback returns ErrOperationDenied.
			wantErr: interfaces.ErrOperationDenied,
		},
		{
			name: "mock error",
			args: struct {
				wId      workspace.ID
				uId      user.ID
				role     role.RoleType
				operator *workspace.Operator
			}{
				wId:      id3,
				operator: op,
			},
			wantErr:          errors.New("test"),
			mockWorkspaceErr: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
				_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
			}
			if tc.mockWorkspaceErr {
				memory.SetWorkspaceError(db.Workspace, tc.wantErr)
			}
			for _, p := range tc.seeds {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			for _, p := range tc.usersSeeds {
				err := db.User.Save(ctx, p)
				assert.NoError(t, err)
			}
			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.UpdateUserMember(ctx, tc.args.wId, tc.args.uId, tc.args.role, tc.args.operator)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assertMembers(t, tc.want, got.Members())

			got, err = db.Workspace.FindByID(ctx, tc.args.wId)
			if tc.want == nil {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assertMembers(t, tc.want, got.Members())
		})
	}
}

func TestWorkspace_RemoveIntegrations(t *testing.T) {
	userID := id.NewUserID()
	id1 := id.NewWorkspaceID()
	iid1 := id.NewIntegrationID()
	iid2 := id.NewIntegrationID()
	iid3 := id.NewIntegrationID()
	w1 := workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).
		Integrations(map[workspace.IntegrationID]workspace.Member{
			iid1: {Role: role.RoleOwner},
		}).MustBuild()
	id2 := id.NewWorkspaceID()
	w2 := workspace.New().ID(id2).Name("W2").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).
		Integrations(map[workspace.IntegrationID]workspace.Member{
			iid1: {Role: role.RoleReader},
			iid2: {Role: role.RoleMaintainer},
		}).MustBuild()
	w3 := workspace.New().ID(id2).Name("W3").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).
		Integrations(map[workspace.IntegrationID]workspace.Member{
			iid1: {Role: role.RoleReader},
			iid2: {Role: role.RoleMaintainer},
		}).MustBuild()
	id3 := id.NewWorkspaceID()
	u := user.New().NewID().Name("aaa").Email("a@b.c").MustBuild()

	op := &workspace.Operator{
		User:               &userID,
		ReadableWorkspaces: []workspace.ID{id1, id2},
		OwningWorkspaces:   []workspace.ID{id1, id2, id3},
	}

	opEmpty := &workspace.Operator{}

	type args struct {
		ctx  context.Context
		wId  workspace.ID
		iIds workspace.IntegrationIDList
		op   *workspace.Operator
	}

	type seeds struct {
		wList []*workspace.Workspace
		uList []*user.User
	}

	tests := []struct {
		name    string
		args    args
		seeds   seeds
		want    *workspace.Workspace
		wantErr error
	}{
		{
			name: "Remove integration from workspace",
			args: args{
				ctx:  context.Background(),
				wId:  id1,
				iIds: workspace.IntegrationIDList{iid1},
				op:   op,
			},
			seeds: seeds{
				wList: []*workspace.Workspace{w1},
				uList: []*user.User{u},
			},
			want:    workspace.New().ID(id1).Name("W1").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).Integrations(map[workspace.IntegrationID]workspace.Member{}).MustBuild(),
			wantErr: nil,
		},
		{
			name: "Remove multiple integrations from workspace",
			args: args{
				ctx:  context.Background(),
				wId:  id2,
				iIds: workspace.IntegrationIDList{iid1, iid2},
				op:   op,
			},
			seeds: seeds{
				wList: []*workspace.Workspace{w2},
				uList: []*user.User{u},
			},
			want: workspace.New().ID(id2).Name("W2").Members(map[user.ID]workspace.Member{userID: {Role: role.RoleOwner}}).
				Integrations(map[workspace.IntegrationID]workspace.Member{}).MustBuild(),
			wantErr: nil,
		},
		{
			name: "Partial remove integrations from workspace not allowed",
			args: args{
				ctx:  context.Background(),
				wId:  id2,
				iIds: workspace.IntegrationIDList{iid1, iid2, iid3},
				op:   op,
			},
			seeds: seeds{
				wList: []*workspace.Workspace{w3},
				uList: []*user.User{u},
			},
			want:    w3,
			wantErr: fmt.Errorf("%w: %v", workspace.ErrTargetUserNotInTheWorkspace, []workspace.IntegrationID{iid3}),
		},
		{
			name: "invalid operator",
			args: args{
				ctx:  context.Background(),
				wId:  id1,
				iIds: workspace.IntegrationIDList{iid1},
				op:   opEmpty,
			},
			want:    nil,
			wantErr: interfaces.ErrInvalidOperator,
		},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			db := memory.New()
			for _, p := range tc.seeds.wList {
				err := db.Workspace.Save(ctx, p)
				assert.NoError(t, err)
			}
			for _, p := range tc.seeds.uList {
				err := db.User.Save(ctx, p)
				assert.NoError(t, err)
			}

			workspaceUC := NewWorkspace(db, nil, nil)

			got, err := workspaceUC.RemoveIntegrations(ctx, tc.args.wId, tc.args.iIds, tc.args.op)
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			assert.NoError(t, err)
			assert.NotNil(t, got)
			assert.Equal(t, tc.want.ID(), got.ID())
			assert.Equal(t, tc.want.Name(), got.Name())
			assertMembers(t, tc.want.Members(), got.Members())
			assert.NotZero(t, got.UpdatedAt(), "updatedAt should be set")
		})
	}
}

func TestWorkspace_AddUserMember_PermittableSync(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	seedDB := func() *repo.Container {
		db := memory.New()
		for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
			_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
		}
		return db
	}

	findRole := func(db *repo.Container, name role.RoleType) *role.Role {
		r, err := db.Role.FindByName(ctx, string(name))
		if err != nil {
			panic(err)
		}
		return r
	}

	t.Run("creates permittables for added users", func(t *testing.T) {
		t.Parallel()
		db := seedDB()

		ownerID := id.NewUserID()
		wsID := id.NewWorkspaceID()
		ws := workspace.New().ID(wsID).Name("ws").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(false).MustBuild()
		_ = db.Workspace.Save(ctx, ws)

		u1 := user.New().NewID().Name("u1").Email("u1@test.com").MustBuild()
		u2 := user.New().NewID().Name("u2").Email("u2@test.com").MustBuild()
		_ = db.User.Save(ctx, u1)
		_ = db.User.Save(ctx, u2)

		op := &workspace.Operator{
			User:             &ownerID,
			OwningWorkspaces: workspace.IDList{wsID},
		}

		_, err := NewWorkspace(db, nil, nil).AddUserMember(ctx, wsID, map[user.ID]role.RoleType{
			u1.ID(): role.RoleWriter,
			u2.ID(): role.RoleReader,
		}, op)
		assert.NoError(t, err)

		readerRoleID := findRole(db, role.RoleReader).ID()
		writerRoleID := findRole(db, role.RoleWriter).ID()

		p1, err := db.Permittable.FindByUserID(ctx, u1.ID())
		assert.NoError(t, err)
		assert.NotNil(t, p1)
		assert.Equal(t, u1.ID(), p1.UserID())
		wrs1 := p1.WorkspaceRoles()
		assert.Len(t, wrs1, 1)
		assert.Equal(t, wsID, wrs1[0].ID())
		assert.Equal(t, writerRoleID, wrs1[0].RoleID())

		p2, err := db.Permittable.FindByUserID(ctx, u2.ID())
		assert.NoError(t, err)
		assert.NotNil(t, p2)
		assert.Equal(t, u2.ID(), p2.UserID())
		wrs2 := p2.WorkspaceRoles()
		assert.Len(t, wrs2, 1)
		assert.Equal(t, wsID, wrs2[0].ID())
		assert.Equal(t, readerRoleID, wrs2[0].RoleID())
	})

	t.Run("updates existing permittable without losing other workspace roles", func(t *testing.T) {
		t.Parallel()
		db := seedDB()

		ownerID := id.NewUserID()
		ws1ID := id.NewWorkspaceID()
		ws2ID := id.NewWorkspaceID()
		ws1 := workspace.New().ID(ws1ID).Name("ws1").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(false).MustBuild()
		_ = db.Workspace.Save(ctx, ws1)

		otherRoleID := findRole(db, role.RoleMaintainer).ID()
		u := user.New().NewID().Name("u").Email("u@test.com").MustBuild()
		_ = db.User.Save(ctx, u)

		// Pre-existing permittable with a role on a different workspace.
		existing, _ := permittable.New().NewID().UserID(u.ID()).
			WorkspaceRoles([]permittable.WorkspaceRole{
				permittable.NewWorkspaceRole(ws2ID, otherRoleID),
			}).Build()
		_ = db.Permittable.Save(ctx, *existing)

		op := &workspace.Operator{
			User:             &ownerID,
			OwningWorkspaces: workspace.IDList{ws1ID},
		}

		_, err := NewWorkspace(db, nil, nil).AddUserMember(ctx, ws1ID, map[user.ID]role.RoleType{
			u.ID(): role.RoleWriter,
		}, op)
		assert.NoError(t, err)

		writerRoleID := findRole(db, role.RoleWriter).ID()
		p, err := db.Permittable.FindByUserID(ctx, u.ID())
		assert.NoError(t, err)
		assert.NotNil(t, p)

		wrs := p.WorkspaceRoles()
		assert.Len(t, wrs, 2)

		roleByWS := make(map[workspace.ID]id.RoleID, len(wrs))
		for _, wr := range wrs {
			roleByWS[wr.ID()] = wr.RoleID()
		}
		assert.Equal(t, otherRoleID, roleByWS[ws2ID], "existing workspace role should be preserved")
		assert.Equal(t, writerRoleID, roleByWS[ws1ID], "new workspace role should be set")
	})
}

func TestWorkspace_BulkUpdatePermittable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	seedDB := func() *repo.Container {
		db := memory.New()
		for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
			_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
		}
		return db
	}

	findRole := func(db *repo.Container, name role.RoleType) *role.Role {
		r, err := db.Role.FindByName(ctx, string(name))
		if err != nil {
			panic(err)
		}
		return r
	}

	makeInteractor := func(db *repo.Container) *Workspace {
		return &Workspace{
			repos:           db,
			permittableRepo: db.Permittable,
			roleRepo:        db.Role,
		}
	}

	t.Run("empty map is a no-op", func(t *testing.T) {
		t.Parallel()
		db := seedDB()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		err := i.bulkUpdatePermittable(ctx, wsID, map[user.ID]role.RoleType{})
		assert.NoError(t, err)
	})

	t.Run("creates new permittable for unknown user", func(t *testing.T) {
		t.Parallel()
		db := seedDB()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		uID := id.NewUserID()

		err := i.bulkUpdatePermittable(ctx, wsID, map[user.ID]role.RoleType{
			uID: role.RoleReader,
		})
		assert.NoError(t, err)

		p, err := db.Permittable.FindByUserID(ctx, uID)
		assert.NoError(t, err)
		assert.Equal(t, uID, p.UserID())
		wrs := p.WorkspaceRoles()
		assert.Len(t, wrs, 1)
		assert.Equal(t, wsID, wrs[0].ID())
		assert.Equal(t, findRole(db, role.RoleReader).ID(), wrs[0].RoleID())
	})

	t.Run("updates existing permittable workspace role", func(t *testing.T) {
		t.Parallel()
		db := seedDB()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		uID := id.NewUserID()

		oldRoleID := findRole(db, role.RoleReader).ID()
		existing, _ := permittable.New().NewID().UserID(uID).
			WorkspaceRoles([]permittable.WorkspaceRole{
				permittable.NewWorkspaceRole(wsID, oldRoleID),
			}).Build()
		_ = db.Permittable.Save(ctx, *existing)

		err := i.bulkUpdatePermittable(ctx, wsID, map[user.ID]role.RoleType{
			uID: role.RoleOwner,
		})
		assert.NoError(t, err)

		p, err := db.Permittable.FindByUserID(ctx, uID)
		assert.NoError(t, err)
		wrs := p.WorkspaceRoles()
		assert.Len(t, wrs, 1)
		assert.Equal(t, findRole(db, role.RoleOwner).ID(), wrs[0].RoleID())
	})

	t.Run("handles mix of new and existing users in one batch", func(t *testing.T) {
		t.Parallel()
		db := seedDB()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()

		existingUID := id.NewUserID()
		newUID := id.NewUserID()

		ep, _ := permittable.New().NewID().UserID(existingUID).Build()
		_ = db.Permittable.Save(ctx, *ep)

		err := i.bulkUpdatePermittable(ctx, wsID, map[user.ID]role.RoleType{
			existingUID: role.RoleWriter,
			newUID:      role.RoleReader,
		})
		assert.NoError(t, err)

		writerRoleID := findRole(db, role.RoleWriter).ID()
		readerRoleID := findRole(db, role.RoleReader).ID()

		pe, err := db.Permittable.FindByUserID(ctx, existingUID)
		assert.NoError(t, err)
		assert.Equal(t, writerRoleID, pe.WorkspaceRoles()[0].RoleID())

		pn, err := db.Permittable.FindByUserID(ctx, newUID)
		assert.NoError(t, err)
		assert.Equal(t, readerRoleID, pn.WorkspaceRoles()[0].RoleID())
	})

	t.Run("deduplicates role lookups for users sharing the same role", func(t *testing.T) {
		t.Parallel()
		db := seedDB()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()

		ids := make([]user.ID, 5)
		userRoles := make(map[user.ID]role.RoleType, 5)
		for j := range ids {
			ids[j] = id.NewUserID()
			userRoles[ids[j]] = role.RoleReader
		}

		err := i.bulkUpdatePermittable(ctx, wsID, userRoles)
		assert.NoError(t, err)

		readerRoleID := findRole(db, role.RoleReader).ID()
		for _, uID := range ids {
			p, err := db.Permittable.FindByUserID(ctx, uID)
			assert.NoError(t, err)
			assert.Equal(t, readerRoleID, p.WorkspaceRoles()[0].RoleID())
		}
	})

	t.Run("returns error when role does not exist", func(t *testing.T) {
		t.Parallel()
		db := seedDB()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		uID := id.NewUserID()

		err := i.bulkUpdatePermittable(ctx, wsID, map[user.ID]role.RoleType{
			uID: role.RoleType("nonexistent-role"),
		})
		assert.Error(t, err)
	})
}

func TestWorkspace_BulkRemovePermittable(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	makeInteractor := func(db *repo.Container) *Workspace {
		return &Workspace{
			repos:           db,
			permittableRepo: db.Permittable,
			roleRepo:        db.Role,
		}
	}

	t.Run("empty slice is a no-op", func(t *testing.T) {
		t.Parallel()
		db := memory.New()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		err := i.bulkRemovePermittable(ctx, wsID, user.IDList{})
		assert.NoError(t, err)
	})

	t.Run("removes workspace role from existing permittable", func(t *testing.T) {
		t.Parallel()
		db := memory.New()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		uID := id.NewUserID()

		existing, _ := permittable.New().NewID().UserID(uID).
			WorkspaceRoles([]permittable.WorkspaceRole{
				permittable.NewWorkspaceRole(wsID, id.NewRoleID()),
			}).Build()
		_ = db.Permittable.Save(ctx, *existing)

		err := i.bulkRemovePermittable(ctx, wsID, user.IDList{uID})
		assert.NoError(t, err)

		p, err := db.Permittable.FindByUserID(ctx, uID)
		assert.NoError(t, err)
		assert.Empty(t, p.WorkspaceRoles())
	})

	t.Run("skips users with no permittable without error", func(t *testing.T) {
		t.Parallel()
		db := memory.New()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()
		uID := id.NewUserID()

		err := i.bulkRemovePermittable(ctx, wsID, user.IDList{uID})
		assert.NoError(t, err)
	})

	t.Run("preserves other workspace roles when removing one", func(t *testing.T) {
		t.Parallel()
		db := memory.New()
		i := makeInteractor(db)
		wsID1 := id.NewWorkspaceID()
		wsID2 := id.NewWorkspaceID()
		uID := id.NewUserID()
		roleID2 := id.NewRoleID()

		existing, _ := permittable.New().NewID().UserID(uID).
			WorkspaceRoles([]permittable.WorkspaceRole{
				permittable.NewWorkspaceRole(wsID1, id.NewRoleID()),
				permittable.NewWorkspaceRole(wsID2, roleID2),
			}).Build()
		_ = db.Permittable.Save(ctx, *existing)

		err := i.bulkRemovePermittable(ctx, wsID1, user.IDList{uID})
		assert.NoError(t, err)

		p, err := db.Permittable.FindByUserID(ctx, uID)
		assert.NoError(t, err)
		wrs := p.WorkspaceRoles()
		assert.Len(t, wrs, 1)
		assert.Equal(t, wsID2, wrs[0].ID())
		assert.Equal(t, roleID2, wrs[0].RoleID())
	})

	t.Run("removes permittables for multiple users in one batch", func(t *testing.T) {
		t.Parallel()
		db := memory.New()
		i := makeInteractor(db)
		wsID := id.NewWorkspaceID()

		uIDs := make(user.IDList, 5)
		for j := range uIDs {
			uIDs[j] = id.NewUserID()
			p, _ := permittable.New().NewID().UserID(uIDs[j]).
				WorkspaceRoles([]permittable.WorkspaceRole{
					permittable.NewWorkspaceRole(wsID, id.NewRoleID()),
				}).Build()
			_ = db.Permittable.Save(ctx, *p)
		}

		err := i.bulkRemovePermittable(ctx, wsID, uIDs)
		assert.NoError(t, err)

		for _, uID := range uIDs {
			p, err := db.Permittable.FindByUserID(ctx, uID)
			assert.NoError(t, err)
			assert.Empty(t, p.WorkspaceRoles())
		}
	})
}

func TestWorkspace_FindAll(t *testing.T) {
	ctx := context.Background()
	db := memory.New()
	op := maintainerOperator(ctx, t, db)
	workspaceUC := NewWorkspace(db, nil, nil)

	wsA := workspace.New().NewID().Name("alpha").MustBuild()
	wsB := workspace.New().NewID().Name("beta").MustBuild()
	assert.NoError(t, db.Workspace.Create(ctx, wsA))
	assert.NoError(t, db.Workspace.Create(ctx, wsB))

	t.Run("no keyword returns everything, unfiltered by any operator", func(t *testing.T) {
		res, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Page: 1, Size: 10}, op)
		assert.NoError(t, err)
		assert.Len(t, res.Workspaces, 2)
		assert.Equal(t, 2, res.TotalCount)
	})

	t.Run("keyword filters by name", func(t *testing.T) {
		kw := "alpha"
		res, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Keyword: &kw, Page: 1, Size: 10}, op)
		assert.NoError(t, err)
		assert.Len(t, res.Workspaces, 1)
		assert.Equal(t, wsA.ID(), res.Workspaces[0].ID())
	})

	t.Run("default status excludes soft-deleted workspaces", func(t *testing.T) {
		wsA.Delete()
		defer wsA.Restore()
		assert.NoError(t, db.Workspace.Save(ctx, wsA))

		res, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Page: 1, Size: 10}, op)
		assert.NoError(t, err)
		assert.Len(t, res.Workspaces, 1)
		assert.Equal(t, wsB.ID(), res.Workspaces[0].ID())

		res, err = workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Status: workspace.StatusDeleted, Page: 1, Size: 10}, op)
		assert.NoError(t, err)
		assert.Len(t, res.Workspaces, 1)
		assert.Equal(t, wsA.ID(), res.Workspaces[0].ID())

		res, err = workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Status: workspace.StatusAll, Page: 1, Size: 10}, op)
		assert.NoError(t, err)
		assert.Len(t, res.Workspaces, 2)
	})

	t.Run("global owner role (e.g. LINKS-Veda's admin account) can also list", func(t *testing.T) {
		ownerOp := ownerOperator(ctx, t, db)
		res, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Status: workspace.StatusAll, Page: 1, Size: 10}, ownerOp)
		assert.NoError(t, err)
		assert.Len(t, res.Workspaces, 2)
	})

	t.Run("denies a nil operator", func(t *testing.T) {
		_, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Page: 1, Size: 10}, nil)
		assert.ErrorIs(t, err, interfaces.ErrInvalidOperator)
	})

	t.Run("denies an operator without the maintainer role", func(t *testing.T) {
		nonMaintainer := user.NewID()
		p := permittable.New().NewID().UserID(nonMaintainer).MustBuild()
		assert.NoError(t, db.Permittable.Save(ctx, *p))
		nonMaintainerOp := &workspace.Operator{User: lo.ToPtr(nonMaintainer)}

		_, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Page: 1, Size: 10}, nonMaintainerOp)
		assert.ErrorIs(t, err, interfaces.ErrPermissionDenied)
	})
}

func TestWorkspace_FindAll_CerbosActionManage(t *testing.T) {
	ctx := context.Background()

	t.Run("Cerbos allow permits it, and asks about ActionManage", func(t *testing.T) {
		db := memory.New()
		cerbos := &recordingCerbos{allowed: true}
		workspaceUC := NewWorkspace(db, nil, cerbos)

		_, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Page: 1, Size: 10}, &workspace.Operator{User: lo.ToPtr(user.NewID())})
		assert.NoError(t, err)
		if assert.Len(t, cerbos.calls, 1) {
			assert.Equal(t, rbac.ActionManage, cerbos.calls[0].Action)
			assert.Equal(t, rbac.ResourceWorkspace, cerbos.calls[0].Resource)
		}
	})

	t.Run("Cerbos deny blocks it — an ordinary self-scoped member must not pass an admin-only gate", func(t *testing.T) {
		db := memory.New()
		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: false})

		_, err := workspaceUC.FindAll(ctx, interfaces.FindAllWorkspacesParam{Page: 1, Size: 10}, &workspace.Operator{User: lo.ToPtr(user.NewID())})
		assert.ErrorIs(t, err, interfaces.ErrPermissionDenied)
	})
}

func TestWorkspace_DeactivateAndRestore(t *testing.T) {
	ctx := context.Background()

	newOwnedWorkspace := func() (workspace.ID, user.ID, *repo.Container) {
		db := memory.New()
		ownerID := id.NewUserID()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		return wid, ownerID, db
	}

	t.Run("owner can deactivate then restore", func(t *testing.T) {
		wid, ownerID, db := newOwnedWorkspace()
		op := &workspace.Operator{User: lo.ToPtr(ownerID), OwningWorkspaces: []workspace.ID{wid}}
		workspaceUC := NewWorkspace(db, nil, nil)

		ws, err := workspaceUC.Deactivate(ctx, wid, op)
		assert.NoError(t, err)
		assert.NotNil(t, ws.DeletedAt())

		stored, err := db.Workspace.FindByID(ctx, wid)
		assert.NoError(t, err)
		assert.NotNil(t, stored.DeletedAt())

		ws, err = workspaceUC.Restore(ctx, wid, op)
		assert.NoError(t, err)
		assert.Nil(t, ws.DeletedAt())

		stored, err = db.Workspace.FindByID(ctx, wid)
		assert.NoError(t, err)
		assert.Nil(t, stored.DeletedAt())
	})

	t.Run("non-owner cannot deactivate", func(t *testing.T) {
		wid, _, db := newOwnedWorkspace()
		op := &workspace.Operator{User: lo.ToPtr(id.NewUserID())}
		workspaceUC := NewWorkspace(db, nil, nil)

		_, err := workspaceUC.Deactivate(ctx, wid, op)
		assert.ErrorIs(t, err, interfaces.ErrOperationDenied)
	})

	t.Run("cannot deactivate a personal workspace", func(t *testing.T) {
		db := memory.New()
		ownerID := id.NewUserID()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("Personal").Alias("personal-alias").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(true).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(ownerID), OwningWorkspaces: []workspace.ID{wid}}
		workspaceUC := NewWorkspace(db, nil, nil)

		_, err := workspaceUC.Deactivate(ctx, wid, op)
		assert.ErrorIs(t, err, workspace.ErrCannotModifyPersonalWorkspace)
	})

	t.Run("Cerbos global owner role deactivates a memberless workspace", func(t *testing.T) {
		db := memory.New()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("no-owner").Alias("no-owner").Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(id.NewUserID())}
		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})

		got, err := workspaceUC.Deactivate(ctx, wid, op)
		assert.NoError(t, err)
		assert.NotNil(t, got.DeletedAt())
	})

	t.Run("Cerbos deny blocks restore", func(t *testing.T) {
		wid, ownerID, db := newOwnedWorkspace()
		op := &workspace.Operator{User: lo.ToPtr(ownerID), OwningWorkspaces: []workspace.ID{wid}}
		// Deactivate first via the fallback path (no cerbos), then attempt to
		// restore with cerbos configured and denying.
		_, err := NewWorkspace(db, nil, nil).Deactivate(ctx, wid, op)
		assert.NoError(t, err)

		_, err = NewWorkspace(db, nil, &fakeCerbos{allowed: false}).Restore(ctx, wid, op)
		assert.ErrorIs(t, err, interfaces.ErrPermissionDenied)

		stored, err := db.Workspace.FindByID(ctx, wid)
		assert.NoError(t, err)
		assert.NotNil(t, stored.DeletedAt())
	})
}

func TestWorkspace_MemberManagement_CerbosFallback(t *testing.T) {
	ctx := context.Background()

	seedRoles := func(db *repo.Container) {
		for _, r := range []string{"owner", "maintainer", "writer", "reader"} {
			_ = db.Role.Save(ctx, *role.New().NewID().Name(r).MustBuild())
		}
	}

	newMemberlessWorkspace := func() (workspace.ID, *workspace.Operator, *repo.Container) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("no-owner").Alias("no-owner").Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(id.NewUserID())}
		return wid, op, db
	}

	t.Run("AddUserMember: maintainer membership needs no Cerbos call", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		ownerID := id.NewUserID()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		newUser := user.New().NewID().Name("bbb").Email("bbb@bbb.com").MustBuild()
		assert.NoError(t, db.User.Save(ctx, newUser))

		// A workspace maintainer (or owner) bypasses checkOwnerLikePermission.
		op := &workspace.Operator{User: lo.ToPtr(ownerID), MaintainableWorkspaces: []workspace.ID{wid}}
		workspaceUC := NewWorkspace(db, nil, nil)

		got, err := workspaceUC.AddUserMember(ctx, wid, map[user.ID]role.RoleType{newUser.ID(): role.RoleReader}, op)
		assert.NoError(t, err)
		assert.Equal(t, role.RoleReader, got.Members().UserRole(newUser.ID()))
	})

	t.Run("AddUserMember: writer is denied — add_member requires maintainer/owner", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		ownerID := id.NewUserID()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		newUser := user.New().NewID().Name("bbb").Email("bbb@bbb.com").MustBuild()
		assert.NoError(t, db.User.Save(ctx, newUser))

		// A plain writer no longer bypasses checkOwnerLikePermission (SEC-05 fix).
		// Without Cerbos, the fallback returns ErrOperationDenied.
		op := &workspace.Operator{User: lo.ToPtr(ownerID), WritableWorkspaces: []workspace.ID{wid}}
		workspaceUC := NewWorkspace(db, nil, nil)

		_, err := workspaceUC.AddUserMember(ctx, wid, map[user.ID]role.RoleType{newUser.ID(): role.RoleReader}, op)
		assert.ErrorIs(t, err, interfaces.ErrOperationDenied)
	})

	t.Run("AddUserMember: Cerbos global role allows a non-member", func(t *testing.T) {
		wid, op, db := newMemberlessWorkspace()
		newUser := user.New().NewID().Name("bbb").Email("bbb@bbb.com").MustBuild()
		assert.NoError(t, db.User.Save(ctx, newUser))

		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})
		got, err := workspaceUC.AddUserMember(ctx, wid, map[user.ID]role.RoleType{newUser.ID(): role.RoleReader}, op)
		assert.NoError(t, err)
		assert.Equal(t, role.RoleReader, got.Members().UserRole(newUser.ID()))
	})

	t.Run("AddUserMember: not writable and Cerbos denies", func(t *testing.T) {
		wid, op, db := newMemberlessWorkspace()
		newUser := user.New().NewID().Name("bbb").Email("bbb@bbb.com").MustBuild()
		assert.NoError(t, db.User.Save(ctx, newUser))

		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: false})
		_, err := workspaceUC.AddUserMember(ctx, wid, map[user.ID]role.RoleType{newUser.ID(): role.RoleReader}, op)
		assert.ErrorIs(t, err, interfaces.ErrPermissionDenied)
	})

	t.Run("UpdateUserMember: Cerbos global role allows updating a non-member's role", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		targetUser := id.NewUserID()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{targetUser: {Role: role.RoleReader}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(id.NewUserID())} // not a member at all

		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})
		got, err := workspaceUC.UpdateUserMember(ctx, wid, targetUser, role.RoleWriter, op)
		assert.NoError(t, err)
		assert.Equal(t, role.RoleWriter, got.Members().UserRole(targetUser))
	})

	t.Run("UpdateUserMember: self-promotion is blocked even for a real workspace-local maintainer", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		operatorID := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{operatorID: {Role: role.RoleMaintainer}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{
			User:                   lo.ToPtr(operatorID),
			WritableWorkspaces:     []workspace.ID{wid},
			MaintainableWorkspaces: []workspace.ID{wid},
		}

		// Even when Cerbos lets the caller manage owners, a maintainer cannot
		// grant themselves Owner.
		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})
		_, err := workspaceUC.UpdateUserMember(ctx, wid, operatorID, role.RoleOwner, op)
		assert.ErrorIs(t, err, interfaces.ErrCannotSelfPromote)
	})

	t.Run("UpdateUserMemberViaService: a Maintainer can set their own role (below Owner), bypassing the self-promotion guard", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		operatorID := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{operatorID: {Role: role.RoleWriter}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		// MaintainableWorkspaces reflects a real Maintainer elsewhere but Writer
		// here is enough to exercise the bypass; IsMaintainingWorkspace is what
		// actually gates this call (see the Writer-denied test below).
		op := &workspace.Operator{User: lo.ToPtr(operatorID), MaintainableWorkspaces: []workspace.ID{wid}}

		workspaceUC := NewWorkspace(db, nil, nil)
		got, err := workspaceUC.UpdateUserMemberViaService(ctx, wid, operatorID, role.RoleMaintainer, op)
		assert.NoError(t, err)
		assert.Equal(t, role.RoleMaintainer, got.Members().UserRole(operatorID))
	})

	t.Run("UpdateUserMemberViaService: never grants Owner, even to a real Maintainer changing their own role", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		operatorID := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{operatorID: {Role: role.RoleMaintainer}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(operatorID), MaintainableWorkspaces: []workspace.ID{wid}}

		// Cerbos would even allow it (global role), but Owner is blocked
		// unconditionally — TransferOwnership is the only path to Owner.
		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})
		_, err := workspaceUC.UpdateUserMemberViaService(ctx, wid, operatorID, role.RoleOwner, op)
		assert.ErrorIs(t, err, workspace.ErrCannotChangeRoleToOwner)
	})

	t.Run("UpdateUserMemberViaService: cannot demote the sole owner, leaving the workspace ownerless", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		ownerID := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		// The owner is also maintaining (owner implies maintaining), so the
		// permission gate alone wouldn't have blocked this without the guard.
		op := &workspace.Operator{User: lo.ToPtr(ownerID), OwningWorkspaces: []workspace.ID{wid}}

		workspaceUC := NewWorkspace(db, nil, nil)
		_, err := workspaceUC.UpdateUserMemberViaService(ctx, wid, ownerID, role.RoleMaintainer, op)
		assert.ErrorIs(t, err, interfaces.ErrCannotChangeOwnerRole)
	})

	t.Run("UpdateUserMemberViaService: also allowed for a non-self target", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		operatorID := id.NewUserID()
		targetUser := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{
				operatorID: {Role: role.RoleMaintainer},
				targetUser: {Role: role.RoleReader},
			}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(operatorID), MaintainableWorkspaces: []workspace.ID{wid}}

		workspaceUC := NewWorkspace(db, nil, nil)
		got, err := workspaceUC.UpdateUserMemberViaService(ctx, wid, targetUser, role.RoleMaintainer, op)
		assert.NoError(t, err)
		assert.Equal(t, role.RoleMaintainer, got.Members().UserRole(targetUser))
	})

	t.Run("UpdateUserMemberViaService: a Writer is denied (Maintainer/Owner only)", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		operatorID := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{operatorID: {Role: role.RoleWriter}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		// Writer counts as writable but not maintaining, so this must still be denied.
		op := &workspace.Operator{User: lo.ToPtr(operatorID), WritableWorkspaces: []workspace.ID{wid}}

		workspaceUC := NewWorkspace(db, nil, nil)
		_, err := workspaceUC.UpdateUserMemberViaService(ctx, wid, operatorID, role.RoleMaintainer, op)
		assert.ErrorIs(t, err, interfaces.ErrOperationDenied)
	})

	t.Run("UpdateUserMemberViaService: Cerbos global role allows a non-member (e.g. LINKS-Veda's admin account)", func(t *testing.T) {
		db := memory.New()
		seedRoles(db)
		wid := id.NewWorkspaceID()
		targetUser := id.NewUserID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{targetUser: {Role: role.RoleReader}}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(id.NewUserID())} // not a member at all

		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})
		got, err := workspaceUC.UpdateUserMemberViaService(ctx, wid, targetUser, role.RoleMaintainer, op)
		assert.NoError(t, err)
		assert.Equal(t, role.RoleMaintainer, got.Members().UserRole(targetUser))
	})

	t.Run("RemoveMultipleUserMembers: Cerbos global role allows removal by a non-member", func(t *testing.T) {
		db := memory.New()
		targetUser := id.NewUserID()
		wid := id.NewWorkspaceID()
		ws := workspace.New().ID(wid).Name("Test").Alias("test-alias").
			Members(map[user.ID]workspace.Member{
				id.NewUserID(): {Role: role.RoleOwner},
				targetUser:     {Role: role.RoleReader},
			}).
			Personal(false).MustBuild()
		assert.NoError(t, db.Workspace.Save(ctx, ws))
		op := &workspace.Operator{User: lo.ToPtr(id.NewUserID())} // not a member at all

		workspaceUC := NewWorkspace(db, nil, &fakeCerbos{allowed: true})
		got, err := workspaceUC.RemoveMultipleUserMembers(ctx, wid, workspace.UserIDList{targetUser}, op)
		assert.NoError(t, err)
		assert.False(t, got.Members().HasUser(targetUser))
	})
}

// assertMembers compares the member data only. Comparing *workspace.Members
// directly also compares its RWMutex, whose reader count is non-zero while a
// parallel subtest sharing the fixture holds a read lock.
func assertMembers(t *testing.T, want, got *workspace.Members) {
	t.Helper()
	assert.Equal(t, want.Users(), got.Users())
	assert.Equal(t, want.Integrations(), got.Integrations())
	assert.Equal(t, want.Fixed(), got.Fixed())
}
