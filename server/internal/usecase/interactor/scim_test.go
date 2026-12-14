package interactor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	accountmemory "github.com/reearth/reearth-accounts/server/internal/infrastructure/memory"
	"github.com/reearth/reearth-accounts/server/internal/usecase/interfaces"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// seedRoles pre-populates the in-memory role repo with common workspace roles
// so that updatePermittable succeeds in tests.
func seedRoles(ctx context.Context, t *testing.T, db *repo.Container) {
	t.Helper()
	for _, name := range []string{
		string(role.RoleOwner),
		string(role.RoleMaintainer),
		string(role.RoleWriter),
		string(role.RoleReader),
		string(role.RoleSelf),
	} {
		r := role.New().NewID().Name(name).MustBuild()
		require.NoError(t, db.Role.Save(ctx, *r))
	}
}

func newScimEnabledWorkspace(ownerID user.ID) *workspace.Workspace {
	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	return workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID: {Role: role.RoleOwner, InvitedBy: ownerID},
		}).
		ScimConfig(cfg).
		MustBuild()
}

func TestProvisionScimUser_NewUser(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	seedRoles(ctx, t, db)

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	ws := newScimEnabledWorkspace(ownerID)
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	u, err := uc.ProvisionScimUser(ctx, interfaces.ProvisionScimUserParam{
		Email:       "alice@example.com",
		ExternalID:  "ext-alice-001",
		Name:        "Alice",
		Role:        role.RoleWriter,
		WorkspaceID: ws.ID(),
	})

	require.NoError(t, err)
	require.NotNil(t, u)
	assert.Equal(t, "alice@example.com", u.Email())
	assert.Equal(t, "Alice", u.Name())

	// verify membership with ExternalID set
	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	uid, ok := saved.Members().UserByExternalID("ext-alice-001")
	assert.True(t, ok)
	assert.Equal(t, u.ID(), uid)
}

func TestProvisionScimUser_Idempotent(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	seedRoles(ctx, t, db)

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	ws := newScimEnabledWorkspace(ownerID)
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	param := interfaces.ProvisionScimUserParam{
		Email:       "bob@example.com",
		ExternalID:  "ext-bob-001",
		Name:        "Bob",
		WorkspaceID: ws.ID(),
	}

	u1, err := uc.ProvisionScimUser(ctx, param)
	require.NoError(t, err)
	require.NotNil(t, u1)

	u2, err := uc.ProvisionScimUser(ctx, param)
	require.NoError(t, err)
	require.NotNil(t, u2)

	assert.Equal(t, u1.ID(), u2.ID(), "second call must return the same user, not a duplicate")

	// verify only one membership with this ExternalID exists
	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	count := 0
	for _, m := range saved.Members().Users() {
		if m.ExternalID == "ext-bob-001" {
			count++
		}
	}
	assert.Equal(t, 1, count)
}

