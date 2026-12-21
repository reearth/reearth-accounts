package workspace

import (
	"fmt"
	"maps"
	"sort"
	"sync"

	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
	"github.com/samber/lo"
)

var (
	ErrUserAlreadyJoined             = rerror.NewE(i18n.T("user already joined"))
	ErrCannotModifyPersonalWorkspace = rerror.NewE(i18n.T("personal workspace cannot be modified"))
	ErrTargetUserNotInTheWorkspace   = rerror.NewE(i18n.T("target user does not exist in the workspace"))
	ErrInvalidWorkspaceName          = rerror.NewE(i18n.T("invalid workspace name"))
	ErrNoSpecifiedUsers              = rerror.NewE(i18n.T("no specified users for removal"))
	ErrCannotChangeRoleToOwner       = rerror.NewE(i18n.T("cannot change role to owner"))
)

type Member struct {
	Disabled   bool
	ExternalID string
	Host       string
	// InvitationID is the invitation whose acceptance added this member, or
	// nil for a member added directly.
	InvitationID InvitationID
	InvitedBy    UserID
	Role         role.RoleType
}

type Members struct {
	users        map[UserID]Member
	integrations map[IntegrationID]Member
	fixed        bool
	mu           sync.RWMutex
}

func NewMembers() *Members {
	return &Members{
		users:        make(map[UserID]Member),
		integrations: make(map[IntegrationID]Member),
	}
}

func NewMembersWith(users map[UserID]Member, integrations map[IntegrationID]Member, fixed bool) *Members {
	m := &Members{
		users:        maps.Clone(users),
		integrations: maps.Clone(integrations),
		fixed:        fixed,
	}
	return m
}

func InitMembers(u UserID) *Members {
	return NewMembersWith(
		map[UserID]Member{
			u: {
				Role:      role.RoleOwner,
				Disabled:  false,
				InvitedBy: u,
			},
		},
		nil,
		true,
	)
}

func (m *Members) Clone() *Members {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	return &Members{
		users:        maps.Clone(m.users),
		integrations: maps.Clone(m.integrations),
		fixed:        m.fixed,
	}
}

func (m *Members) Users() map[UserID]Member {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return maps.Clone(m.users)
}

func (m *Members) UserIDs() []UserID {
	m.mu.RLock()
	defer m.mu.RUnlock()

	users := lo.Keys(m.users)
	sort.SliceStable(users, func(a, b int) bool {
		return users[a].Compare(users[b]) > 0
	})
	return users
}

func (m *Members) Integrations() map[IntegrationID]Member {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return maps.Clone(m.integrations)
}

func (m *Members) IntegrationIDs() []IntegrationID {
	m.mu.RLock()
	defer m.mu.RUnlock()

	integrations := lo.Keys(m.integrations)
	sort.SliceStable(integrations, func(a, b int) bool {
		return integrations[a].Compare(integrations[b]) > 0
	})
	return integrations
}

func (m *Members) HasUser(u UserID) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, ok := m.users[u]
	return ok
}

func (m *Members) HasIntegration(i IntegrationID) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	_, ok := m.integrations[i]
	return ok
}

func (m *Members) User(u UserID) *Member {
	m.mu.RLock()
	defer m.mu.RUnlock()

	um, ok := m.users[u]
	if ok {
		return &um
	}
	return nil
}

func (m *Members) Integration(i IntegrationID) *Member {
	m.mu.RLock()
	defer m.mu.RUnlock()

	im, ok := m.integrations[i]
	if ok {
		return &im
	}
	return nil
}

func (m *Members) Count() int {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return len(m.users)
}

func (m *Members) UserRole(u UserID) role.RoleType {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.users[u].Role
}

func (m *Members) IntegrationRole(iId IntegrationID) role.RoleType {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.integrations[iId].Role
}

func (m *Members) IsEmpty() bool {
	return m.Count() == 0
}

func (m *Members) Fixed() bool {
	return m != nil && m.fixed
}

func (m *Members) IsOnlyOwner(u UserID) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	activeOwners := 0
	for _, mem := range m.users {
		if mem.Role == role.RoleOwner && !mem.Disabled {
			activeOwners++
		}
	}
	return activeOwners == 1 && m.users[u].Role == role.RoleOwner && !m.users[u].Disabled
}

func (m *Members) IsOwnerOrMaintainer(u UserID) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return m.users[u].Role == role.RoleOwner || m.users[u].Role == role.RoleMaintainer
}

