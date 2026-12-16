-- name: DeleteExpiredIdempotencyKey :exec
DELETE FROM idempotency_keys
WHERE principal_id = $1 AND key = $2 AND expires_at <= $3;

-- name: InsertIdempotencyKey :execrows
INSERT INTO idempotency_keys (
    principal_id, key, method, path, request_hash, status, expires_at
)
VALUES ($1, $2, $3, $4, $5, 'in_progress', $6)
ON CONFLICT (principal_id, key) DO NOTHING;

-- name: GetIdempotencyKey :one
SELECT principal_id, key, method, path, request_hash, status,
       response_code, response_body, content_type, created_at, expires_at, response_headers
FROM idempotency_keys
WHERE principal_id = $1 AND key = $2;

-- name: CompleteIdempotencyKey :exec
UPDATE idempotency_keys
SET status = 'completed',
    response_code = $3,
    response_body = $4,
    content_type = $5,
    response_headers = $6
WHERE principal_id = $1 AND key = $2;

-- name: DeleteIdempotencyKey :exec
DELETE FROM idempotency_keys
WHERE principal_id = $1 AND key = $2;
