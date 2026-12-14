package user

import "github.com/reearth/reearth-accounts/server/pkg/user"

// PublicUser is the profile of a user that any caller may read. It has no
// email.
type PublicUser struct {
	ID       user.ID
	Name     string
	Alias    string
	PhotoURL string
}

type publicUser struct {
	ID       string `graphql:"id"`
	Name     string `graphql:"name"`
	Alias    string `graphql:"alias"`
	PhotoURL string `graphql:"photoURL"`
}

func toPublicUsers(us []publicUser) ([]PublicUser, error) {
	res := make([]PublicUser, 0, len(us))
	for _, u := range us {
		uid, err := user.IDFrom(u.ID)
		if err != nil {
			return nil, err
		}
		res = append(res, PublicUser{ID: uid, Name: u.Name, Alias: u.Alias, PhotoURL: u.PhotoURL})
	}
	return res, nil
}
