package cip

import (
	"context"
	"errors"
	"fmt"

	fbauth "firebase.google.com/go/v4/auth"
	"firebase.google.com/go/v4/errorutils"
)

// failureReasons is in order of precedence: the first match names the failure.
var failureReasons = []struct {
	is   func(error) bool
	name string
}{
	{fbauth.IsUserNotFound, "user_not_found"},
	{fbauth.IsEmailAlreadyExists, "email_already_exists"},
	{fbauth.IsEmailNotFound, "email_not_found"},
	{fbauth.IsConfigurationNotFound, "configuration_not_found"},
	{fbauth.IsTenantNotFound, "tenant_not_found"},
	{fbauth.IsUnauthorizedContinueURI, "unauthorized_continue_uri"},
	{errorutils.IsDeadlineExceeded, "deadline_exceeded"},
	{func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }, "deadline_exceeded"},
	{errorutils.IsUnavailable, "unavailable"},
	{errorutils.IsResourceExhausted, "resource_exhausted"},
	{errorutils.IsUnauthenticated, "unauthenticated"},
	{errorutils.IsPermissionDenied, "permission_denied"},
	{errorutils.IsInvalidArgument, "invalid_argument"},
	{errorutils.IsInternal, "internal"},
}

// logError describes a Firebase SDK error for the log. It leaves out the SDK's
// own text, which can quote the email, the user ID or the response body.
func logError(err error) error {
	reason := fmt.Sprintf("%T", err)
	for _, r := range failureReasons {
		if r.is(err) {
			reason = r.name
			break
		}
	}
	if resp := errorutils.HTTPResponse(err); resp != nil {
		return fmt.Errorf("firebase: status %d: %s", resp.StatusCode, reason)
	}
	return fmt.Errorf("firebase: %s", reason)
}
