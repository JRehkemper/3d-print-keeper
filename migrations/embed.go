// Package migrations holds the schema migrations for 3D Print Keeper.
//
// Migration files are numbered and append-only (docs/GUIDELINES.md,
// "Migrations"): each version has a <version>_<name>.up.sql and a
// <version>_<name>.down.sql. Files are embedded at compile time and applied
// by internal/db (issue 002, ADR 0008).
package migrations

import "embed"

// FS holds every migration file, embedded at compile time. It is the
// migration source for golang-migrate (see internal/db).
//
//go:embed *.sql
var FS embed.FS
