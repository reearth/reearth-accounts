package mongo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/invitation"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearthx/rerror"
	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
)

const (
	workspaceInvitationsCollection = "workspace_invitations"
	invitationPendingIndex         = "workspace_invitations_pending_invitee"
	// casAttempts bounds the read-and-conditional-write loops. A loop retries
	// only when another write changed the document in between, so running out
	// means sustained contention on one document.
	casAttempts = 10
)

var errContended = errors.New("mongo: document kept changing during a conditional write")

type Invitation struct {
	c *mongo.Collection
}

func NewInvitation(db *mongo.Database) *Invitation {
	return &Invitation{c: db.Collection(workspaceInvitationsCollection)}
}

type invitationDoc struct {
	AcceptedBy    string     `bson:"acceptedBy,omitempty"`
	CreatedAt     time.Time  `bson:"createdAt"`
	Email         string     `bson:"email,omitempty"`
	ExpiresAt     time.Time  `bson:"expiresAt"`
	ID            string     `bson:"_id"`
	InvitedBy     string     `bson:"invitedBy"`
	InviteeKey    string     `bson:"inviteeKey"`
	MemberAddedAt *time.Time `bson:"memberAddedAt,omitempty"`
	RespondedAt   *time.Time `bson:"respondedAt,omitempty"`
	Role          string     `bson:"role"`
	State         string     `bson:"state"`
	User          string     `bson:"user,omitempty"`
	// Version is the compare-and-swap token: every write matches the version
	// it read and increments it.
	Version   int64  `bson:"version"`
	Workspace string `bson:"workspace"`
}

func (r *Invitation) Create(ctx context.Context, inv invitation.Invitation) error {
	_, err := r.c.InsertOne(ctx, newInvitationDoc(inv, 0))
	if mongo.IsDuplicateKeyError(err) {
		if strings.Contains(err.Error(), invitationPendingIndex) {
			return invitation.ErrDuplicatePending
		}
		return rerror.ErrAlreadyExists
	}
	if err != nil {
		return rerror.ErrInternalByWithContext(ctx, err)
	}
	return nil
}

func (r *Invitation) FindByID(ctx context.Context, iid invitation.ID) (*invitation.Invitation, error) {
	inv, _, err := r.findOne(ctx, bson.M{"_id": iid.String()})
	return inv, err
}

func (r *Invitation) FindPending(ctx context.Context, ws invitation.WorkspaceID, to invitation.Invitee) (*invitation.Invitation, error) {
	inv, _, err := r.findOne(ctx, bson.M{"workspace": ws.String(), "inviteeKey": to.Key(), "state": string(invitation.StatePending)})
	return inv, err
}

func (r *Invitation) FindUnfinished(ctx context.Context, cutoff time.Time) ([]invitation.Invitation, error) {
	cur, err := r.c.Find(ctx, bson.M{
		"state":         string(invitation.StateAccepted),
		"memberAddedAt": bson.M{"$exists": false},
		"respondedAt":   bson.M{"$lt": cutoff},
	})
	if err != nil {
		return nil, rerror.ErrInternalByWithContext(ctx, err)
	}
	var docs []invitationDoc
	if err := cur.All(ctx, &docs); err != nil {
		return nil, rerror.ErrInternalByWithContext(ctx, err)
	}
	res := make([]invitation.Invitation, 0, len(docs))
	for _, d := range docs {
		inv, err := d.model()
		if err != nil {
			return nil, rerror.ErrInternalByWithContext(ctx, err)
		}
		res = append(res, inv)
	}
	return res, nil
}

func (r *Invitation) Answer(ctx context.Context, iid invitation.ID, a invitation.Answer) (bool, error) {
	return r.update(ctx, iid, func(inv invitation.Invitation) (invitation.Invitation, error) { return inv.Answered(a) })
}

func (r *Invitation) MarkMemberAdded(ctx context.Context, iid invitation.ID, at time.Time) (bool, error) {
	return r.update(ctx, iid, func(inv invitation.Invitation) (invitation.Invitation, error) { return inv.WithMemberAdded(at) })
}

