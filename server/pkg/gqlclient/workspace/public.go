package workspace

import (
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
)

// PublicWorkspace is the view of a workspace that any caller may read. It has
// no roles and no emails.
type PublicWorkspace struct {
	ID      workspace.ID
	Name    string
	Alias   string
	Members []PublicWorkspaceMember
}

type PublicWorkspaceMember struct {
	Name     string
	Alias    string
	PhotoURL string
}

type publicWorkspace struct {
	ID      string `graphql:"id"`
	Name    string `graphql:"name"`
	Alias   string `graphql:"alias"`
	Members []struct {
		Name     string `graphql:"name"`
		Alias    string `graphql:"alias"`
		PhotoURL string `graphql:"photoURL"`
	} `graphql:"members"`
}

func toPublicWorkspace(w *publicWorkspace) (*PublicWorkspace, error) {
	if w == nil {
		return nil, rerror.ErrNotFound
	}
	id, err := workspace.IDFrom(w.ID)
	if err != nil {
		return nil, err
	}
	members := make([]PublicWorkspaceMember, 0, len(w.Members))
	for _, m := range w.Members {
		members = append(members, PublicWorkspaceMember(m))
	}
	return &PublicWorkspace{ID: id, Name: w.Name, Alias: w.Alias, Members: members}, nil
}
