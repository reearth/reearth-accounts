package mongodoc

import (
	"context"
	"time"

	"github.com/reearth/reearth-accounts/server/pkg/applog"
	"github.com/reearth/reearth-accounts/server/pkg/id"
	"github.com/reearth/reearth-accounts/server/pkg/user"
	"github.com/reearth/reearthx/mongox"
)

type PasswordResetDocument struct {
	Token     string    `json:"token" jsonschema:"description=Password reset token. Default: \"\""`
	CreatedAt time.Time `json:"createdat" jsonschema:"description=Token creation timestamp"`
}

type UserDocument struct {
	ID             string                 `json:"id" bson:"id" jsonschema:"required,description=User ID (ULID format)"`
	Name           string                 `json:"name" bson:"name" jsonschema:"required,description=User display name"`
	Alias          string                 `json:"alias" bson:"alias" jsonschema:"required,description=Unique user handle/alias. Default: \"\""`
	Email          string                 `json:"email" bson:"email" jsonschema:"required,description=User email address"`
	LatestLogoutAt time.Time              `json:"latestlogoutat" bson:"latestlogoutat" jsonschema:"description=Timestamp (datetime) of user's latest logout in UTC. Default: zero value"`
	Subs           []string               `json:"subs" bson:"subs" jsonschema:"required,description=OAuth subject identifiers for authentication providers. Default: []"`
	Workspace      string                 `json:"workspace" bson:"workspace" jsonschema:"required,foreignkey=workspace,description=Personal workspace ID (ULID format)"`
	Team           string                 `json:"team" bson:",omitempty" jsonschema:"description=Legacy team field (deprecated, use workspace)"`
	Lang           string                 `json:"lang" bson:"lang" jsonschema:"description=User language preference. Default: \"\" (deprecated, move to metadata)"`
	Theme          string                 `json:"theme" bson:"theme" jsonschema:"description=User UI theme preference. Default: \"\" (deprecated, move to metadata)"`
	Password       []byte                 `json:"password" bson:"password,omitempty" jsonschema:"description=Hashed password (bcrypt). Null for OIDC-only users"`
	PasswordReset  *PasswordResetDocument `json:"passwordreset" bson:"passwordreset" jsonschema:"description=Password reset token information"`
	Verification   *UserVerificationDoc   `json:"verification" bson:"verification" jsonschema:"description=Email verification state. Default: null"`
	Metadata       UserMetadataDoc        `json:"metadata" bson:"metadata" jsonschema:"required,description=Extended user metadata. Default: {}"`
	UpdatedAt      time.Time              `json:"updatedat" bson:"updatedat" jsonschema:"description=Last update timestamp"`
	DeletedAt      *time.Time             `json:"deletedat" bson:"deletedat,omitempty" jsonschema:"description=Soft delete timestamp. Null = active, non-null = deactivated"`
	CreatedAt      *time.Time             `json:"createdat" bson:"createdat,omitempty" jsonschema:"description=User creation timestamp. Null for users created before this field existed"`
}

type UserVerificationDoc struct {
	Code       string    `json:"code" jsonschema:"description=Verification code. Default: \"\""`
	Expiration time.Time `json:"expiration" jsonschema:"description=Verification code expiration timestamp"`
	Verified   bool      `json:"verified" jsonschema:"description=Whether the email has been verified. Default: false"`
}

type UserMetadataDoc struct {
	Description string `json:"description" jsonschema:"description=User bio/description. Default: \"\""`
	Website     string `json:"website" jsonschema:"description=User website URL. Default: \"\""`
	PhotoURL    string `json:"photourl" jsonschema:"description=Profile photo URL. Default: \"\""`
	Lang        string `json:"lang" jsonschema:"description=Language metadata. Default: \"\""`
	Theme       string `json:"theme" jsonschema:"description=Theme metadata. Default: \"\""`
}

func NewUserVerification(v *user.Verification) *UserVerificationDoc {
	if v == nil {
		return nil
	}
	return &UserVerificationDoc{Code: v.Code(), Expiration: v.Expiration(), Verified: v.IsVerified()}
}

