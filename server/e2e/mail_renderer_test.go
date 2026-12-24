package e2e

import "github.com/reearth/reearth-accounts/server/pkg/mail"

var testMailRenderer = mail.MustNewRenderer(mail.DefaultSettings())
