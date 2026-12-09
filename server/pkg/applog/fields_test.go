package applog

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDuplicateKeyValuesStayOutOfLogs(t *testing.T) {
	writeErr := `write exception: write errors: [E11000 duplicate key error collection: accounts_test.user index: email_case_insensitive_unique dup key: { email: "made.up@example.test" }]`
	cmdErr := `(DuplicateKey) E11000 duplicate key error collection: accounts_test.workspace index: alias_case_insensitive_unique dup key: { alias: "made-up-}\"team" }`

	tests := []struct {
		name  string
		field Field
		value string
		keeps []string
	}{
		{"wrapped error", Err(fmt.Errorf("failed to run migration: %w", fmt.Errorf("%s", writeErr))), "made.up@example.test", []string{"accounts_test.user", "email_case_insensitive_unique", "failed to run migration"}},
		{"command failure text", ErrMessage(cmdErr), "made-up-", []string{"accounts_test.workspace", "alias_case_insensitive_unique", "DuplicateKey"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)

			Error(context.Background(), "probe", tc.field)

			assert.NotContains(t, buf.String(), tc.value)
			assert.NotContains(t, buf.String(), "team")
			for _, k := range tc.keeps {
				assert.Contains(t, buf.String(), k)
			}
		})
	}
}

func TestErrKeepsOtherErrorsUnchanged(t *testing.T) {
	buf := captureLog(t)
	Error(context.Background(), "probe", Err(fmt.Errorf("lock held by %s", "worker-1")))
	assert.Contains(t, buf.String(), "lock held by worker-1")
}
