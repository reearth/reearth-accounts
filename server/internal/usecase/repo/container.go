package repo

import (
	"github.com/reearth/reearth-accounts/server/pkg/adminuser"
	"github.com/reearth/reearth-accounts/server/pkg/config"
	"github.com/reearth/reearth-accounts/server/pkg/invitation"
	"github.com/reearth/reearth-accounts/server/pkg/legal"
	"github.com/reearth/reearth-accounts/server/pkg/outbox"
	"github.com/reearth/reearth-accounts/server/pkg/permittable"
	"github.com/reearth/reearth-accounts/server/pkg/role"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/i18n"
	"github.com/reearth/reearthx/rerror"
	"github.com/reearth/reearthx/usecasex"
)

type Container struct {
	AdminUser adminuser.Repo
	User      user.Repo
	Workspace workspace.Repo
	// WorkspaceInvitation is nil on a backend that does not store invitations
	// yet.
	WorkspaceInvitation invitation.Repo
	Role                role.Repo
	Outbox              outbox.Repo
	Permittable         permittable.Repo
	PolicyAcceptance    legal.AcceptanceRepo
	PolicyVersion       legal.VersionRepo
	Transaction         usecasex.Transaction
	Users               []user.Repo
	Config              config.Repo
}

var (
	ErrOperationDenied = rerror.NewE(i18n.T("operation denied"))
)

func (c *Container) Filtered(f workspace.WorkspaceFilter) *Container {
	if c == nil {
		return c
	}
	cc := *c
	cc.Workspace = c.Workspace.Filtered(f)
	return &cc
}

// WorkspaceFilterFromOperator creates a WorkspaceFilter from an Operator
func WorkspaceFilterFromOperator(o *workspace.Operator) workspace.WorkspaceFilter {
	return workspace.WorkspaceFilterFromOperator(o)
}
