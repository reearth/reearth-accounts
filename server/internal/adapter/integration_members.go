package adapter

import (
	"context"

	"github.com/reearth/reearth-accounts/server/pkg/workspace"
)

// CanSeeIntegrationMembers reports whether the caller may see a workspace's
// integration members. The finders return workspaces the caller is not a
// member of (the @public GraphQL finders, REST by id or alias), so being
// signed in is not enough: the operator must be able to read the workspace.
// A registered client with no X-Reearth-Act-As header has no operator, but it
// sees them too: a product service with no subject (such as CMS webhook
// dispatch for an anonymous or machine request) needs a workspace's
// integrations, and only trusted, registered services hold a client token.
// Anonymous callers see none.
func CanSeeIntegrationMembers(ctx context.Context, wid workspace.ID) bool {
	if cc := ClientCallOf(ctx); cc != nil && cc.Subject.Kind() == workspace.SubjectNone {
		return true
	}
	op := Operator(ctx)
	return op != nil && op.IsReadableWorkspace(wid)
}
