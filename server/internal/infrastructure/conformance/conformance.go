package conformance

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reearth/reearth-accounts/server/internal/usecase/interactor"
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/config"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Caps gates backend-specific assertions; memory leaves them false.
type Caps struct {
	CaseInsensitiveEmail bool
	EnforcesFilter       bool
	EnforcesLimit        bool
	RealPagination       bool
	RealTransactions     bool
	SubstringSearch      bool
	UniqueEmail          bool
}

type Factory func(t *testing.T) (*repo.Container, Caps, func())

func Run(t *testing.T, nc Factory) {
	t.Run("User_CRUD", func(t *testing.T) { testUserCRUD(t, nc) })
	t.Run("User_SaveUpdate", func(t *testing.T) { testUserSaveUpdate(t, nc) })
	t.Run("User_FindAll", func(t *testing.T) { testUserFindAll(t, nc) })
	t.Run("User_FindByName_Alias_NameOrEmail", func(t *testing.T) { testUserFindByNameAliasEmail(t, nc) })
	t.Run("User_FindByNameOrAlias", func(t *testing.T) { testUserFindByNameOrAlias(t, nc) })
	t.Run("User_FindByNameOrAlias_Substring", func(t *testing.T) { testUserFindByNameOrAliasSubstring(t, nc) })
	t.Run("User_FindByNameOrAlias_Limit", func(t *testing.T) { testUserFindByNameOrAliasLimit(t, nc) })
	t.Run("User_CaseInsensitiveEmailAlias", func(t *testing.T) { testUserCaseInsensitiveEmailAlias(t, nc) })
	t.Run("User_FindBySub", func(t *testing.T) { testUserFindBySub(t, nc) })
	t.Run("User_FindBySubOrCreate", func(t *testing.T) { testUserFindBySubOrCreate(t, nc) })
	t.Run("User_FindBySub_ExactSub", func(t *testing.T) { testUserFindBySubExactSub(t, nc) })
	t.Run("User_FindBySubOrCreate_ExactSub", func(t *testing.T) { testUserFindBySubOrCreateExactSub(t, nc) })
	t.Run("User_FindByVerification_PasswordReset", func(t *testing.T) { testUserFindByVerification(t, nc) })
	t.Run("User_ClaimVerification", func(t *testing.T) { testUserClaimVerification(t, nc) })
	t.Run("User_ClaimVerification_OneWinner", func(t *testing.T) { testUserClaimVerificationOneWinner(t, nc) })
	t.Run("User_ExtendVerification", func(t *testing.T) { testUserExtendVerification(t, nc) })
	t.Run("User_StorePasswordReset", func(t *testing.T) { testUserStorePasswordReset(t, nc) })
	t.Run("User_DuplicateEmail", func(t *testing.T) { testUserDuplicateEmail(t, nc) })
	t.Run("User_FindByIDs_Ordering", func(t *testing.T) { testUserFindByIDsOrdering(t, nc) })
	t.Run("User_SearchByKeyword", func(t *testing.T) { testUserSearch(t, nc) })
	t.Run("User_Pagination", func(t *testing.T) { testUserPagination(t, nc) })
	t.Run("Workspace_CRUD_Members", func(t *testing.T) { testWorkspaceCRUD(t, nc) })
	t.Run("Workspace_SaveUpdate", func(t *testing.T) { testWorkspaceSaveUpdate(t, nc) })
	t.Run("Workspace_FindByName_Alias", func(t *testing.T) { testWorkspaceFindByNameAlias(t, nc) })
	t.Run("Workspace_FindByAliases", func(t *testing.T) { testWorkspaceFindByAliases(t, nc) })
	t.Run("Workspace_FindByIDs", func(t *testing.T) { testWorkspaceFindByIDs(t, nc) })
	t.Run("Workspace_FindByUser", func(t *testing.T) { testWorkspaceFindByUser(t, nc) })
	t.Run("Workspace_FindByIntegration", func(t *testing.T) { testWorkspaceFindByIntegration(t, nc) })
	t.Run("Workspace_LeaveAllAsIntegration", func(t *testing.T) { testWorkspaceLeaveAllAsIntegration(t, nc) })
	t.Run("Workspace_SaveAll_RemoveAll", func(t *testing.T) { testWorkspaceSaveAllRemoveAll(t, nc) })
	t.Run("Workspace_Remove", func(t *testing.T) { testWorkspaceRemove(t, nc) })
	t.Run("Workspace_Filtered", func(t *testing.T) { testWorkspaceFiltered(t, nc) })
	t.Run("Role_CRUD", func(t *testing.T) { testRoleCRUD(t, nc) })
	t.Run("Role_FindAll_FindByIDs", func(t *testing.T) { testRoleFindAllAndByIDs(t, nc) })
	t.Run("Permittable_RoleQueries", func(t *testing.T) { testPermittable(t, nc) })
	t.Run("Permittable_WorkspaceRoles", func(t *testing.T) { testPermittableWorkspaceRoles(t, nc) })
	t.Run("Permittable_FindByUserIDs_SaveMany", func(t *testing.T) { testPermittableFindByUserIDsAndSaveMany(t, nc) })
	t.Run("Permittable_NotFound", func(t *testing.T) { testPermittableNotFound(t, nc) })
	t.Run("Config_LockLoadSave", func(t *testing.T) { testConfig(t, nc) })
	t.Run("Config_SaveAuth", func(t *testing.T) { testConfigSaveAuth(t, nc) })
	t.Run("Transaction_CommitRollback", func(t *testing.T) { testTransaction(t, nc) })
	runLegal(t, nc)
	runPolicyAcceptance(t, nc)
	runOutbox(t, nc)
	runMaintenance(t, nc)
	runInvitation(t, nc)
}

