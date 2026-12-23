package applog

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDuplicateKeyValuesStayOutOfLogs(t *testing.T) {
	const dupErr = `E11000 duplicate key error collection: accounts_test.user index: email_case_insensitive_unique dup key: `

	tests := []struct {
		name  string
		field Field
		drops []string
		keeps []string
	}{
		{
			name:  "wrapped error",
			field: Err(fmt.Errorf("failed to run migration: %w", fmt.Errorf("write exception: write errors: [%s]", dupErr+`{ email: "made.up@example.test" }`))),
			drops: []string{"made.up@example.test"},
			keeps: []string{"failed to run migration", "accounts_test.user", "email_case_insensitive_unique"},
		},
		{
			name:  "command failure text",
			field: ErrMessage("(DuplicateKey) " + dupErr + `{ email: "made.up@example.test" }`),
			drops: []string{"made.up@example.test"},
			keeps: []string{"DuplicateKey", "accounts_test.user", "email_case_insensitive_unique"},
		},
		{
			name:  "unescaped quote and brace in the value",
			field: ErrMessage(dupErr + `{ email: "made"up}one" } two@example.test`),
			drops: []string{"made", "one", "two@example.test"},
			keeps: []string{"accounts_test.user", "email_case_insensitive_unique"},
		},
		{
			name:  "found value suffix",
			field: ErrMessage(dupErr + `{ email: "made.up@example.test" } found value: { _id: "made-up-id", email: "other@example.test" }`),
			drops: []string{"made.up@example.test", "made-up-id", "other@example.test"},
			keeps: []string{"accounts_test.user", "email_case_insensitive_unique"},
		},
		{
			name:  "two duplicate key errors in a bulk write",
			field: ErrMessage(`bulk write exception: write errors: [` + dupErr + `{ email: "made.up@example.test" }, E11000 duplicate key error collection: accounts_test.workspace index: alias_case_insensitive_unique dup key: { alias: "made-up-team" }]`),
			drops: []string{"made.up@example.test", "made-up-team", "accounts_test.workspace"},
			keeps: []string{"accounts_test.user", "email_case_insensitive_unique"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := captureLog(t)

			Error(context.Background(), "probe", tc.field)

			for _, d := range tc.drops {
				assert.NotContains(t, buf.String(), d)
			}
			for _, k := range tc.keeps {
				assert.Contains(t, buf.String(), k)
			}
		})
	}
}

type nilReceiverError struct{ text string }

func (e *nilReceiverError) Error() string { return e.text }

func TestErrOfTypedNilDoesNotPanic(t *testing.T) {
	captureLog(t)
	var err *nilReceiverError

	assert.NotPanics(t, func() {
		Error(context.Background(), "probe", Err(err))
	})
}

func TestErrKeepsOtherErrorsUnchanged(t *testing.T) {
	buf := captureLog(t)
	Error(context.Background(), "probe", Err(fmt.Errorf("lock held by %s", "worker-1")))
	assert.Contains(t, buf.String(), "lock held by worker-1")
}
