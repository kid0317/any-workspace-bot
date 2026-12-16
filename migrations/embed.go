// Package migrations contains only the isolated S01 development schema.
package migrations

import "embed"

//go:embed *.sql
var Files embed.FS
