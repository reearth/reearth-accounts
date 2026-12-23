-- name: PolicyAcceptanceFindByUser :many
SELECT user_id, type, version, accepted_at, origin, user_agent FROM policy_acceptances WHERE user_id = $1;

-- name: PolicyAcceptanceFindUsersAfter :many
SELECT DISTINCT user_id FROM policy_acceptances
WHERE user_id > sqlc.arg(after)::text
ORDER BY user_id
LIMIT sqlc.arg(max)::integer;

-- name: PolicyAcceptanceInsert :exec
INSERT INTO policy_acceptances (user_id, type, version, accepted_at, origin, user_agent)
SELECT unnest(sqlc.arg(user_ids)::text[]), unnest(sqlc.arg(types)::text[]), unnest(sqlc.arg(versions)::text[]),
    unnest(sqlc.arg(accepted_ats)::timestamptz[]), unnest(sqlc.arg(origins)::text[]),
    unnest(sqlc.arg(user_agents)::text[])
ON CONFLICT (user_id, type, version) DO NOTHING;

-- name: PolicyAcceptanceRemove :exec
DELETE FROM policy_acceptances WHERE (user_id, type, version, accepted_at) IN (
    SELECT unnest(sqlc.arg(user_ids)::text[]), unnest(sqlc.arg(types)::text[]), unnest(sqlc.arg(versions)::text[]),
        unnest(sqlc.arg(accepted_ats)::timestamptz[])
);

-- name: PolicyAcceptanceRemoveByUser :exec
DELETE FROM policy_acceptances WHERE user_id = $1;
