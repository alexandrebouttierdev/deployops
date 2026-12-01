// Package migrations embeds the versioned SQL migrations so that they can be
// applied from Go code (integration tests today, a migration command later).
package migrations

import "embed"

// FS contains every goose migration file of this directory.
//
//go:embed *.sql
var FS embed.FS