func newUser(t *testing.T, name, email string) *user.User {
	t.Helper()
	u, err := user.New().NewID().Name(name).Email(email).Workspace(id.NewWorkspaceID()).Build()
	require.NoError(t, err)
	return u
}

func timeFixed() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }

func newWorkspace(t *testing.T, name string, owner id.UserID) *workspace.Workspace {
	t.Helper()
	ws, err := workspace.New().NewID().Name(name).
		Members(map[id.UserID]workspace.Member{owner: {Role: role.RoleOwner, InvitedBy: owner}}).Build()
	require.NoError(t, err)
	return ws
}

func testUserCRUD(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	wid := id.NewWorkspaceID()
	u, err := user.New().ID(uid).Name("alice").Email("alice@example.com").Workspace(wid).Alias("alice").Build()
	require.NoError(t, err)

	require.NoError(t, c.User.Create(ctx, u))
	got, err := c.User.FindByID(ctx, uid)
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", got.Email())

	byEmail, err := c.User.FindByEmail(ctx, "alice@example.com")
	require.NoError(t, err)
	assert.Equal(t, uid, byEmail.ID())

	_, err = c.User.FindByEmail(ctx, "nobody@example.com")
	assert.ErrorIs(t, err, rerror.ErrNotFound)

	require.NoError(t, c.User.Remove(ctx, uid))
	_, err = c.User.FindByID(ctx, uid)
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testUserSaveUpdate(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u := newUser(t, "save-me", "save@example.com")
	require.NoError(t, c.User.Save(ctx, u))

	u.UpdateName("renamed")
	require.NoError(t, c.User.Save(ctx, u))

	got, err := c.User.FindByID(ctx, u.ID())
	require.NoError(t, err)
	assert.Equal(t, "renamed", got.Name())
}

func testUserFindAll(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	a := newUser(t, "all-a", "alla@example.com")
	b := newUser(t, "all-b", "allb@example.com")
	require.NoError(t, c.User.Create(ctx, a))
	require.NoError(t, c.User.Create(ctx, b))
	all, err := c.User.FindAll(ctx)
	require.NoError(t, err)
	ids := map[id.UserID]bool{}
	for _, u := range all {
		ids[u.ID()] = true
	}
	assert.True(t, ids[a.ID()] && ids[b.ID()])
}

func testUserFindByNameAliasEmail(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u, err := user.New().NewID().Name("Findable").Alias("findalias").Email("find@example.com").
		Workspace(id.NewWorkspaceID()).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))

	byName, err := c.User.FindByName(ctx, "Findable")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byName.ID())

	byAlias, err := c.User.FindByAlias(ctx, "findalias")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byAlias.ID())

	byNOE, err := c.User.FindByNameOrEmail(ctx, "find@example.com")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byNOE.ID())
	byNOE2, err := c.User.FindByNameOrEmail(ctx, "Findable")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byNOE2.ID())
}

func testUserFindByNameOrAlias(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u, err := user.New().NewID().Name("Zaphod").Alias("zalias").Email("z@example.com").
		Workspace(id.NewWorkspaceID()).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))

	res, err := c.User.FindByNameOrAlias(ctx, "Zaphod")
	require.NoError(t, err)
	require.NotEmpty(t, res)
	assert.Equal(t, u.ID(), res[0].ID())
}

func testUserFindByNameOrAliasSubstring(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	if !caps.SubstringSearch {
		t.Skip("backend does not implement case-insensitive substring FindByNameOrAlias")
	}
	ctx := context.Background()
	u, err := user.New().NewID().Name("Beeblebrox").Alias("president").Email("bb@example.com").
		Workspace(id.NewWorkspaceID()).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))

	res, err := c.User.FindByNameOrAlias(ctx, "EBLEB")
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, u.ID(), res[0].ID())
}

