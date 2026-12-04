package migration

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/reearth/reearthx/log"
	"github.com/stretchr/testify/assert"
)

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stdout) })
	return &buf
}

func assertLogLacks(t *testing.T, logs string, values ...string) {
	t.Helper()
	lower := strings.ToLower(logs)
	for _, v := range values {
		assert.NotContains(t, lower, strings.ToLower(v))
	}
}

func logLines(logs, message string) []string {
	var res []string
	for _, l := range strings.Split(logs, "\n") {
		if strings.Contains(l, message) {
			res = append(res, l)
		}
	}
	return res
}
