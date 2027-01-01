package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/jrehkemper/3d-print-keeper/internal/auto"
	"github.com/jrehkemper/3d-print-keeper/internal/config"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
	"github.com/jrehkemper/3d-print-keeper/internal/storage"
)

// autoCmd implements "keeper auto [path] [--no-create] [--model ID]"
// (issue 42): the slice→upload half of the pull→slice→upload loop. It
// sweeps a directory — the argument, or KEEPER_AUTO_DIR — for slicer
// inputs (.stl/.3mf), slices each headless via KEEPER_SLICE_CMD, and
// imports the gcode as a new version of the model with the same name,
// creating it when missing. A single file path processes that one
// file, where --model ID pins the target instead of name matching.
// Like import, it reads DATABASE_URL and DATA_DIR from the environment
// (config.LoadAuto), brings the schema up to date (ADR 0008), and
// prints a per-file summary; the command exits non-zero when any file
// failed or was skipped, so cron and mail notice.
func autoCmd(ctx context.Context, args []string) error {
	path, opts, err := parseAutoArgs(args)
	if err != nil {
		return fmt.Errorf("keeper auto: %w", err)
	}

	cfg, err := config.LoadAuto()
	if err != nil {
		return fmt.Errorf("keeper auto: %w", err)
	}
	opts.SliceCmd = cfg.SliceCmd

	// Where to sweep: the argument, or KEEPER_AUTO_DIR.
	target := path
	if target == "" {
		target = cfg.AutoDir
		if target == "" {
			return fmt.Errorf("keeper auto: no directory given (usage: keeper auto [dir]; KEEPER_AUTO_DIR is unset)")
		}
	}

	// Fail fast on a missing path before touching the database.
	info, err := os.Stat(target) // #nosec G703 -- path is the operator's own CLI argument or KEEPER_AUTO_DIR setting; keeper auto slices and archives the files it points at
	if err != nil {
		return fmt.Errorf("keeper auto: %w", err)
	}

	// --model pins a single file's target; a directory run matches
	// every file by name instead.
	if info.IsDir() && opts.ModelID != 0 {
		return fmt.Errorf("keeper auto: --model applies to a single file, not a directory")
	}

	// Migrations run on auto like on import (ADR 0008), so a fresh
	// stack works without a manual "keeper migrate up" first.
	if _, err := db.MigrateUp(ctx, cfg.DatabaseURL); err != nil {
		return fmt.Errorf("keeper auto: migrate: %w", err)
	}

	pool, err := db.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("keeper auto: %w", err)
	}
	defer pool.Close()

	store, err := storage.New(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("keeper auto: %w", err)
	}
	pipe := ingest.New(pool, store, cfg.UploadMaxBytes)

	var summary auto.Summary
	if info.IsDir() {
		summary, err = auto.Run(ctx, pool, pipe, target, opts)
		if err != nil {
			return fmt.Errorf("keeper auto: %w", err)
		}
	} else {
		summary = auto.Summary{Results: []auto.Result{auto.ProcessFile(ctx, pool, pipe, target, opts)}}
	}

	// The operator's view: one line per file.
	for _, result := range summary.Results {
		fmt.Printf("%-8s %s: %s\n", result.Status, result.Path, result.Detail)
	}
	if len(summary.Results) == 0 {
		fmt.Println("keeper auto: no slicer inputs in", target)
		return nil
	}

	// Anything skipped or failed is reported and exits non-zero.
	notClean := 0
	for _, result := range summary.Results {
		if result.Status != auto.StatusImported && result.Status != auto.StatusCreated {
			notClean++
		}
	}
	if notClean > 0 {
		return fmt.Errorf("keeper auto: %d of %d files did not import cleanly", notClean, len(summary.Results))
	}
	return nil
}

// parseAutoArgs parses "keeper auto" arguments (issue 42): an optional
// path — a directory to sweep or a single file to process — plus
// --no-create and --model ID. --model requires a path: it pins one
// file's target, mirroring "keeper import"'s --model.
func parseAutoArgs(args []string) (string, auto.Options, error) {
	var (
		path string
		seen int // positional arguments seen
		opts auto.Options
	)

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--no-create":
			opts.NoCreate = true
		case "--model":
			if i+1 >= len(args) {
				return "", auto.Options{}, errors.New("--model needs a model id")
			}
			id, err := strconv.ParseInt(args[i+1], 10, 64)
			if err != nil {
				return "", auto.Options{}, fmt.Errorf("--model: invalid id %q: %w", args[i+1], err)
			}
			if id <= 0 {
				return "", auto.Options{}, fmt.Errorf("--model: id must be positive, got %d", id)
			}
			opts.ModelID = id
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				return "", auto.Options{}, fmt.Errorf("unknown flag %q", args[i])
			}
			if seen > 0 {
				return "", auto.Options{}, fmt.Errorf("unexpected argument %q (auto takes at most one path)", args[i])
			}
			path = args[i]
			seen++
		}
	}

	if opts.ModelID != 0 && path == "" {
		return "", auto.Options{}, errors.New("--model needs a file path (usage: keeper auto <file> --model ID)")
	}
	return path, opts, nil
}
