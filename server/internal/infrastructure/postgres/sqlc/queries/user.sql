-- name: UserInsert :exec
INSERT INTO users (id, name, alias, email, workspace, password, subs, latest_logout_at, metadata, verification, password_reset, created_at, updated_at, deleted_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14);

-- name: UserUpsert :exec
-- created_at is intentionally excluded from the ON CONFLICT SET clause: it is
-- set once on the first insert and must never be overwritten afterward.
INSERT INTO users (id, name, alias, email, workspace, password, subs, latest_logout_at, metadata, verification, password_reset, created_at, updated_at, deleted_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
ON CONFLICT (id) DO UPDATE SET
  name=EXCLUDED.name, alias=EXCLUDED.alias, email=EXCLUDED.email, workspace=EXCLUDED.workspace,
  password=EXCLUDED.password, subs=EXCLUDED.subs, latest_logout_at=EXCLUDED.latest_logout_at,
  metadata=EXCLUDED.metadata, verification=EXCLUDED.verification, password_reset=EXCLUDED.password_reset,
  updated_at=EXCLUDED.updated_at, deleted_at=EXCLUDED.deleted_at;

-- name: UserFindByID :one
SELECT * FROM users WHERE id = $1;

-- name: UserFindByIDs :many
SELECT * FROM users WHERE id = ANY($1::text[]);

-- name: UserFindAll :many
SELECT * FROM users ORDER BY id;

-- name: UserFindByEmail :one
-- Case-insensitive, matching the case-insensitive unique index on lower(email).
SELECT * FROM users WHERE lower(email) = lower($1);

-- name: UserFindByName :one
SELECT * FROM users WHERE name = $1;

-- name: UserFindByAlias :one
-- Case-insensitive, matching the partial unique index on lower(alias).
SELECT * FROM users WHERE lower(alias) = lower($1) AND alias <> '';

-- name: UserFindBySub :one
SELECT * FROM users WHERE subs @> ARRAY[$1::text] LIMIT 1;

-- name: UserFindByNameOrEmail :one
-- Exact name OR case-insensitive email (email is case-insensitively unique).
SELECT * FROM users WHERE name = $1 OR lower(email) = lower($1) LIMIT 1;

-- name: UserFindByVerification :one
SELECT * FROM users WHERE verification ->> 'code' = $1::text LIMIT 1;

-- name: UserFindByPasswordResetRequest :one
SELECT * FROM users WHERE password_reset ->> 'token' = $1::text LIMIT 1;

-- name: UserDelete :exec
DELETE FROM users WHERE id = $1;

-- name: UserClaimVerification :execrows
UPDATE users SET verification = sqlc.arg(verification)
WHERE id = sqlc.arg(id)
  AND NOT COALESCE((verification ->> 'verified')::boolean, false)
  AND COALESCE((verification ->> 'expiration')::timestamptz < sqlc.arg(now)::timestamptz, true);

-- name: UserExtendVerification :execrows
UPDATE users SET verification = jsonb_set(verification, '{expiration}', to_jsonb(sqlc.arg(expiration)::timestamptz))
WHERE id = sqlc.arg(id)
  AND verification ->> 'code' = sqlc.arg(code)::text
  AND NOT COALESCE((verification ->> 'verified')::boolean, false);

-- name: UserStorePasswordReset :execrows
-- Compares the address as UserFindByEmail does.
UPDATE users SET password_reset = sqlc.arg(password_reset)
WHERE id = sqlc.arg(id) AND lower(email) = lower(sqlc.arg(email)::text);