func (m *Members) UpdateUserRole(u UserID, role role.RoleType) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.fixed {
		return ErrCannotModifyPersonalWorkspace
	}
	if !role.Valid() {
		return nil
	}
	if _, ok := m.users[u]; !ok {
		return ErrTargetUserNotInTheWorkspace
	}
	mm := m.users[u]
	mm.Role = role
	m.users[u] = mm
	return nil
}

func (m *Members) UpdateIntegrationRole(iId IntegrationID, r role.RoleType) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if r == role.RoleOwner {
		return ErrCannotChangeRoleToOwner
	}
	if !r.Valid() {
		return nil
	}
	if _, ok := m.integrations[iId]; !ok {
		return ErrTargetUserNotInTheWorkspace
	}
	mm := m.integrations[iId]
	mm.Role = r
	m.integrations[iId] = mm
	return nil
}

func (m *Members) Join(u *user.User, roleType role.RoleType, i UserID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.fixed {
		return ErrCannotModifyPersonalWorkspace
	}
	if _, ok := m.users[u.ID()]; ok {
		return ErrUserAlreadyJoined
	}
	if roleType == role.RoleType("") {
		roleType = role.RoleReader
	}
	if m.users == nil {
		m.users = map[UserID]Member{}
	}
	m.users[u.ID()] = Member{
		Role:      roleType,
		Disabled:  false,
		InvitedBy: i,
		Host:      u.Host(),
	}
	return nil
}

func (m *Members) addIfAbsent(u UserID, mem Member) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.users[u]; ok {
		return
	}
	if m.users == nil {
		m.users = map[UserID]Member{}
	}
	m.users[u] = mem
}

func (m *Members) AddIntegration(iid IntegrationID, roleType role.RoleType, i UserID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if roleType == role.RoleOwner {
		return ErrCannotChangeRoleToOwner
	}
	if _, ok := m.integrations[iid]; ok {
		return ErrUserAlreadyJoined
	}
	if roleType == role.RoleType("") {
		roleType = role.RoleReader
	}
	if m.integrations == nil {
		m.integrations = map[IntegrationID]Member{}
	}
	m.integrations[iid] = Member{
		Role:      roleType,
		Disabled:  false,
		InvitedBy: i,
	}
	return nil
}

func (m *Members) Leave(u UserID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.fixed {
		return ErrCannotModifyPersonalWorkspace
	}
	if _, ok := m.users[u]; ok {
		delete(m.users, u)
	} else {
		return ErrTargetUserNotInTheWorkspace
	}
	return nil
}

func (m *Members) DeleteIntegration(iid IntegrationID) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.integrations[iid]; ok {
		delete(m.integrations, iid)
	} else {
		return ErrTargetUserNotInTheWorkspace
	}
	return nil
}

func (m *Members) DeleteIntegrations(iids IntegrationIDList) error {
	if len(iids) == 0 {
		return ErrNoSpecifiedUsers
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	var missing []IntegrationID
	for _, iid := range iids {
		if _, ok := m.integrations[iid]; !ok {
			missing = append(missing, iid)
		}
	}

	if len(missing) > 0 {
		return fmt.Errorf("%w: %v", ErrTargetUserNotInTheWorkspace, missing)
	}

	for _, iid := range iids {
		delete(m.integrations, iid)
	}
	return nil
}

func (m *Members) SetUserDisabled(u UserID, disabled bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	mem, ok := m.users[u]
	if !ok {
		return ErrTargetUserNotInTheWorkspace
	}
	mem.Disabled = disabled
	m.users[u] = mem
	return nil
}

func (m *Members) SetUserExternalID(u UserID, externalID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	mem, ok := m.users[u]
	if !ok {
		return ErrTargetUserNotInTheWorkspace
	}
	mem.ExternalID = externalID
	m.users[u] = mem
	return nil
}

func (m *Members) UserByExternalID(externalID string) (UserID, bool) {
	if externalID == "" {
		return UserID{}, false
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for uid, mem := range m.users {
		if mem.ExternalID == externalID {
			return uid, true
		}
	}
	return UserID{}, false
}

func (m *Members) UsersByRole(role role.RoleType) []UserID {
	m.mu.RLock()
	defer m.mu.RUnlock()

	users := make([]UserID, 0, len(m.users))
	for u, m := range m.users {
		if m.Role == role {
			users = append(users, u)
		}
	}

	sort.SliceStable(users, func(a, b int) bool {
		return users[a].Compare(users[b]) > 0
	})

	return users
}
