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

// ErrRequestNotFound reports that a print request id does not exist. It
// originates in queue.Service, which wraps it when a transition or a
// file choice finds no request.
var ErrRequestNotFound = errors.New("print request not found")

// ErrInvalidTransition reports a status transition the print queue's
// state machine does not allow (ARCHITECTURE §8: requested → scheduled
// → printed; requested and scheduled may be cancelled; printed and
// cancelled are terminal). It originates in queue.Service.Transition.
var ErrInvalidTransition = errors.New("invalid status transition")

// ErrFileNotOfModel reports a chosen file that does not belong to the
// print request's model — including a file id that does not exist at
// all, which cannot belong to anything. It originates in
// queue.Service.ChooseFile.
var ErrFileNotOfModel = errors.New("file does not belong to the model")
