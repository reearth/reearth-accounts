// Package invitation holds workspace invitations (ADR-0005). An invitation
// leaves pending through one conditional write, so of two racing answers one
// wins and the other finds the invitation no longer pending.
package invitation

import (
	"errors"
	"strings"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
)

type ID = id.InvitationID
type UserID = id.UserID
type WorkspaceID = id.WorkspaceID

var NewID = id.NewInvitationID

const (
	DefaultTTL = 7 * 24 * time.Hour
	MinTTL     = time.Hour
	MaxTTL     = 30 * 24 * time.Hour
)

type State string

const (
	StatePending  State = "pending"
	StateAccepted State = "accepted"
	StateDeclined State = "declined"
	StateExpired  State = "expired"
	StateRevoked  State = "revoked"
)

var States = []State{StatePending, StateAccepted, StateDeclined, StateExpired, StateRevoked}

func (s State) Final() bool { return s != StatePending }

var (
	ErrExpired          = rerror.NewE(i18n.T("invitation expired"))
	ErrNotPending       = rerror.NewE(i18n.T("invitation is no longer pending"))
	ErrDuplicatePending = errors.New("invitation: workspace already has a pending invitation for this invitee")
	ErrInvalidAnswer    = errors.New("invitation: invalid answer")
	ErrInvalidExpiresIn = errors.New("invitation: expiresIn must be between one hour and 30 days")
	ErrInvalidInvitee   = errors.New("invitation: invitee must be exactly one of a user or an email address")
	ErrInvalidRole      = errors.New("invitation: invalid role")
	ErrMissingField     = errors.New("invitation: workspace and inviter are required")
)

// Invitee is a user, or an email address that may belong to nobody yet. An
// address is stored in lower case, so comparing two invitees ignores case.
type Invitee struct {
	email string
	user  UserID
}

func ToUser(u UserID) Invitee { return Invitee{user: u} }

func ToEmail(address string) Invitee {
	return Invitee{email: strings.ToLower(strings.TrimSpace(address))}
}

func (i Invitee) User() (UserID, bool) { return i.user, !i.user.IsNil() }

func (i Invitee) Email() (string, bool) { return i.email, i.user.IsNil() && i.email != "" }

// Key identifies the invitee within a workspace. A user and an email address
// never share a key, even for the same person (ADR-0005 decision 6).
func (i Invitee) Key() string {
	if u, ok := i.User(); ok {
		return "user:" + u.String()
	}
	return "email:" + i.email
}

func (i Invitee) valid() bool { return i.user.IsNil() != (i.email == "") }

type Invitation struct {
	// AcceptedBy is the user who accepted. Every later step adds this user,
	// so a repair never matches an email address again.
	AcceptedBy UserID
	CreatedAt  time.Time
	ExpiresAt  time.Time
	ID         ID
	InvitedBy  UserID
	Invitee    Invitee
	// MemberAddedAt is set once the member step of an acceptance ran. Until
	// then, accepting again repairs it.
	MemberAddedAt *time.Time
	// RespondedAt is when the invitation left pending, by any answer or by
	// expiry.
	RespondedAt *time.Time
	Role        role.RoleType
	State       State
	Workspace   WorkspaceID
}

// ExpiresAt returns when an invitation created at now expires. A nil
// expiresIn takes def.
func ExpiresAt(now time.Time, expiresIn *time.Duration, def time.Duration) (time.Time, error) {
	d := def
	if expiresIn != nil {
		d = *expiresIn
	}
	if d < MinTTL || d > MaxTTL {
		return time.Time{}, ErrInvalidExpiresIn
	}
	return now.Add(d), nil
}

func New(ws WorkspaceID, to Invitee, r role.RoleType, by UserID, now, expiresAt time.Time) (Invitation, error) {
	switch {
	case ws.IsNil() || by.IsNil():
		return Invitation{}, ErrMissingField
	case !to.valid():
		return Invitation{}, ErrInvalidInvitee
	case !r.Valid():
		return Invitation{}, ErrInvalidRole
	case !expiresAt.After(now):
		return Invitation{}, ErrInvalidExpiresIn
	}
	return Invitation{
		ID:        NewID(),
		Workspace: ws,
		Invitee:   to,
		Role:      r,
		InvitedBy: by,
		CreatedAt: now,
		ExpiresAt: expiresAt,
		State:     StatePending,
	}, nil
}

