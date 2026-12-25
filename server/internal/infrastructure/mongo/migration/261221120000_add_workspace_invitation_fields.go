package migration

import "context"

// AddWorkspaceInvitationFields updates the workspaces collection JSON schema
// validator to accept consumedinvitations and the invitationid field on member
// sub-documents. Without it the validator rejects a workspace once an
// invitation has added a member.
func AddWorkspaceInvitationFields(ctx context.Context, c DBClient) error {
	return ApplyCollectionSchemas(ctx, []string{"workspace"}, c)
}
