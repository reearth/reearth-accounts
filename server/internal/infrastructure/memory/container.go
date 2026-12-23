package memory

import (
	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearthx/usecasex"
)

func New() *repo.Container {
	return &repo.Container{
		AdminUser:           NewAdminUser(),
		User:                NewUser(),
		Workspace:           NewWorkspace(),
		WorkspaceInvitation: NewInvitation(),
		Role:                NewRole(),
		Outbox:              NewOutbox(),
		Permittable:         NewPermittable(),
		PolicyAcceptance:    NewPolicyAcceptance(),
		PolicyVersion:       NewPolicyVersion(),
		Transaction:         &usecasex.NopTransaction{},
		Config:              NewConfig(),
	}
}
