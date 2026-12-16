-- name: CreateNote :exec
INSERT INTO notes (id, title, body, created_at, version, updated_at, owner_id)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetNoteByID :one
SELECT id, title, body, created_at, version, updated_at, owner_id
FROM notes
WHERE id = $1 AND owner_id = $2;

-- name: ListNotesFirstPage :many
SELECT id, title, body, created_at, version, updated_at, owner_id
FROM notes
WHERE owner_id = sqlc.arg(owner_id)
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(page_limit);

-- name: ListNotesAfterCursor :many
SELECT id, title, body, created_at, version, updated_at, owner_id
FROM notes
WHERE owner_id = sqlc.arg(owner_id)
  AND (created_at, id) > (sqlc.arg(cursor_created_at)::timestamptz, sqlc.arg(cursor_id)::uuid)
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(page_limit);

-- name: UpdateNoteOptimistic :one
UPDATE notes
SET title = COALESCE(sqlc.narg(title), title),
    body = COALESCE(sqlc.narg(body), body),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id)
  AND owner_id = sqlc.arg(owner_id)
  AND (sqlc.arg(match_any)::boolean OR version = ANY(sqlc.arg(expected_versions)::int[]))
RETURNING id, title, body, created_at, version, updated_at, owner_id;

-- name: NoteExistsForOwner :one
SELECT EXISTS(SELECT 1 FROM notes WHERE id = $1 AND owner_id = $2);

-- name: DeleteNote :execrows
DELETE FROM notes
WHERE id = $1 AND owner_id = $2;
