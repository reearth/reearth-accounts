package invitation

import (
	"context"
	"time"
)

// Repo stores workspace_invitations. Every write is one conditional write per
// record and needs no transaction. A write whose condition fails returns
// false, not an error.
type Repo interface {
	// Create stores inv. It returns ErrDuplicatePending when the workspace
	// already stores a pending invitation for the same Invitee.Key, including
	// one past its expiry that nothing has closed yet.
	Create(ctx context.Context, inv Invitation) error
	FindByID(ctx context.Context, id ID) (*Invitation, error)
	// FindPending returns the stored pending invitation for the invitee, which
	// may be past its expiry, or rerror.ErrNotFound.
	FindPending(ctx context.Context, ws WorkspaceID, to Invitee) (*Invitation, error)
	// FindUnfinished returns accepted invitations without MemberAddedAt that
	// were accepted before cutoff.
	FindUnfinished(ctx context.Context, cutoff time.Time) ([]Invitation, error)
	// Answer applies a to a stored pending invitation as Invitation.Answered
	// does.
	Answer(ctx context.Context, id ID, a Answer) (bool, error)
	// MarkMemberAdded applies Invitation.WithMemberAdded.
	MarkMemberAdded(ctx context.Context, id ID, at time.Time) (bool, error)
	// Reinvite applies Invitation.Reinvited.
	Reinvite(ctx context.Context, id ID, r Reinvite) (bool, error)
}
