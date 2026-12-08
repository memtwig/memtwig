package migrations

import "embed"

// FS embeds all PostgreSQL control plane SQL migrations in lexical order.
//
//go:embed *.sql
var FS embed.FS
