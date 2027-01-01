// Package auto slices model files headless and imports the results
// (issue 42): the slice→upload half of the pull→slice→upload loop. A
// run is a one-shot over a directory (or a single file): every slicer
// input (.stl/.3mf) is sliced via KEEPER_SLICE_CMD and the .gcode goes
// through the ingest pipeline (ADR 0002) — the same pipeline the web
// upload and, later, the folder watcher (issue 021) reuse.
//
// Files are independent: a slice or import failure is recorded on the
// file and the run continues, and the archive only grows through
// successful ingests. ProcessFile is the reusable core (file → slice
// → import) a watcher can call per event; Run sweeps a directory.
package auto

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jrehkemper/3d-print-keeper/internal/db"
	"github.com/jrehkemper/3d-print-keeper/internal/ingest"
)

// inputExts are the file extensions auto treats as slicer inputs,
// case-insensitive: the model formats a headless slicer consumes.
// .gcode is deliberately absent — it is what slicing produces, and
// "keeper import" already archives it.
var inputExts = []string{".stl", ".3mf"}

// The per-file statuses a run reports.
const (
	// StatusImported marks a new version of an existing model.
	StatusImported = "imported"
	// StatusCreated marks version 1 of a newly created model.
	StatusCreated = "created"
	// StatusSkipped marks a file not imported by design: no model
	// matched its name and --no-create is set.
	StatusSkipped = "skipped"
	// StatusFailed marks a slicer or import error; the Detail
	// carries the reason.
	StatusFailed = "failed"
)

// Options configures a run.
type Options struct {
	// SliceCmd is the slicer command template (KEEPER_SLICE_CMD): a
	// shell command run through sh -c with {input} and {output}
	// placeholders, substituted with shell-quoted paths. Both
	// placeholders are required.
	SliceCmd string

	// NoCreate turns "no model matches the file name" into
	// report-and-skip instead of creating the model (--no-create).
	NoCreate bool

	// ModelID pins the import target for a single file (--model):
	// name matching is skipped and the gcode lands as a new version
	// of this model. 0 means "match by name".
	ModelID int64
}

// Result reports what happened to one input file.
type Result struct {
	Path   string // the input file's path
	Status string // StatusImported, StatusCreated, StatusSkipped, or StatusFailed
	Detail string // target and size, the skip reason, or the failure reason
}

// Summary is a run's per-file results, in processing order.
type Summary struct {
	Results []Result
}

// Run processes every slicer input in dir — one at a time, in name
// order — by slicing it and importing the result. The directory is
// not recursed into; directories and non-input files are skipped. A
// failure in one file never stops the others: it is recorded on the
// file's Result and the run continues.
func Run(ctx context.Context, pool *pgxpool.Pool, pipe *ingest.Pipeline, dir string, opts Options) (Summary, error) {
	if err := validateOptions(opts); err != nil {
		return Summary{}, err
	}

	files, err := inputFiles(dir)
	if err != nil {
		return Summary{}, fmt.Errorf("auto: read %s: %w", dir, err)
	}

	var summary Summary
	for _, path := range files {
		summary.Results = append(summary.Results, ProcessFile(ctx, pool, pipe, path, opts))
	}
	return summary, nil
}

