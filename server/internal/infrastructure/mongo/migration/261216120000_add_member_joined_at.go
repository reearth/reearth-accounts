package migration

import "context"

// AddMemberJoinedAt applies the workspace schema with the optional joinedat member field.
func AddMemberJoinedAt(ctx context.Context, c DBClient) error {
	return ApplyCollectionSchemas(ctx, []string{"workspace"}, c)
}