func TestProvisionScimUser_ExistingUserByEmail(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	seedRoles(ctx, t, db)

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	ws := newScimEnabledWorkspace(ownerID)
	require.NoError(t, db.Workspace.Save(ctx, ws))

	// Pre-existing user (e.g. joined via JIT)
	existingID := user.NewID()
	existing := user.New().ID(existingID).Name("Carol").Email("carol@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, existing))

	uc := NewScim(db, nil)

	u, err := uc.ProvisionScimUser(ctx, interfaces.ProvisionScimUserParam{
		Email:       "carol@example.com",
		ExternalID:  "ext-carol-001",
		Name:        "Carol",
		WorkspaceID: ws.ID(),
	})

	require.NoError(t, err)
	require.NotNil(t, u)
	assert.Equal(t, existingID, u.ID(), "must reuse existing user, not create a new one")

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.True(t, saved.Members().HasUser(existingID))
}

func TestDeprovisionScimUser_OK(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	memberID := user.NewID()
	member := user.New().ID(memberID).Name("member").Email("member@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, member))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID:  {Role: role.RoleOwner, InvitedBy: ownerID},
			memberID: {Role: role.RoleWriter, InvitedBy: ownerID, ExternalID: "ext-member-001"},
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	err := uc.DeprovisionScimUser(ctx, ws.ID(), "ext-member-001")
	require.NoError(t, err)

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)

	m := saved.Members().User(memberID)
	require.NotNil(t, m)
	assert.True(t, m.Disabled, "member must be soft-disabled, not removed")
}

func TestDeprovisionScimUser_LastOwner(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID: {Role: role.RoleOwner, InvitedBy: ownerID, ExternalID: "ext-owner-001"},
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	err := uc.DeprovisionScimUser(ctx, ws.ID(), "ext-owner-001")
	assert.ErrorIs(t, err, interfaces.ErrOwnerCannotLeaveTheWorkspace)
}

func TestDeprovisionScimUserByUserID_OK(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	memberID := user.NewID()
	member := user.New().ID(memberID).Name("member").Email("member@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, member))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID:  {Role: role.RoleOwner, InvitedBy: ownerID},
			memberID: {Role: role.RoleWriter, InvitedBy: ownerID, ExternalID: "ext-member-002"},
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	err := uc.DeprovisionScimUserByUserID(ctx, ws.ID(), memberID)
	require.NoError(t, err)

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)

	m := saved.Members().User(memberID)
	require.NotNil(t, m)
	assert.True(t, m.Disabled, "member must be soft-disabled, not removed")
}

func TestDeprovisionScimUserByUserID_LastOwner(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID: {Role: role.RoleOwner, InvitedBy: ownerID, ExternalID: "ext-owner-002"},
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	err := uc.DeprovisionScimUserByUserID(ctx, ws.ID(), ownerID)
	assert.ErrorIs(t, err, interfaces.ErrOwnerCannotLeaveTheWorkspace)
}

func TestDeprovisionScimUserByUserID_NotFound(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID: {Role: role.RoleOwner, InvitedBy: ownerID},
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	unknownID := user.NewID()
	err := uc.DeprovisionScimUserByUserID(ctx, ws.ID(), unknownID)
	assert.ErrorIs(t, err, interfaces.ErrSCIMUserNotFound)
}

func TestSyncScimGroup_AddAndRemove(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	seedRoles(ctx, t, db)

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	// A user who will be removed
	removedID := user.NewID()
	removed := user.New().ID(removedID).Name("removed").Email("removed@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, removed))

	// A member the IdP provisioned through POST /Users, now pushed in a group
	newID := user.NewID()
	newUser := user.New().ID(newID).Name("newuser").Email("new@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, newUser))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	cfg.SetGroupRoleMapping(map[string]role.RoleType{
		"engineers": role.RoleWriter,
	})
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID:   {Role: role.RoleOwner, InvitedBy: ownerID},
			removedID: {Role: role.RoleWriter, InvitedBy: ownerID, ExternalID: "ext-removed-001"},
			newID:     {Role: role.RoleReader, InvitedBy: newID},
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)

	err := uc.SyncScimGroup(ctx, ws.ID(), "group-id", "engineers", []interfaces.ScimGroupMember{
		{ExternalID: "ext-new-001", UserID: &newID},
	})
	require.NoError(t, err)

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)

	// the group member takes the group's role and is linked to its external ID
	assert.Equal(t, role.RoleWriter, saved.Members().UserRole(newID))
	linked, ok := saved.Members().UserByExternalID("ext-new-001")
	assert.True(t, ok)
	assert.Equal(t, newID, linked)

	// removed user must be soft-disabled
	m := saved.Members().User(removedID)
	require.NotNil(t, m)
	assert.True(t, m.Disabled)
}

func TestGenerateScimToken(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	ws := newScimEnabledWorkspace(ownerID)
	require.NoError(t, db.Workspace.Save(ctx, ws))

	op := &workspace.Operator{
		User:                   &ownerID,
		MaintainableWorkspaces: []workspace.ID{ws.ID()},
	}

	uc := NewScim(db, nil)

	plaintext1, err := uc.GenerateScimToken(ctx, ws.ID(), op)
	require.NoError(t, err)
	assert.NotEmpty(t, plaintext1)

	// Token must have the "<workspaceID>.<secret>" format.
	wsIDStr := ws.ID().String()
	assert.True(t, strings.HasPrefix(plaintext1, wsIDStr+"."), "token must start with workspace ID prefix")

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	hash1 := saved.ScimConfig().TokenHash()
	assert.NotEmpty(t, hash1)

	// The stored hash must be the SHA-256 hex of the full token (including prefix).
	sum := sha256.Sum256([]byte(plaintext1))
	assert.Equal(t, hex.EncodeToString(sum[:]), hash1)

	// second call replaces hash
	plaintext2, err := uc.GenerateScimToken(ctx, ws.ID(), op)
	require.NoError(t, err)
	assert.NotEmpty(t, plaintext2)
	assert.NotEqual(t, plaintext1, plaintext2)

	saved2, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	hash2 := saved2.ScimConfig().TokenHash()
	assert.NotEmpty(t, hash2)
	assert.NotEqual(t, hash1, hash2)
}

