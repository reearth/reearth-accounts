package gql

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	repoRoot        = "../../../.."
	gqlDir          = "server/internal/adapter/gql"
	sensitiveReview = "@pyshx"
)

// TestCodeownersCoverUserResolvers keeps ADR-0003 decision 12 true for new
// files: a resolver named for users or the public view needs the named reviewer.
func TestCodeownersCoverUserResolvers(t *testing.T) {
	rules := readCodeowners(t)

	entries, err := os.ReadDir(filepath.Join(repoRoot, gqlDir))
	require.NoError(t, err)

	var checked []string
	for _, e := range entries {
		name := e.Name()
		if !isUserResolver(name) {
			continue
		}
		file := "/" + gqlDir + "/" + name
		checked = append(checked, name)
		require.Equalf(t, []string{sensitiveReview}, ownersOf(rules, file), "CODEOWNERS must name only %s for %s, so no other owner can approve it alone", sensitiveReview, file)
	}
	require.Contains(t, checked, "resolver_user.go")
	require.Contains(t, checked, "resolver_public_workspace.go")
}

func isUserResolver(name string) bool {
	if !strings.HasPrefix(name, "resolver_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
		return false
	}
	return strings.Contains(name, "user") || strings.HasPrefix(name, "resolver_public_")
}

type codeownersRule struct {
	pattern string
	owners  []string
}

func readCodeowners(t *testing.T) []codeownersRule {
	t.Helper()
	f, err := os.Open(filepath.Join(repoRoot, ".github", "CODEOWNERS"))
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	var rules []codeownersRule
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) < 2 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		rules = append(rules, codeownersRule{pattern: fields[0], owners: fields[1:]})
	}
	require.NoError(t, s.Err())
	return rules
}

// ownersOf returns the owners of the last matching rule, as GitHub does. It
// handles the rule shapes this repository uses: "*", "/dir/" and "/file-glob".
func ownersOf(rules []codeownersRule, file string) []string {
	for _, r := range slices.Backward(rules) {
		switch {
		case r.pattern == "*":
			return r.owners
		case strings.HasSuffix(r.pattern, "/"):
			if strings.HasPrefix(file, r.pattern) {
				return r.owners
			}
		default:
			if ok, _ := path.Match(r.pattern, file); ok {
				return r.owners
			}
		}
	}
	return nil
}
