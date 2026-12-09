package applog

import (
	"errors"
	"strings"
)

const dupKeyMarker = "dup key: {"

// redactDuplicateKey drops the key values from MongoDB duplicate key errors
// (E11000), which echo the email or alias that collided, and keeps the
// collection and index name.
func redactDuplicateKey(s string) string {
	if !strings.Contains(s, dupKeyMarker) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, dupKeyMarker)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString("dup key: { <redacted> }")
		s = s[i+len(dupKeyMarker):]
		s = s[closingBrace(s):]
	}
}

// closingBrace returns the offset just past the brace that closes the
// document s starts inside, or len(s) when it is never closed.
func closingBrace(s string) int {
	depth, quoted, escaped := 1, false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case escaped:
			escaped = false
		case quoted && c == '\\':
			escaped = true
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

func redactErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if red := redactDuplicateKey(msg); red != msg {
		return errors.New(red)
	}
	return err
}
