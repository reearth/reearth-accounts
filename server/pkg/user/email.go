package user

import (
	"net/mail"
	"strings"
)

// NormalizeEmail returns the address part of email, trimmed and lowercased,
// dropping any display name ("Bob <bob@example.com>" -> "bob@example.com").
func NormalizeEmail(email string) (string, error) {
	addr, err := mail.ParseAddress(strings.TrimSpace(email))
	if err != nil {
		return "", ErrInvalidEmail
	}
	return strings.ToLower(addr.Address), nil
}
