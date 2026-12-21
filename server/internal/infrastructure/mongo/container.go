package mongo

import (
	"context"

	"github.com/reearth/reearth-accounts/server/internal/usecase/repo"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/mongox"
	"go.mongodb.org/mongo-driver/mongo"
)

func New(ctx context.Context, db *mongo.Database, useTransaction, needCompat bool, users []user.Repo) (*repo.Container, error) {
	client := mongox.NewClientWithDatabase(db)
	if useTransaction {
		client = client.WithTransaction()
	}

	var ws workspace.Repo
	if needCompat {
		ws = NewWorkspaceCompat(client)
	} else {
		ws = NewWorkspace(client)
	}

	lock, err := NewLock(db.Collection("locks"))
	if err != nil {
		return nil, err
	}

	c := &repo.Container{
		AdminUser:           NewAdminUser(client),
		User:                NewUser(client),
		Workspace:           ws,
		WorkspaceInvitation: NewInvitation(db),
		Role:                NewRole(client),
		Outbox:              NewOutbox(db),
		Permittable:         NewPermittable(client),
		PolicyAcceptance:    NewPolicyAcceptance(db),
		PolicyVersion:       NewPolicyVersion(db),
		Transaction:         client.Transaction(),
		Users:               users,
		Config:              NewConfig(db.Collection("config"), lock),
	}

	return c, nil
}