func (r *Invitation) Reinvite(ctx context.Context, iid invitation.ID, re invitation.Reinvite) (bool, error) {
	return r.update(ctx, iid, func(inv invitation.Invitation) (invitation.Invitation, error) { return inv.Reinvited(re) })
}

// update reads the invitation, lets the domain decide the change, and writes
// it only if the document still has the version it read. When another write
// got in between it reads again, so the domain sees the winner's state and
// reports the lost race.
func (r *Invitation) update(ctx context.Context, iid invitation.ID, f func(invitation.Invitation) (invitation.Invitation, error)) (bool, error) {
	for range casAttempts {
		inv, version, err := r.findOne(ctx, bson.M{"_id": iid.String()})
		if errors.Is(err, rerror.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		next, err := f(*inv)
		if invitation.Lost(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		res, err := r.c.ReplaceOne(ctx, bson.M{"_id": iid.String(), "version": version}, newInvitationDoc(next, version+1))
		if err != nil {
			return false, rerror.ErrInternalByWithContext(ctx, err)
		}
		if res.MatchedCount == 1 {
			return true, nil
		}
	}
	return false, rerror.ErrInternalByWithContext(ctx, errContended)
}

func (r *Invitation) findOne(ctx context.Context, filter bson.M) (*invitation.Invitation, int64, error) {
	var d invitationDoc
	err := r.c.FindOne(ctx, filter).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, 0, rerror.ErrNotFound
	}
	if err != nil {
		return nil, 0, rerror.ErrInternalByWithContext(ctx, err)
	}
	inv, err := d.model()
	if err != nil {
		return nil, 0, rerror.ErrInternalByWithContext(ctx, err)
	}
	return &inv, d.Version, nil
}

func newInvitationDoc(inv invitation.Invitation, version int64) invitationDoc {
	d := invitationDoc{
		CreatedAt:     inv.CreatedAt,
		ExpiresAt:     inv.ExpiresAt,
		ID:            inv.ID.String(),
		InvitedBy:     inv.InvitedBy.String(),
		InviteeKey:    inv.Invitee.Key(),
		MemberAddedAt: inv.MemberAddedAt,
		RespondedAt:   inv.RespondedAt,
		Role:          string(inv.Role),
		State:         string(inv.State),
		Version:       version,
		Workspace:     inv.Workspace.String(),
	}
	if !inv.AcceptedBy.IsNil() {
		d.AcceptedBy = inv.AcceptedBy.String()
	}
	if u, ok := inv.Invitee.User(); ok {
		d.User = u.String()
	} else if e, ok := inv.Invitee.Email(); ok {
		d.Email = e
	}
	return d
}

func (d invitationDoc) model() (invitation.Invitation, error) {
	iid, err := id.InvitationIDFrom(d.ID)
	if err != nil {
		return invitation.Invitation{}, err
	}
	ws, err := id.WorkspaceIDFrom(d.Workspace)
	if err != nil {
		return invitation.Invitation{}, err
	}
	by, err := id.UserIDFrom(d.InvitedBy)
	if err != nil {
		return invitation.Invitation{}, err
	}
	inv := invitation.Invitation{
		CreatedAt: d.CreatedAt.UTC(),
		ExpiresAt: d.ExpiresAt.UTC(),
		ID:        iid,
		InvitedBy: by,
		Role:      role.RoleType(d.Role),
		State:     invitation.State(d.State),
		Workspace: ws,
	}
	if d.User != "" {
		u, err := id.UserIDFrom(d.User)
		if err != nil {
			return invitation.Invitation{}, err
		}
		inv.Invitee = invitation.ToUser(u)
	} else {
		inv.Invitee = invitation.ToEmail(d.Email)
	}
	if d.AcceptedBy != "" {
		if inv.AcceptedBy, err = id.UserIDFrom(d.AcceptedBy); err != nil {
			return invitation.Invitation{}, err
		}
	}
	if d.RespondedAt != nil {
		t := d.RespondedAt.UTC()
		inv.RespondedAt = &t
	}
	if d.MemberAddedAt != nil {
		t := d.MemberAddedAt.UTC()
		inv.MemberAddedAt = &t
	}
	return inv, nil
}

var _ invitation.Repo = (*Invitation)(nil)
