package auth0

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"syscall"
)

// requestError is a failed Auth0 call. Its text is safe to log: it never
// includes cause's own text, because Auth0 messages can quote user input and
// Go URL errors carry the Auth0 user ID.
type requestError struct {
	cause  error
	method string
	route  string
	status int
}

func (e *requestError) Error() string {
	outcome := "no response"
	if e.status != 0 {
		outcome = fmt.Sprintf("status %d", e.status)
	}
	return fmt.Sprintf("auth0 %s %s: %s: %s", e.method, e.route, outcome, describeCause(e.cause))
}

func (e *requestError) Unwrap() error { return e.cause }

// codeError is the error code of an Auth0 error response.
type codeError string

func (e codeError) Error() string {
	if e == "" {
		return "no error code"
	}
	return string(e)
}

var codePattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

// parseCodeError reads errorCode (Management API) or error (OAuth). Anything
// not shaped like a code is dropped.
func parseCodeError(body []byte) codeError {
	var r struct {
		Error     string `json:"error"`
		ErrorCode string `json:"errorCode"`
	}
	_ = json.Unmarshal(body, &r)
	for _, c := range []string{r.ErrorCode, r.Error} {
		if codePattern.MatchString(c) {
			return codeError(c)
		}
	}
	return ""
}

func describeCause(err error) string {
	var code codeError
	var netErr net.Error
	var errno syscall.Errno
	switch {
	case errors.As(err, &code):
		return code.Error()
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.As(err, &errno):
		return errno.Error()
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed"
	}
	for next := errors.Unwrap(err); next != nil; next = errors.Unwrap(err) {
		err = next
	}
	return fmt.Sprintf("%T", err)
}