// ProcessFile slices one model file and imports the result — the
// reusable core (file → slice → import) that Run and, later, the
// folder watcher (issue 021) build on. The slice goes to a temp file
// removed when ProcessFile returns, so partial or failed output never
// touches the archive; only a slicer exit 0 with non-empty output is
// imported. Errors come back as a failed Result, never as a run
// stopper: per-file isolation is the contract.
func ProcessFile(ctx context.Context, pool *pgxpool.Pool, pipe *ingest.Pipeline, path string, opts Options) Result {
	if err := validateOptions(opts); err != nil {
		return Result{Path: path, Status: StatusFailed, Detail: err.Error()}
	}
	if !isInput(path) {
		return Result{Path: path, Status: StatusFailed, Detail: fmt.Sprintf("not a slicer input (expected one of %s)", strings.Join(inputExts, ", "))}
	}

	out, err := os.CreateTemp("", "keeper-auto-*.gcode")
	if err != nil {
		return Result{Path: path, Status: StatusFailed, Detail: fmt.Sprintf("create temp slice file: %v", err)}
	}
	outPath := out.Name()
	_ = out.Close() // the slicer opens the path itself
	defer func() { _ = os.Remove(outPath) }()

	// Where the gcode lands: the --model override, else the
	// name-matched model, else a new one named after the file
	// (skipped under --no-create).
	var target ingest.Target
	switch {
	case opts.ModelID != 0:
		target.ModelID = opts.ModelID
	default:
		name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		id, err := db.LookupModelByName(ctx, pool, name)
		switch {
		case err == nil:
			target.ModelID = id
		case errors.Is(err, pgx.ErrNoRows):
			if opts.NoCreate {
				return Result{Path: path, Status: StatusSkipped, Detail: fmt.Sprintf("no model named %q and --no-create is set", name)}
			}
			target.NewName = name
		default:
			return Result{Path: path, Status: StatusFailed, Detail: fmt.Sprintf("model lookup failed: %v", err)}
		}
	}

	// Slice into the temp file.
	if _, err := runSlice(ctx, opts.SliceCmd, path, outPath); err != nil {
		return Result{Path: path, Status: StatusFailed, Detail: fmt.Sprintf("slice: %v", err)}
	}

	// The gate: only a non-empty slice is imported.
	info, err := os.Stat(outPath)
	if err != nil || info.Size() == 0 {
		return Result{Path: path, Status: StatusFailed, Detail: "slicer produced no output"}
	}

	res, err := pipe.Import(ctx, outPath, target)
	if err != nil {
		return Result{Path: path, Status: StatusFailed, Detail: err.Error()}
	}

	status := StatusImported
	if target.NewName != "" {
		status = StatusCreated
	}
	return Result{
		Path:   path,
		Status: status,
		Detail: fmt.Sprintf("model %d version %d, %d bytes", res.ModelID, res.VersionID, res.Size),
	}
}

// inputFiles returns the slicer inputs in dir in name order (the
// order os.ReadDir reports): directories and files without a slicer
// input extension are skipped.
func inputFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !isInput(e.Name()) {
			continue
		}
		files = append(files, filepath.Join(dir, e.Name()))
	}
	return files, nil
}

// isInput reports whether name has a slicer-input extension
// (case-insensitive).
func isInput(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	for _, candidate := range inputExts {
		if ext == candidate {
			return true
		}
	}
	return false
}

// validateOptions checks the run options: the slicer command template
// must be present and carry both placeholders — the command has to
// know what to slice and where the result goes.
func validateOptions(opts Options) error {
	cmd := strings.TrimSpace(opts.SliceCmd)
	if cmd == "" {
		return errors.New("auto: slice command is required (KEEPER_SLICE_CMD)")
	}
	for _, placeholder := range []string{"{input}", "{output}"} {
		if !strings.Contains(cmd, placeholder) {
			return fmt.Errorf("auto: slice command template lacks %s", placeholder)
		}
	}
	return nil
}

// expandTemplate substitutes the {input} and {output} placeholders
// with shell-quoted paths. The template is expected to carry both
// (validateOptions checked); the result is a shell command line.
func expandTemplate(template, input, output string) string {
	cmdText := strings.ReplaceAll(template, "{input}", shellQuote(input))
	return strings.ReplaceAll(cmdText, "{output}", shellQuote(output))
}

// shellQuote quotes s for the shell: wrapped in single quotes with
// every interior single quote closed, escaped, and reopened.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runSlice runs the command template with {input} and {output}
// substituted (shell-quoted) through sh -c. It returns everything the
// slicer wrote to stdout and stderr; on failure the error carries an
// excerpt of the output — the slicer's complaint is what the operator
// needs to see.
func runSlice(ctx context.Context, template, input, output string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", expandTemplate(template, input, output)) // #nosec G204 -- KEEPER_SLICE_CMD is operator-controlled env configuration, the same trust level as DATABASE_URL and DATA_DIR; the substituted paths are shell-quoted
	out, err := cmd.CombinedOutput()
	if err == nil {
		return out, nil
	}
	if excerpt := outputExcerpt(out); excerpt != "" {
		return out, fmt.Errorf("%w: %s", err, excerpt)
	}
	return out, fmt.Errorf("%w", err)
}

// outputExcerpt returns up to 200 runes of s — the last 200 when
// longer, which is where a slicer's complaint usually ends up.
func outputExcerpt(s []byte) string {
	text := strings.TrimSpace(string(s))
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > 200 {
		return "…" + string(runes[len(runes)-200:])
	}
	return text
}
