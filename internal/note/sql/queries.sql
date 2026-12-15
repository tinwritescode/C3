-- name: CreateNote :exec
INSERT INTO notes (id, title, body, created_at, version, updated_at)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: GetNoteByID :one
SELECT id, title, body, created_at, version, updated_at
FROM notes
WHERE id = $1;

-- name: ListNotesFirstPage :many
SELECT id, title, body, created_at, version, updated_at
FROM notes
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(page_limit);

-- name: ListNotesAfterCursor :many
SELECT id, title, body, created_at, version, updated_at
FROM notes
WHERE (created_at, id) > (sqlc.arg(cursor_created_at)::timestamptz, sqlc.arg(cursor_id)::uuid)
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(page_limit);

-- name: UpdateNoteOptimistic :one
UPDATE notes
SET title = sqlc.arg(title),
    body = sqlc.arg(body),
    version = version + 1,
    updated_at = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id) AND version = sqlc.arg(expected_version)
RETURNING id, title, body, created_at, version, updated_at;

-- name: NoteExists :one
SELECT EXISTS(SELECT 1 FROM notes WHERE id = $1);

-- name: DeleteNote :execrows
DELETE FROM notes
WHERE id = $1;