// TestSyncScimGroup_SkipsNonMembers covers compliance SEC-06: group sync must
// not join an account that was never provisioned into the workspace, which
// would expose that account's email through SCIM /Users.
func TestSyncScimGroup_SkipsNonMembers(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	seedRoles(ctx, t, db)

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	outsiderID := user.NewID()
	outsider := user.New().ID(outsiderID).Name("outsider").Email("outsider@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, outsider))

	ws := newScimEnabledWorkspace(ownerID)
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)
	require.NoError(t, uc.SyncScimGroup(ctx, ws.ID(), "group-id", "engineers", []interfaces.ScimGroupMember{
		{UserID: &outsiderID},
	}))

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.False(t, saved.Members().HasUser(outsiderID))
	_, err = db.Permittable.FindByUserID(ctx, outsiderID)
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

// TestScimSetup_RequiresAdminApproval covers compliance SEC-06: a workspace
// maintainer cannot create a SCIM config, so SCIM stays off until a platform
// admin calls SetWorkspaceScimAvailable.
func TestScimSetup_RequiresAdminApproval(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	ownerID := user.NewID()
	owner := user.New().ID(ownerID).Name("owner").Email("owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))

	ws := workspace.New().NewID().Name("personal").Alias("personal").Personal(true).
		Members(map[user.ID]workspace.Member{ownerID: {Role: role.RoleOwner, InvitedBy: ownerID}}).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	op := &workspace.Operator{
		User:                   &ownerID,
		MaintainableWorkspaces: []workspace.ID{ws.ID()},
		OwningWorkspaces:       []workspace.ID{ws.ID()},
	}
	uc := NewScim(db, nil)

	token, err := uc.GenerateScimToken(ctx, ws.ID(), op)
	assert.ErrorIs(t, err, interfaces.ErrSCIMNotEnabled)
	assert.Empty(t, token)

	cfg, err := uc.UpdateScimConfig(ctx, ws.ID(), true, nil, op)
	assert.ErrorIs(t, err, interfaces.ErrSCIMNotEnabled)
	assert.Nil(t, cfg)

	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.False(t, saved.ScimAvailable())
}

func newScimWorkspaceWithCoOwner(ctx context.Context, t *testing.T, db *repo.Container, coOwnerMember workspace.Member) (*workspace.Workspace, *user.User) {
	t.Helper()
	ownerID := user.NewID()
	coOwner := user.New().NewID().Name("co-owner").Email("co-owner@example.com").Workspace(user.NewWorkspaceID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, coOwner))

	cfg := workspace.NewScimConfig()
	cfg.SetEnabled(true)
	cfg.SetGroupRoleMapping(map[string]role.RoleType{"engineers": role.RoleWriter})
	coOwnerMember.Role = role.RoleOwner
	coOwnerMember.InvitedBy = ownerID
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			ownerID:      {Role: role.RoleOwner, InvitedBy: ownerID},
			coOwner.ID(): coOwnerMember,
		}).
		ScimConfig(cfg).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))
	return ws, coOwner
}

func TestScim_KeepsCoOwnerRole(t *testing.T) {
	ctx := context.Background()

	t.Run("provision", func(t *testing.T) {
		db := accountmemory.New()
		seedRoles(ctx, t, db)
		ws, coOwner := newScimWorkspaceWithCoOwner(ctx, t, db, workspace.Member{})

		_, err := NewScim(db, nil).ProvisionScimUser(ctx, interfaces.ProvisionScimUserParam{
			Email:       coOwner.Email(),
			ExternalID:  "ext-co-owner",
			Name:        "co-owner",
			Role:        role.RoleReader,
			WorkspaceID: ws.ID(),
		})
		require.NoError(t, err)

		saved, err := db.Workspace.FindByID(ctx, ws.ID())
		require.NoError(t, err)
		assert.Equal(t, role.RoleOwner, saved.Members().UserRole(coOwner.ID()))
	})

	for _, tc := range []struct {
		name   string
		member workspace.Member
		wire   func(u user.ID) interfaces.ScimGroupMember
	}{
		{
			name:   "group sync by user ID",
			member: workspace.Member{},
			wire: func(u user.ID) interfaces.ScimGroupMember {
				return interfaces.ScimGroupMember{ExternalID: "ext-co-owner", UserID: &u}
			},
		},
		{
			name:   "group sync by external ID",
			member: workspace.Member{ExternalID: "ext-co-owner"},
			wire: func(user.ID) interfaces.ScimGroupMember {
				return interfaces.ScimGroupMember{ExternalID: "ext-co-owner"}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := accountmemory.New()
			seedRoles(ctx, t, db)
			ws, coOwner := newScimWorkspaceWithCoOwner(ctx, t, db, tc.member)

			err := NewScim(db, nil).SyncScimGroup(ctx, ws.ID(), "group-id", "engineers", []interfaces.ScimGroupMember{tc.wire(coOwner.ID())})
			require.NoError(t, err)

			saved, err := db.Workspace.FindByID(ctx, ws.ID())
			require.NoError(t, err)
			assert.Equal(t, role.RoleOwner, saved.Members().UserRole(coOwner.ID()))
		})
	}
}

