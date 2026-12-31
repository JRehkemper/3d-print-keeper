// Package errs defines the sentinel errors the application shares, in one
// place, so every defined error is visible in a single overview (PR #35
// review feedback). Call sites wrap them with context (fmt.Errorf "...:
// %w"); callers inspect them with errors.Is. New sentinel errors belong
// here, with a doc comment naming where they originate.
package errs

import "errors"

// ErrModelNotFound reports that a model id does not exist in the archive.
// It originates in db.LockModel, which wraps it when the row lock finds no
// model.
var ErrModelNotFound = errors.New("model not found")

// ErrNoTarget reports an import that names neither a target model nor a
// new model name. It originates in ingest.Pipeline.Import's target
// validation (the CLI flags: --model <id> or --new <name>).
var ErrNoTarget = errors.New("exactly one target is required: --model <id> or --new <name>")

// ErrBothTargets reports an import that names both an existing model and
// a new model name. It originates in ingest.Pipeline.Import's target
// validation (the CLI flags --model and --new are mutually exclusive).
var ErrBothTargets = errors.New("--model and --new are mutually exclusive")
