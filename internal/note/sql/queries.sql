-- name: CreateNote :exec
INSERT INTO notes (id, title, body, created_at)
VALUES ($1, $2, $3, $4);

-- name: GetNoteByID :one
SELECT id, title, body, created_at
FROM notes
WHERE id = $1;

-- name: ListNotesFirstPage :many
SELECT id, title, body, created_at
FROM notes
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(page_limit);

-- name: ListNotesAfterCursor :many
SELECT id, title, body, created_at
FROM notes
WHERE (created_at, id) > (sqlc.arg(cursor_created_at)::timestamptz, sqlc.arg(cursor_id)::uuid)
ORDER BY created_at ASC, id ASC
LIMIT sqlc.arg(page_limit);

-- name: DeleteNote :execrows
DELETE FROM notes
WHERE id = $1;
