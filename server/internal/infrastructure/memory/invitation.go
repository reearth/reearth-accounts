package memory

import (
	"context"
	"sync"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/invitation"
	"github.com/reearth/reearthx/rerror"
)

type Invitation struct {
	data map[invitation.ID]invitation.Invitation
	lock sync.Mutex
}

func NewInvitation() *Invitation {
	return &Invitation{data: map[invitation.ID]invitation.Invitation{}}
}

func (r *Invitation) Create(_ context.Context, inv invitation.Invitation) error {
	r.lock.Lock()
	defer r.lock.Unlock()
	if _, ok := r.data[inv.ID]; ok {
		return rerror.ErrAlreadyExists
	}
	if _, ok := r.pending(inv.Workspace, inv.Invitee); ok {
		return invitation.ErrDuplicatePending
	}
	r.data[inv.ID] = cloneInvitation(inv)
	return nil
}

func (r *Invitation) FindByID(_ context.Context, id invitation.ID) (*invitation.Invitation, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	inv, ok := r.data[id]
	if !ok {
		return nil, rerror.ErrNotFound
	}
	c := cloneInvitation(inv)
	return &c, nil
}

func (r *Invitation) FindPending(_ context.Context, ws invitation.WorkspaceID, to invitation.Invitee) (*invitation.Invitation, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	inv, ok := r.pending(ws, to)
	if !ok {
		return nil, rerror.ErrNotFound
	}
	c := cloneInvitation(inv)
	return &c, nil
}

func (r *Invitation) FindUnfinished(_ context.Context, cutoff time.Time) ([]invitation.Invitation, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	var res []invitation.Invitation
	for _, inv := range r.data {
		if inv.NeedsMember() && inv.RespondedAt != nil && inv.RespondedAt.Before(cutoff) {
			res = append(res, cloneInvitation(inv))
		}
	}
	return res, nil
}

func (r *Invitation) Answer(_ context.Context, id invitation.ID, a invitation.Answer) (bool, error) {
	return r.update(id, func(inv invitation.Invitation) (invitation.Invitation, error) { return inv.Answered(a) })
}

func (r *Invitation) MarkMemberAdded(_ context.Context, id invitation.ID, at time.Time) (bool, error) {
	return r.update(id, func(inv invitation.Invitation) (invitation.Invitation, error) { return inv.WithMemberAdded(at) })
}

func (r *Invitation) Reinvite(_ context.Context, id invitation.ID, re invitation.Reinvite) (bool, error) {
	return r.update(id, func(inv invitation.Invitation) (invitation.Invitation, error) { return inv.Reinvited(re) })
}

func (r *Invitation) update(id invitation.ID, f func(invitation.Invitation) (invitation.Invitation, error)) (bool, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	inv, ok := r.data[id]
	if !ok {
		return false, nil
	}
	next, err := f(inv)
	if invitation.Lost(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	r.data[id] = cloneInvitation(next)
	return true, nil
}

// pending matches the stored state, not StateAt, as the unique index of the
// other backends does: an expired invitation blocks a new one until it is
// closed.
func (r *Invitation) pending(ws invitation.WorkspaceID, to invitation.Invitee) (invitation.Invitation, bool) {
	for _, inv := range r.data {
		if inv.State == invitation.StatePending && inv.Workspace == ws && inv.Invitee.Key() == to.Key() {
			return inv, true
		}
	}
	return invitation.Invitation{}, false
}

func cloneInvitation(inv invitation.Invitation) invitation.Invitation {
	if inv.RespondedAt != nil {
		t := *inv.RespondedAt
		inv.RespondedAt = &t
	}
	if inv.MemberAddedAt != nil {
		t := *inv.MemberAddedAt
		inv.MemberAddedAt = &t
	}
	return inv
}

var _ invitation.Repo = (*Invitation)(nil)
