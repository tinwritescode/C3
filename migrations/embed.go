// Package migrations embeds SQL migration files directly into the binary so
// the server can run automatic migrations on startup without external file paths.
package migrations

import "embed"

// FS holds all versioned SQL migrations executed by pressly/goose/v3.
//
//go:embed *.sql
var FS embed.FS
