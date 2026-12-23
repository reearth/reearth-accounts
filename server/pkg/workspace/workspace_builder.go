package workspace

import (
	"errors"
	"slices"
	"time"

	"github.com/reearth/reearthx/util"
)

var ErrMembersRequired = errors.New("members required")

type Builder struct {
	w            *Workspace
	members      map[UserID]Member
	integrations map[IntegrationID]Member
	personal     bool
	err          error
}

func New() *Builder {
	return &Builder{w: &Workspace{}}
}

func (b *Builder) Build() (*Workspace, error) {
	if b.err != nil {
		return nil, b.err
	}
	if b.w.id.IsEmpty() {
		return nil, ErrInvalidID
	}

	// Save the explicitly set updatedAt before calling mutating methods.
	// createdAt has no such fallback: nil means "unknown" (e.g. historical rows
	// predating this column) and must never be silently replaced with time.Now().
	preservedUpdatedAt := b.w.updatedAt

	if b.members == nil && b.integrations == nil {
		b.w.members = NewMembers()
	} else {
		b.w.members = NewMembersWith(b.members, b.integrations, false)
	}

	b.w.SetMetadata(b.w.metadata)

	b.w.members.fixed = b.personal

	// Restore explicitly set updatedAt, or set default if not specified
	if !preservedUpdatedAt.IsZero() {
		b.w.updatedAt = preservedUpdatedAt
	} else {
		b.w.updatedAt = time.Now()
	}

	return b.w, nil
}

func (b *Builder) MustBuild() *Workspace {
	r, err := b.Build()
	if err != nil {
		panic(err)
	}
	return r
}

func (b *Builder) ID(id ID) *Builder {
	b.w.id = id
	return b
}

func (b *Builder) ParseID(id string) *Builder {
	b.w.id, b.err = IDFrom(id)
	return b
}

func (b *Builder) NewID() *Builder {
	b.w.id = NewID()
	return b
}

func (b *Builder) Name(name string) *Builder {
	b.w.name = name
	return b
}

func (b *Builder) Alias(alias string) *Builder {
	b.w.alias = alias
	return b
}

func (b *Builder) Email(email string) *Builder {
	b.w.email = email
	return b
}

func (b *Builder) Metadata(metadata Metadata) *Builder {
	b.w.metadata = metadata
	return b
}

func (b *Builder) Members(members map[UserID]Member) *Builder {
	b.members = members
	return b
}

func (b *Builder) Integrations(integrations map[IntegrationID]Member) *Builder {
	b.integrations = integrations
	return b
}

func (b *Builder) Personal(p bool) *Builder {
	b.personal = p
	return b
}

func (b *Builder) Policy(p *PolicyID) *Builder {
	b.w.policy = util.CloneRef(p)
	return b
}

func (b *Builder) ScimConfig(cfg *ScimConfig) *Builder {
	b.w.scimConfig = cfg.Clone()
	return b
}

func (b *Builder) ConsumedInvitations(ids InvitationIDList) *Builder {
	b.w.consumedInvitations = slices.Clone(ids)
	return b
}

func (b *Builder) CreatedAt(t *time.Time) *Builder {
	b.w.createdAt = t
	return b
}

func (b *Builder) CreatedBy(uid *UserID) *Builder {
	b.w.createdBy = uid
	return b
}

func (b *Builder) DeletedAt(t *time.Time) *Builder {
	b.w.deletedAt = t
	return b
}

func (b *Builder) UpdatedAt(updatedAt time.Time) *Builder {
	b.w.updatedAt = updatedAt
	return b
}