// StateAt is the state a reader sees at now: a pending invitation past its
// expiry reads as expired before anything closes it.
func (inv Invitation) StateAt(now time.Time) State {
	if inv.State == StatePending && inv.expiredAt(now) {
		return StateExpired
	}
	return inv.State
}

func (inv Invitation) expiredAt(now time.Time) bool { return !now.Before(inv.ExpiresAt) }

// NeedsMember reports an acceptance whose member step has not run.
func (inv Invitation) NeedsMember() bool {
	return inv.State == StateAccepted && inv.MemberAddedAt == nil
}

// Answer moves a pending invitation to a final state. Accept, decline and
// revoke apply before the expiry time, and expire at or after it.
type Answer struct {
	At time.Time
	// By is the accepting user; only an acceptance has one.
	By UserID
	To State
}

func Accept(by UserID, at time.Time) Answer { return Answer{To: StateAccepted, By: by, At: at} }
func Decline(at time.Time) Answer           { return Answer{To: StateDeclined, At: at} }
func Revoke(at time.Time) Answer            { return Answer{To: StateRevoked, At: at} }
func Expire(at time.Time) Answer            { return Answer{To: StateExpired, At: at} }

func (a Answer) valid() bool {
	switch a.To {
	case StateAccepted:
		return !a.By.IsNil()
	case StateDeclined, StateRevoked, StateExpired:
		return a.By.IsNil()
	}
	return false
}

// Answered returns inv after a. ErrNotPending and ErrExpired mean the
// condition of the write failed; a backend reports them as a lost race.
func (inv Invitation) Answered(a Answer) (Invitation, error) {
	if !a.valid() {
		return Invitation{}, ErrInvalidAnswer
	}
	if inv.State != StatePending {
		return Invitation{}, ErrNotPending
	}
	if expired := inv.expiredAt(a.At); expired != (a.To == StateExpired) {
		if expired {
			return Invitation{}, ErrExpired
		}
		return Invitation{}, ErrNotPending
	}
	at := a.At
	inv.State = a.To
	inv.RespondedAt = &at
	inv.AcceptedBy = a.By
	return inv, nil
}

// Reinvite replaces the role, the inviter and the expiry time of a pending
// invitation when the same person is invited again.
type Reinvite struct {
	At        time.Time
	ExpiresAt time.Time
	InvitedBy UserID
	Role      role.RoleType
}

func (inv Invitation) Reinvited(r Reinvite) (Invitation, error) {
	switch {
	case r.InvitedBy.IsNil():
		return Invitation{}, ErrMissingField
	case !r.Role.Valid():
		return Invitation{}, ErrInvalidRole
	case !r.ExpiresAt.After(r.At):
		return Invitation{}, ErrInvalidExpiresIn
	case inv.State != StatePending:
		return Invitation{}, ErrNotPending
	case inv.expiredAt(r.At):
		return Invitation{}, ErrExpired
	}
	inv.Role = r.Role
	inv.InvitedBy = r.InvitedBy
	inv.ExpiresAt = r.ExpiresAt
	return inv, nil
}

// WithMemberAdded records the member step. ErrNotPending means there is no
// unfinished acceptance to record.
func (inv Invitation) WithMemberAdded(at time.Time) (Invitation, error) {
	if !inv.NeedsMember() {
		return Invitation{}, ErrNotPending
	}
	inv.MemberAddedAt = &at
	return inv, nil
}

// Lost reports whether err from Answered, Reinvited or WithMemberAdded means
// the write's condition failed rather than a bad request.
func Lost(err error) bool {
	return errors.Is(err, ErrNotPending) || errors.Is(err, ErrExpired)
}