func testUserFindByNameOrAliasLimit(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	if !caps.EnforcesLimit {
		t.Skip("backend does not enforce FindByNameOrAlias result limit")
	}
	ctx := context.Background()
	for i := range 51 {
		u, err := user.New().NewID().
			Name(fmt.Sprintf("LimitTest%02d", i)).
			Alias(fmt.Sprintf("limitalias%02d", i)).
			Email(fmt.Sprintf("limit%02d@example.com", i)).
			Workspace(id.NewWorkspaceID()).Build()
		require.NoError(t, err)
		require.NoError(t, c.User.Create(ctx, u))
	}

	res, err := c.User.FindByNameOrAlias(ctx, "LimitTest")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(res), 50)
}

func testUserCaseInsensitiveEmailAlias(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	if !caps.CaseInsensitiveEmail {
		t.Skip("backend does not match email/alias case-insensitively")
	}
	ctx := context.Background()
	u, err := user.New().NewID().Name("ci").Email("Mixed@Example.com").Alias("MixedAlias").
		Workspace(id.NewWorkspaceID()).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))

	byEmail, err := c.User.FindByEmail(ctx, "mixed@example.COM")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byEmail.ID())

	byAlias, err := c.User.FindByAlias(ctx, "mixedalias")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byAlias.ID())
}

func testUserFindBySub(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u, err := user.New().NewID().Name("b").Email("b@example.com").
		Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom("sub-xyz")}).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))
	got, err := c.User.FindBySub(ctx, "sub-xyz")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), got.ID())
}

func testUserFindBySubOrCreate(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u, err := user.New().NewID().Name("soc").Email("soc@example.com").
		Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom("sub-soc")}).Build()
	require.NoError(t, err)

	created, err := c.User.FindBySubOrCreate(ctx, u, "sub-soc")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), created.ID())

	again, err := c.User.FindBySubOrCreate(ctx, newUser(t, "other", "other@example.com"), "sub-soc")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), again.ID())
}

func testUserFindBySubExactSub(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	a, err := user.New().NewID().Name("suba").Email("suba@example.com").
		Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom("auth0|aaa"), user.AuthFrom("bare-aaa")}).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, a))

	for _, sub := range []string{"auth0|bbb", "bare-bbb"} {
		_, err = c.User.FindBySub(ctx, sub)
		assert.ErrorIs(t, err, rerror.ErrNotFound, "unknown sub %q must not match another user's sub", sub)
	}

	b, err := user.New().NewID().Name("subb").Email("subb@example.com").
		Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom("auth0|bbb")}).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, b))

	for range 20 {
		got, err := c.User.FindBySub(ctx, "auth0|bbb")
		require.NoError(t, err)
		require.Equal(t, b.ID(), got.ID())
		got, err = c.User.FindBySub(ctx, "auth0|aaa")
		require.NoError(t, err)
		require.Equal(t, a.ID(), got.ID())
		got, err = c.User.FindBySub(ctx, "bare-aaa")
		require.NoError(t, err)
		require.Equal(t, a.ID(), got.ID())
	}
}

func testUserFindBySubOrCreateExactSub(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	a, err := user.New().NewID().Name("soca").Email("soca@example.com").
		Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom("auth0|soc-aaa"), user.AuthFrom("soc-bare-aaa")}).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, a))

	for i, sub := range []string{"auth0|soc-bbb", "soc-bare-bbb"} {
		b, err := user.New().NewID().Name(fmt.Sprintf("socb%d", i)).Email(fmt.Sprintf("socb%d@example.com", i)).
			Workspace(id.NewWorkspaceID()).Auths([]user.Auth{user.AuthFrom(sub)}).Build()
		require.NoError(t, err)
		got, err := c.User.FindBySubOrCreate(ctx, b, sub)
		require.NoError(t, err)
		assert.Equal(t, b.ID(), got.ID(), "sub %q must create a new user, not return another user's", sub)

		stored, err := c.User.FindByID(ctx, b.ID())
		require.NoError(t, err)
		assert.Equal(t, b.ID(), stored.ID())
	}
}

func testUserFindByVerification(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	v := user.VerificationFrom("code-123", timeFixed(), false)
	u, err := user.New().NewID().Name("v").Email("v@example.com").Workspace(id.NewWorkspaceID()).
		Verification(v).PasswordReset(&user.PasswordReset{Token: "tok-456", CreatedAt: timeFixed()}).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))

	byCode, err := c.User.FindByVerification(ctx, "code-123")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byCode.ID())

	byTok, err := c.User.FindByPasswordResetRequest(ctx, "tok-456")
	require.NoError(t, err)
	assert.Equal(t, u.ID(), byTok.ID())
}