func TestProvisionScimUser_RefusesOwnerRole(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	seedRoles(ctx, t, db)
	ws := newScimEnabledWorkspace(user.NewID())
	require.NoError(t, db.Workspace.Save(ctx, ws))

	_, err := NewScim(db, nil).ProvisionScimUser(ctx, interfaces.ProvisionScimUserParam{
		Email:       "eve@example.com",
		ExternalID:  "ext-eve",
		Name:        "Eve",
		Role:        role.RoleOwner,
		WorkspaceID: ws.ID(),
	})
	assert.ErrorIs(t, err, interfaces.ErrOperationDenied)

	_, err = db.User.FindByEmail(ctx, "eve@example.com")
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func TestProvisionScimUser_MissingWorkspaceRoleSavesNothing(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()
	for _, name := range []role.RoleType{role.RoleSelf, role.RoleOwner} {
		require.NoError(t, db.Role.Save(ctx, *role.New().NewID().Name(string(name)).MustBuild()))
	}
	ws := newScimEnabledWorkspace(user.NewID())
	require.NoError(t, db.Workspace.Save(ctx, ws))
	membersBefore := len(ws.Members().Users())

	provision := func() error {
		_, err := NewScim(db, nil).ProvisionScimUser(ctx, interfaces.ProvisionScimUserParam{
			Email:       "frank@example.com",
			ExternalID:  "ext-frank",
			Name:        "Frank",
			WorkspaceID: ws.ID(),
		})
		return err
	}

	require.ErrorIs(t, provision(), rerror.ErrNotFound, "provisioning must fail while the reader role is missing")

	_, err := db.User.FindByEmail(ctx, "frank@example.com")
	assert.ErrorIs(t, err, rerror.ErrNotFound, "a failed provisioning must not leave the user behind")
	saved, err := db.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.Len(t, saved.Members().Users(), membersBefore, "a failed provisioning must not add a workspace member")
	_, ok := saved.Members().UserByExternalID("ext-frank")
	assert.False(t, ok, "a failed provisioning must not record the external ID")

	assert.ErrorIs(t, provision(), rerror.ErrNotFound, "a retry must fail for the same reason, not as a duplicate")
	_, err = db.User.FindByEmail(ctx, "frank@example.com")
	assert.ErrorIs(t, err, rerror.ErrNotFound, "a retry must not leave the user behind either")
}

func TestListScimUsers_SkipsMembersWithoutAUser(t *testing.T) {
	ctx := context.Background()
	db := accountmemory.New()

	owner := user.New().NewID().Name("owner").Email("owner@example.com").Workspace(workspace.NewID()).MustBuild()
	require.NoError(t, db.User.Save(ctx, owner))
	ghost := user.NewID()
	ws := workspace.New().
		NewID().
		Name("enterprise").
		Alias("enterprise").
		Members(map[user.ID]workspace.Member{
			owner.ID(): {Role: role.RoleOwner, InvitedBy: owner.ID()},
			ghost:      {Role: role.RoleReader, InvitedBy: owner.ID()},
		}).
		MustBuild()
	require.NoError(t, db.Workspace.Save(ctx, ws))

	uc := NewScim(db, nil)
	for _, filter := range []string{"", `userName eq "owner@example.com"`} {
		got, err := uc.ListScimUsers(ctx, ws.ID(), filter)
		require.NoError(t, err, filter)
		assert.Equal(t, []*user.User{owner}, got, filter)
	}
}