func NewUser(user *user.User) (*UserDocument, string) {
	id := user.ID().String()
	auths := user.Auths()
	authsdoc := make([]string, 0, len(auths))
	for _, a := range auths {
		authsdoc = append(authsdoc, a.Sub)
	}
	pwdReset := user.PasswordReset()

	var pwdResetDoc *PasswordResetDocument
	if pwdReset != nil {
		pwdResetDoc = &PasswordResetDocument{
			Token:     pwdReset.Token,
			CreatedAt: pwdReset.CreatedAt,
		}
	}

	metadataDoc := UserMetadataDoc{
		Description: user.Metadata().Description(),
		Website:     user.Metadata().Website(),
		PhotoURL:    user.Metadata().PhotoURL(),
		Lang:        user.Metadata().Lang().String(),
		Theme:       string(user.Metadata().Theme()),
	}

	updatedAt := user.UpdatedAt()
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}

	return &UserDocument{
		ID:             id,
		Name:           user.Name(),
		Alias:          user.Alias(),
		Email:          user.Email(),
		LatestLogoutAt: user.LatestLogoutAt(),
		Subs:           authsdoc,
		Workspace:      user.Workspace().String(),
		Verification:   NewUserVerification(user.Verification()),
		Password:       user.Password(),
		PasswordReset:  pwdResetDoc,
		Metadata:       metadataDoc,
		UpdatedAt:      updatedAt,
		DeletedAt:      user.DeletedAt(),
		CreatedAt:      user.CreatedAt(),
	}, id
}

func (d *UserDocument) Model() (*user.User, error) {
	uid, err := id.UserIDFrom(d.ID)
	if err != nil {
		applog.Warn(context.Background(), "error converting user id", applog.Err(err))
		applog.Error(context.Background(), "user id", applog.UserID(d.ID))
		return nil, err
	}

	wid := d.Workspace
	if wid == "" {
		wid = d.Team
	}

	tid, err := id.WorkspaceIDFrom(wid)
	if err != nil {
		applog.Warn(context.Background(), "error converting workspace id", applog.Err(err))
		applog.Warn(context.Background(), "user id", applog.UserID(d.ID))
		applog.Error(context.Background(), "workspace id", applog.WorkspaceID(wid))
		return nil, err
	}

	auths := make([]user.Auth, 0, len(d.Subs))
	for _, s := range d.Subs {
		auths = append(auths, user.AuthFrom(s))
	}

	var v *user.Verification
	if d.Verification != nil {
		v = user.VerificationFrom(d.Verification.Code, d.Verification.Expiration, d.Verification.Verified)
	}

	metadata := user.NewMetadata()
	metadata.SetDescription(d.Metadata.Description)
	metadata.SetWebsite(d.Metadata.Website)
	metadata.SetPhotoURL(d.Metadata.PhotoURL)
	metadata.LangFrom(d.Metadata.Lang)
	metadata.SetTheme(user.Theme(d.Metadata.Theme))

	u, err := user.New().
		ID(uid).
		Name(d.Name).
		Email(d.Email).
		LatestLogoutAt(d.LatestLogoutAt).
		Metadata(metadata).
		Alias(d.Alias).
		Auths(auths).
		Workspace(tid).
		Verification(v).
		EncodedPassword(d.Password).
		PasswordReset(d.PasswordReset.Model()).
		UpdatedAt(d.UpdatedAt).
		DeletedAt(d.DeletedAt).
		CreatedAt(d.CreatedAt).
		Build()

	if err != nil {
		return nil, err
	}
	return u, nil
}

func (d *PasswordResetDocument) Model() *user.PasswordReset {
	if d == nil {
		return nil
	}
	return &user.PasswordReset{
		Token:     d.Token,
		CreatedAt: d.CreatedAt,
	}
}

type UserConsumer = mongox.SliceFuncConsumer[*UserDocument, *user.User]

func NewUserConsumer(host string) *UserConsumer {
	return mongox.NewSliceFuncConsumer(func(d *UserDocument) (*user.User, error) {
		m, err := d.Model()
		if err != nil {
			return nil, err
		}
		return m.WithHost(host), nil
	})
}
