package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/reearth/reearth-accounts/server/internal/adapter"
	adapterhttp "github.com/reearth/reearth-accounts/server/internal/adapter/http"
	"github.com/reearth/reearth-accounts/server/pkg/workspace"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
)

const (
	clientSurfaceDoc   = "../../../docs/api-clients.md"
	clientSurfaceBegin = "<!-- client-surface:begin -->\n"
	clientSurfaceEnd   = "<!-- client-surface:end -->"
)

func TestClientSurfaceDoc(t *testing.T) {
	doc, err := os.ReadFile(filepath.FromSlash(clientSurfaceDoc))
	require.NoError(t, err)
	before, rest, ok := strings.Cut(string(doc), clientSurfaceBegin)
	require.True(t, ok, "missing %q", clientSurfaceBegin)
	_, after, ok := strings.Cut(rest, clientSurfaceEnd)
	require.True(t, ok, "missing %q", clientSurfaceEnd)

	got := before + clientSurfaceBegin + clientSurfaceTable() + clientSurfaceEnd + after
	if *updateGolden {
		require.NoError(t, os.WriteFile(filepath.FromSlash(clientSurfaceDoc), []byte(got), 0o644))
		return
	}
	assert.Equal(t, string(doc), got, "docs/api-clients.md is out of date; rerun with -update")
}

func clientSurfaceTable() string {
	type row struct {
		group, key, name string
		access           adapter.ClientAccess
	}
	var rows []row
	for k, a := range adapterhttp.ClientRoutes() {
		rows = append(rows, row{"0", k, "REST `" + k + "`", a})
	}
	for f, a := range clientFields {
		group := "1"
		if f.op != ast.Query {
			group = "2"
		}
		rows = append(rows, row{group, f.name, fmt.Sprintf("GraphQL %s `%s`", f.op, f.name), a})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].group != rows[j].group {
			return rows[i].group < rows[j].group
		}
		return rows[i].key < rows[j].key
	})

	mark := func(a adapter.ClientAccess, k workspace.SubjectKind) string {
		if a.Admits(k) {
			return "yes"
		}
		return ""
	}
	var b strings.Builder
	b.WriteString("| Route or field | No header | `integration:<id>` | `user:<id>` |\n|---|---|---|---|\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", r.name,
			mark(r.access, workspace.SubjectNone),
			mark(r.access, workspace.SubjectIntegration),
			mark(r.access, workspace.SubjectUser))
	}
	return b.String()
}