func createUserWithVerification(t *testing.T, c *repo.Container, v *user.Verification) id.UserID {
	t.Helper()
	u, err := user.New().NewID().Name("v").Email("v@example.com").Workspace(id.NewWorkspaceID()).Verification(v).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(context.Background(), u))
	return u.ID()
}

func assertVerification(t *testing.T, c *repo.Container, uid id.UserID, want *user.Verification) {
	t.Helper()
	u, err := c.User.FindByID(context.Background(), uid)
	require.NoError(t, err)
	got := u.Verification()
	assert.Equal(t, want.Code(), got.Code())
	assert.Equal(t, want.IsVerified(), got.IsVerified())
	assert.True(t, want.Expiration().Equal(got.Expiration()), "%s %s", want.Expiration(), got.Expiration())
}

func testUserClaimVerification(t *testing.T, nc Factory) {
	now := timeFixed()
	claim := user.VerificationFrom("claim", now.Add(5*time.Minute), false)
	for name, tt := range map[string]struct {
		held *user.Verification
		want bool
	}{
		"no verification":     {want: true},
		"no expiration":       {held: user.VerificationFrom("old", time.Time{}, false), want: true},
		"expired":             {held: user.VerificationFrom("old", now.Add(-time.Second), false), want: true},
		"valid":               {held: user.VerificationFrom("old", now.Add(time.Second), false)},
		"verified":            {held: user.VerificationFrom("old", now.Add(time.Hour), true)},
		"verified long since": {held: user.VerificationFrom("", time.Time{}, true)},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, done := nc(t)
			defer done()
			uid := createUserWithVerification(t, c, tt.held)

			ok, err := c.User.ClaimVerification(context.Background(), uid, claim, now)
			require.NoError(t, err)
			assert.Equal(t, tt.want, ok)
			if tt.want {
				assertVerification(t, c, uid, claim)
			} else {
				assertVerification(t, c, uid, tt.held)
			}
		})
	}
	t.Run("no user", func(t *testing.T) {
		c, _, done := nc(t)
		defer done()
		ok, err := c.User.ClaimVerification(context.Background(), id.NewUserID(), claim, now)
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func testUserClaimVerificationOneWinner(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	uid := createUserWithVerification(t, c, nil)
	now := timeFixed()

	var won atomic.Int32
	var wg sync.WaitGroup
	for n := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := c.User.ClaimVerification(context.Background(), uid,
				user.VerificationFrom(fmt.Sprint(n), now.Add(5*time.Minute), false), now)
			assert.NoError(t, err)
			if ok {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, int32(1), won.Load())
}

func testUserExtendVerification(t *testing.T, nc Factory) {
	held := timeFixed()
	until := held.Add(24 * time.Hour)
	for name, tt := range map[string]struct {
		held *user.Verification
		want *user.Verification
	}{
		"same code":       {held: user.VerificationFrom("claim", held, false), want: user.VerificationFrom("claim", until, false)},
		"another code":    {held: user.VerificationFrom("newer", held, false)},
		"used meanwhile":  {held: user.VerificationFrom("claim", held, true)},
		"no verification": {},
	} {
		t.Run(name, func(t *testing.T) {
			c, _, done := nc(t)
			defer done()
			uid := createUserWithVerification(t, c, tt.held)

			ok, err := c.User.ExtendVerification(context.Background(), uid, "claim", until)
			require.NoError(t, err)
			assert.Equal(t, tt.want != nil, ok)
			if tt.want == nil {
				tt.want = tt.held
			}
			assertVerification(t, c, uid, tt.want)
		})
	}
}

func testUserStorePasswordReset(t *testing.T, nc Factory) {
	ctx := context.Background()
	now := timeFixed()
	pr := &user.PasswordReset{Token: "tok", CreatedAt: now}

	t.Run("keeps a claim made after the read", func(t *testing.T) {
		c, _, done := nc(t)
		defer done()
		uid := createUserWithVerification(t, c, nil)
		read, err := c.User.FindByEmail(ctx, "v@example.com")
		require.NoError(t, err)
		claim := user.VerificationFrom("claim", now.Add(5*time.Minute), false)
		ok, err := c.User.ClaimVerification(ctx, uid, claim, now)
		require.NoError(t, err)
		require.True(t, ok)

		ok, err = c.User.StorePasswordReset(ctx, read.ID(), "v@example.com", pr)
		require.NoError(t, err)
		assert.True(t, ok)

		ok, err = c.User.ClaimVerification(ctx, uid, user.VerificationFrom("second", now.Add(5*time.Minute), false), now)
		require.NoError(t, err)
		assert.False(t, ok)
		assertVerification(t, c, uid, claim)
		u, err := c.User.FindByPasswordResetRequest(ctx, "tok")
		require.NoError(t, err)
		assert.Equal(t, uid, u.ID())
		assert.True(t, now.Equal(u.PasswordReset().CreatedAt))
	})

	t.Run("an address the user no longer has", func(t *testing.T) {
		c, _, done := nc(t)
		defer done()
		uid := createUserWithVerification(t, c, nil)
		u, err := c.User.FindByID(ctx, uid)
		require.NoError(t, err)
		u = u.Clone()
		require.NoError(t, u.UpdateEmail("new@example.com"))
		require.NoError(t, c.User.Save(ctx, u))

		ok, err := c.User.StorePasswordReset(ctx, uid, "v@example.com", pr)
		require.NoError(t, err)
		assert.False(t, ok)
		u, err = c.User.FindByID(ctx, uid)
		require.NoError(t, err)
		assert.Equal(t, "new@example.com", u.Email())
		assert.Nil(t, u.PasswordReset())
	})

	t.Run("another case of the address", func(t *testing.T) {
		c, caps, done := nc(t)
		defer done()
		uid := createUserWithVerification(t, c, nil)
		ok, err := c.User.StorePasswordReset(ctx, uid, "V@Example.com", pr)
		require.NoError(t, err)
		assert.Equal(t, caps.CaseInsensitiveEmail, ok)
	})

	t.Run("no user", func(t *testing.T) {
		c, _, done := nc(t)
		defer done()
		ok, err := c.User.StorePasswordReset(ctx, id.NewUserID(), "v@example.com", pr)
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func testUserDuplicateEmail(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	if !caps.UniqueEmail {
		t.Skip("backend does not enforce unique email")
	}
	ctx := context.Background()
	require.NoError(t, c.User.Create(ctx, newUser(t, "a", "dup@example.com")))
	err := c.User.Create(ctx, newUser(t, "b", "DUP@example.com"))
	assert.ErrorIs(t, err, user.ErrDuplicatedUser)
}

func testUserFindByIDsOrdering(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	a := newUser(t, "a", "a1@example.com")
	b := newUser(t, "b", "b1@example.com")
	require.NoError(t, c.User.Create(ctx, a))
	require.NoError(t, c.User.Create(ctx, b))
	missing := id.NewUserID()
	got, err := c.User.FindByIDs(ctx, user.IDList{b.ID(), missing, a.ID()})
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, b.ID(), got[0].ID())
	assert.Nil(t, got[1])
	assert.Equal(t, a.ID(), got[2].ID())
}

func testUserSearch(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u, err := user.New().NewID().Name("Charlie Brown").Email("charlie@example.com").Workspace(id.NewWorkspaceID()).Build()
	require.NoError(t, err)
	require.NoError(t, c.User.Create(ctx, u))
	res, err := c.User.SearchByKeyword(ctx, "charl")
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, u.ID(), res[0].ID())

	res, err = c.User.SearchByKeyword(ctx, "CHARLIE@example.com")
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, u.ID(), res[0].ID())

	for _, partial := range []string{"example.com", "charlie@exam", "@example.com"} {
		res, err = c.User.SearchByKeyword(ctx, partial)
		require.NoError(t, err)
		assert.Empty(t, res, partial)
	}
}

func testUserPagination(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	if !caps.RealPagination {
		t.Skip("backend does not implement real pagination")
	}
	ctx := context.Background()
	ids := user.IDList{}
	for i := 0; i < 5; i++ {
		u := newUser(t, "p", id.NewUserID().String()+"@example.com")
		require.NoError(t, c.User.Create(ctx, u))
		ids = append(ids, u.ID())
	}
	first := int64(2)
	list, info, err := c.User.FindByIDsWithPagination(ctx, ids, nil, usecasex.CursorPagination{First: &first}.Wrap())
	require.NoError(t, err)
	assert.Len(t, list, 2)
	assert.True(t, info.HasNextPage)
}

func testWorkspaceCRUD(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	ws := newWorkspace(t, "team", uid)
	require.NoError(t, c.Workspace.Create(ctx, ws))
	got, err := c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.Equal(t, "team", got.Name())
	assert.Contains(t, got.Members().Users(), uid)

	_, err = c.Workspace.FindByID(ctx, id.NewWorkspaceID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testWorkspaceSaveUpdate(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	ws := newWorkspace(t, "before", id.NewUserID())
	require.NoError(t, c.Workspace.Create(ctx, ws))
	ws.Rename("after")
	require.NoError(t, c.Workspace.Save(ctx, ws))
	got, err := c.Workspace.FindByID(ctx, ws.ID())
	require.NoError(t, err)
	assert.Equal(t, "after", got.Name())
}

func testWorkspaceFindByNameAlias(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	ws, err := workspace.New().NewID().Name("named-ws").Alias("wsalias").
		Members(map[id.UserID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).Build()
	require.NoError(t, err)
	require.NoError(t, c.Workspace.Create(ctx, ws))

	byName, err := c.Workspace.FindByName(ctx, "named-ws")
	require.NoError(t, err)
	assert.Equal(t, ws.ID(), byName.ID())

	byAlias, err := c.Workspace.FindByAlias(ctx, "wsalias")
	require.NoError(t, err)
	assert.Equal(t, ws.ID(), byAlias.ID())

	_, err = c.Workspace.FindByName(ctx, "")
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testWorkspaceFindByAliases(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	ws, err := workspace.New().NewID().Name("a-ws").Alias("alias-a").
		Members(map[id.UserID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).Build()
	require.NoError(t, err)
	require.NoError(t, c.Workspace.Create(ctx, ws))

	list, err := c.Workspace.FindByAliases(ctx, []string{"alias-a", "missing-alias"})
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, ws.ID(), list[0].ID())
}

func testWorkspaceFindByIDs(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	a := newWorkspace(t, "wa", uid)
	b := newWorkspace(t, "wb", uid)
	require.NoError(t, c.Workspace.Create(ctx, a))
	require.NoError(t, c.Workspace.Create(ctx, b))

	got, err := c.Workspace.FindByIDs(ctx, id.WorkspaceIDList{b.ID(), id.NewWorkspaceID(), a.ID()})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, []id.WorkspaceID{b.ID(), a.ID()}, []id.WorkspaceID{got[0].ID(), got[1].ID()})
}

func testWorkspaceFindByUser(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	ws := newWorkspace(t, "w", uid)
	require.NoError(t, c.Workspace.Create(ctx, ws))
	list, err := c.Workspace.FindByUser(ctx, uid)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, ws.ID(), list[0].ID())
}

func testWorkspaceFindByIntegration(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	iid := id.NewIntegrationID()
	ws, err := workspace.New().NewID().Name("wi").
		Members(map[id.UserID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).
		Integrations(map[id.IntegrationID]workspace.Member{iid: {Role: role.RoleOwner, InvitedBy: uid}}).Build()
	require.NoError(t, err)
	require.NoError(t, c.Workspace.Create(ctx, ws))

	one, err := c.Workspace.FindByIntegration(ctx, iid)
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, ws.ID(), one[0].ID())

	many, err := c.Workspace.FindByIntegrations(ctx, id.IntegrationIDList{iid})
	require.NoError(t, err)
	require.Len(t, many, 1)
	assert.Equal(t, ws.ID(), many[0].ID())
}

func seedLeaveAllWorkspaces(t *testing.T, c *repo.Container, iid, other id.IntegrationID) (member id.WorkspaceIDList, untouched id.WorkspaceID) {
	t.Helper()
	ctx := context.Background()
	uid := id.NewUserID()
	build := func(name string, integrations map[id.IntegrationID]workspace.Member) *workspace.Workspace {
		ws, err := workspace.New().NewID().Name(name).Alias(name + "-" + id.NewWorkspaceID().String()).
			Members(map[id.UserID]workspace.Member{uid: {Role: role.RoleOwner, InvitedBy: uid}}).
			Integrations(integrations).Build()
		require.NoError(t, err)
		require.NoError(t, c.Workspace.Save(ctx, ws))
		return ws
	}
	a := build("la", map[id.IntegrationID]workspace.Member{iid: {Role: role.RoleWriter, InvitedBy: uid}, other: {Role: role.RoleReader, InvitedBy: uid}})
	b := build("lb", map[id.IntegrationID]workspace.Member{iid: {Role: role.RoleMaintainer, InvitedBy: uid}})
	o := build("lo", map[id.IntegrationID]workspace.Member{other: {Role: role.RoleOwner, InvitedBy: uid}})
	return id.WorkspaceIDList{a.ID(), b.ID()}, o.ID()
}

func testWorkspaceLeaveAllAsIntegration(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	iid, other := id.NewIntegrationID(), id.NewIntegrationID()
	member, untouched := seedLeaveAllWorkspaces(t, c, iid, other)
	uc := interactor.NewWorkspace(c, nil, nil)
	op := &workspace.Operator{Integration: &iid, Client: &workspace.Client{ID: "c"}}

	ms, err := uc.ActingIntegrationMemberships(ctx, op)
	require.NoError(t, err)
	roles := map[id.WorkspaceID]role.RoleType{}
	for _, m := range ms {
		roles[m.Workspace.ID()] = m.Role
	}
	assert.Equal(t, map[id.WorkspaceID]role.RoleType{member[0]: role.RoleWriter, member[1]: role.RoleMaintainer}, roles)

	res, err := uc.LeaveAllAsIntegration(ctx, op)
	require.NoError(t, err)
	assert.ElementsMatch(t, member, res.Removed)
	assert.Empty(t, res.Failed)

	left, err := c.Workspace.FindByIntegration(ctx, iid)
	if err != nil {
		require.ErrorIs(t, err, rerror.ErrNotFound)
	}
	assert.Empty(t, left)
	a, err := c.Workspace.FindByID(ctx, member[0])
	require.NoError(t, err)
	assert.Equal(t, role.RoleReader, a.Members().IntegrationRole(other))
	o, err := c.Workspace.FindByID(ctx, untouched)
	require.NoError(t, err)
	assert.Equal(t, role.RoleOwner, o.Members().IntegrationRole(other))

	again, err := uc.LeaveAllAsIntegration(ctx, op)
	require.NoError(t, err)
	assert.Empty(t, again.Removed)
	assert.Empty(t, again.Failed)
}

func testWorkspaceSaveAllRemoveAll(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	a := newWorkspace(t, "sa", uid)
	b := newWorkspace(t, "sb", uid)
	require.NoError(t, c.Workspace.SaveAll(ctx, workspace.List{a, b}))

	got, err := c.Workspace.FindByIDs(ctx, id.WorkspaceIDList{a.ID(), b.ID()})
	require.NoError(t, err)
	assert.Len(t, got, 2)

	require.NoError(t, c.Workspace.RemoveAll(ctx, id.WorkspaceIDList{a.ID(), b.ID()}))
	_, err = c.Workspace.FindByID(ctx, a.ID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testWorkspaceRemove(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	ws := newWorkspace(t, "to-remove", id.NewUserID())
	require.NoError(t, c.Workspace.Create(ctx, ws))
	require.NoError(t, c.Workspace.Remove(ctx, ws.ID()))
	_, err := c.Workspace.FindByID(ctx, ws.ID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testWorkspaceFiltered(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	if !caps.EnforcesFilter {
		t.Skip("backend does not enforce workspace filter")
	}
	ctx := context.Background()
	uid := id.NewUserID()
	visible := newWorkspace(t, "v", uid)
	hidden := newWorkspace(t, "h", uid)
	require.NoError(t, c.Workspace.Create(ctx, visible))
	require.NoError(t, c.Workspace.Create(ctx, hidden))

	f := c.Workspace.Filtered(workspace.WorkspaceFilter{
		Readable: id.WorkspaceIDList{visible.ID()},
		Writable: id.WorkspaceIDList{visible.ID()},
	})

	_, err := f.FindByIDs(ctx, id.WorkspaceIDList{hidden.ID()})
	assert.Error(t, err)

	got, err := f.FindByIDs(ctx, id.WorkspaceIDList{visible.ID()})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, visible.ID(), got[0].ID())

	assert.Error(t, f.Save(ctx, hidden))
	assert.NoError(t, f.Save(ctx, visible))
}

func testRoleCRUD(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	rl, err := role.New().NewID().Name("admin").Build()
	require.NoError(t, err)
	require.NoError(t, c.Role.Save(ctx, *rl))
	got, err := c.Role.FindByName(ctx, "admin")
	require.NoError(t, err)
	assert.Equal(t, rl.ID(), got.ID())
	byID, err := c.Role.FindByID(ctx, rl.ID())
	require.NoError(t, err)
	assert.Equal(t, "admin", byID.Name())
	require.NoError(t, c.Role.Remove(ctx, rl.ID()))
	_, err = c.Role.FindByID(ctx, rl.ID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testRoleFindAllAndByIDs(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	r1, _ := role.New().NewID().Name("r-one").Build()
	r2, _ := role.New().NewID().Name("r-two").Build()
	require.NoError(t, c.Role.Save(ctx, *r1))
	require.NoError(t, c.Role.Save(ctx, *r2))

	all, err := c.Role.FindAll(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(all), 2)

	got, err := c.Role.FindByIDs(ctx, id.RoleIDList{r1.ID(), id.NewRoleID(), r2.ID()})
	require.NoError(t, err)
	require.Len(t, got, 2)
	found := map[id.RoleID]bool{}
	for _, r := range got {
		require.NotNil(t, r)
		found[r.ID()] = true
	}
	assert.True(t, found[r1.ID()] && found[r2.ID()])
}

func newPermittable(t *testing.T, uid id.UserID, rids ...id.RoleID) permittable.Permittable {
	t.Helper()
	p, err := permittable.New().NewID().UserID(uid).RoleIDs(rids).Build()
	require.NoError(t, err)
	return *p
}

func testPermittable(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	rid := id.NewRoleID()
	require.NoError(t, c.Permittable.Save(ctx, newPermittable(t, uid, rid)))

	got, err := c.Permittable.FindByUserID(ctx, uid)
	require.NoError(t, err)
	assert.Equal(t, uid, got.UserID())

	byRole, err := c.Permittable.FindByRoleID(ctx, rid)
	require.NoError(t, err)
	require.Len(t, byRole, 1)
	assert.Equal(t, uid, byRole[0].UserID())
}

func testPermittableWorkspaceRoles(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	rid := id.NewRoleID()
	wid := id.NewWorkspaceID()
	p, err := permittable.New().NewID().UserID(uid).RoleIDs([]id.RoleID{rid}).
		WorkspaceRoles([]permittable.WorkspaceRole{permittable.NewWorkspaceRole(wid, rid)}).Build()
	require.NoError(t, err)
	require.NoError(t, c.Permittable.Save(ctx, *p))

	got, err := c.Permittable.FindByUserID(ctx, uid)
	require.NoError(t, err)
	require.Len(t, got.WorkspaceRoles(), 1)
	wr := got.WorkspaceRoles()[0]
	assert.Equal(t, wid, wr.ID())
	assert.Equal(t, rid, wr.RoleID())
}

func testPermittableFindByUserIDsAndSaveMany(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	u1, u2 := id.NewUserID(), id.NewUserID()
	p1 := newPermittable(t, u1, id.NewRoleID())
	p2 := newPermittable(t, u2, id.NewRoleID())
	require.NoError(t, c.Permittable.SaveMany(ctx, permittable.List{&p1, &p2}))

	got, err := c.Permittable.FindByUserIDs(ctx, user.IDList{u1, u2})
	require.NoError(t, err)
	assert.Len(t, got, 2)

	// Outside a transaction it finds the same rows and releases any lock.
	locked, err := c.Permittable.FindByUserIDsForUpdate(ctx, user.IDList{u2, u1, id.NewUserID()})
	require.NoError(t, err)
	require.Len(t, locked, 2)
	assert.ElementsMatch(t, []id.UserID{u1, u2}, []id.UserID{locked[0].UserID(), locked[1].UserID()})

	_, err = c.Permittable.FindByUserIDsForUpdate(ctx, user.IDList{id.NewUserID()})
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testPermittableNotFound(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	_, err := c.Permittable.FindByUserID(ctx, id.NewUserID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
	// FindByRoleID returns ErrNotFound on empty result for mongo parity
	_, err = c.Permittable.FindByRoleID(ctx, id.NewRoleID())
	assert.ErrorIs(t, err, rerror.ErrNotFound)
}

func testConfig(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	cfg, err := c.Config.LockAndLoad(ctx)
	require.NoError(t, err)
	if cfg == nil {
		cfg = &config.Config{}
	}
	cfg.Migration = 7
	require.NoError(t, c.Config.SaveAndUnlock(ctx, cfg))

	reloaded, err := c.Config.LockAndLoad(ctx)
	require.NoError(t, err)
	require.NotNil(t, reloaded)
	assert.Equal(t, int64(7), reloaded.Migration)
	require.NoError(t, c.Config.Unlock(ctx))
}

func testConfigSaveAuth(t *testing.T, nc Factory) {
	c, _, done := nc(t)
	defer done()
	ctx := context.Background()
	require.NoError(t, c.Config.SaveAuth(ctx, &config.Auth{Cert: "cert-x", Key: "key-y"}))

	cfg, err := c.Config.LockAndLoad(ctx)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	require.NotNil(t, cfg.Auth)
	assert.Equal(t, "cert-x", cfg.Auth.Cert)
	assert.Equal(t, "key-y", cfg.Auth.Key)
	require.NoError(t, c.Config.Unlock(ctx))
}

func testTransaction(t *testing.T, nc Factory) {
	c, caps, done := nc(t)
	defer done()
	ctx := context.Background()
	uid := id.NewUserID()
	_ = usecasex.DoTransaction(ctx, c.Transaction, 0, func(ctx context.Context) error {
		u, err := user.New().ID(uid).Name("tx").Email("tx@example.com").Workspace(id.NewWorkspaceID()).Build()
		require.NoError(t, err)
		require.NoError(t, c.User.Create(ctx, u))
		return assert.AnError
	})
	_, err := c.User.FindByID(ctx, uid)
	if caps.RealTransactions {
		assert.ErrorIs(t, err, rerror.ErrNotFound)
	}
}
