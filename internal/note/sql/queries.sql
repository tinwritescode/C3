-- name: CreateNote :exec
INSERT INTO notes (id, title, body, created_at)
VALUES ($1, $2, $3, $4);

-- name: GetNoteByID :one
SELECT id, title, body, created_at
FROM notes
WHERE id = $1;

-- name: ListNotes :many
SELECT id, title, body, created_at
FROM notes
ORDER BY created_at ASC, id ASC;

-- name: DeleteNote :execrows
DELETE FROM notes
WHERE id = $1;
