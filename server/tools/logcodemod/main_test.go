package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Every log call in the server goes through applog with typed fields
// (ADR-0003 decision 9). This fails when a printf-style log call or a
// fmt.Print call comes back.
func TestNoPrintfStyleLogCalls(t *testing.T) {
	n, skipped, err := run([]string{"../../internal", "../../pkg", "../../cmd/reearth-accounts-admin"}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range skipped {
		t.Errorf("%s: %s", s.pos, s.reason)
	}
	if n > 0 {
		t.Errorf("%d log calls are not converted; run: go run ./tools/logcodemod ./internal ./pkg ./cmd/reearth-accounts-admin", n)
	}
}

func TestFmtPrintUnderImportAliasIsFlagged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.go")
	src := "package x\n\nimport f \"fmt\"\n\nfunc x() {\n\tf.Println(\"a\")\n\tf.Printf(\"%d\", 1)\n\tf.Print(\"b\")\n\t_ = f.Sprintf(\"c\")\n}\n"
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	_, skipped, err := run([]string{p}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(skipped) != 3 {
		t.Errorf("flagged %d calls, want 3: %v", len(skipped), skipped)
	}
}
