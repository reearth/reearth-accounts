package workspace

import (
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/reearth/reearthx/rerror"
)

// PublicWorkspace is the view of a workspace that any caller may read. It has
// no roles and no emails.
type PublicWorkspace struct {
	ID          workspace.ID
	Name        string
	Alias       string
	Personal    bool
	Description string
	Website     string
	PhotoURL    string
	// MemberCount is len(Members). NonReaderMemberCount counts the members
	// whose role is not reader.
	MemberCount          int
	NonReaderMemberCount int
	Members              []PublicWorkspaceMember
}

type PublicWorkspaceMember struct {
	ID       user.ID
	Name     string
	Alias    string
	PhotoURL string
}

type publicWorkspace struct {
	ID                   string `graphql:"id"`
	Name                 string `graphql:"name"`
	Alias                string `graphql:"alias"`
	Personal             bool   `graphql:"personal"`
	Description          string `graphql:"description"`
	Website              string `graphql:"website"`
	PhotoURL             string `graphql:"photoURL"`
	MemberCount          int    `graphql:"memberCount"`
	NonReaderMemberCount int    `graphql:"nonReaderMemberCount"`
	Members              []struct {
		ID       string `graphql:"id"`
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
		uid, err := user.IDFrom(m.ID)
		if err != nil {
			return nil, err
		}
		members = append(members, PublicWorkspaceMember{ID: uid, Name: m.Name, Alias: m.Alias, PhotoURL: m.PhotoURL})
	}
	return &PublicWorkspace{
		ID:                   id,
		Name:                 w.Name,
		Alias:                w.Alias,
		Personal:             w.Personal,
		Description:          w.Description,
		Website:              w.Website,
		PhotoURL:             w.PhotoURL,
		MemberCount:          w.MemberCount,
		NonReaderMemberCount: w.NonReaderMemberCount,
		Members:              members,
	}, nil
}
