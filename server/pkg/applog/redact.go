package applog

import (
	"errors"
	"strings"
)

const dupKeyMarker = "dup key: {"

// redactDuplicateKey cuts a MongoDB duplicate key error (E11000) at its key
// document, which echoes the email or alias that collided, and keeps the
// collection and index name before it. The server writes the values
// unescaped, so the end of the document cannot be found: text after it is
// dropped too.
func redactDuplicateKey(s string) string {
	i := strings.Index(s, dupKeyMarker)
	if i < 0 {
		return s
	}
	return s[:i] + "dup key: { <redacted> }"
}

func redactErr(err error) (logged error) {
	if err == nil {
		return nil
	}
	// Error() panics on a typed-nil error, which the logger prints as <nil>.
	defer func() {
		if recover() != nil {
			logged = err
		}
	}()
	msg := err.Error()
	if red := redactDuplicateKey(msg); red != msg {
		return errors.New(red)
	}
	return err
}
