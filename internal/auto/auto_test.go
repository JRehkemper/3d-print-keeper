package auto

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestValidateOptions covers the template contract (issue 42): the
// slicer command must be present and carry both placeholders — the
// command has to know what to slice and where the result goes.
func TestValidateOptions(t *testing.T) {
	tests := []struct {
		name    string
		cmd     string
		wantErr string // substring expected in the error message
	}{
		{name: "both placeholders", cmd: "slicer {input} --out {output}"},
		{name: "placeholders in any order", cmd: "slicer --out {output} {input}"},
		{name: "empty command", cmd: "", wantErr: "slice command is required"},
		{name: "whitespace command", cmd: "   ", wantErr: "slice command is required"},
		{name: "missing output placeholder", cmd: "slicer {input}", wantErr: "lacks {output}"},
		{name: "missing input placeholder", cmd: "slicer --out {output}", wantErr: "lacks {input}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateOptions(Options{SliceCmd: tt.cmd})
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("validateOptions(%q) = %v, want nil", tt.cmd, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("validateOptions(%q) = %v, want error containing %q", tt.cmd, err, tt.wantErr)
			}
		})
	}
}

// TestExpandTemplateAndQuote checks placeholder substitution and the
// shell quoting of the substituted paths (issue 42): paths with
// spaces or quotes survive the sh -c round trip.
func TestExpandTemplateAndQuote(t *testing.T) {
	got := expandTemplate("slicer {input} --out {output}", "/tmp/my model.stl", "/tmp/out'put.gcode")
	want := `slicer '/tmp/my model.stl' --out '/tmp/out'\''put.gcode'`
	if got != want {
		t.Errorf("expandTemplate() = %q, want %q", got, want)
	}
}

// TestIsInput covers the slicer-input extension filter: .stl and .3mf
// in any case, everything else out — .gcode is what slicing produces,
// not an input.
func TestIsInput(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{"model.stl", true},
		{"MODEL.STL", true},
		{"model.3mf", true},
		{"model.3MF", true},
		{"model.gcode", false},
		{"notes.txt", false},
		{"noext", false},
		{"model.stl.bak", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isInput(tt.name); got != tt.want {
				t.Errorf("isInput(%q) = %v, want %v", tt.name, got, tt.want)
			}
		})
	}
}

// TestInputFiles covers the directory sweep filter (issue 42): only
// .stl/.3mf files, in name order, directories skipped even when they
// are named like inputs.
func TestInputFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.3mf", "a.stl", "notes.txt", "old.gcode"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.stl"), 0o750); err != nil {
		t.Fatalf("mkdir sub.stl: %v", err)
	}

	got, err := inputFiles(dir)
	if err != nil {
		t.Fatalf("inputFiles: %v", err)
	}
	want := []string{filepath.Join(dir, "a.stl"), filepath.Join(dir, "b.3mf")}
	if len(got) != len(want) {
		t.Fatalf("inputFiles() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("inputFiles()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestOutputExcerpt covers the failure-detail excerpt: short output
// passes through trimmed, long output keeps its last 200 runes behind
// an ellipsis, blank output stays blank.
func TestOutputExcerpt(t *testing.T) {
	if got := outputExcerpt([]byte("boom\n")); got != "boom" {
		t.Errorf("outputExcerpt(short) = %q, want %q", got, "boom")
	}
	if got := outputExcerpt([]byte("   \n")); got != "" {
		t.Errorf("outputExcerpt(blank) = %q, want %q", got, "")
	}
	long := strings.Repeat("x", 300)
	got := outputExcerpt([]byte(long))
	if got == "" || !strings.HasPrefix(got, "…") || len([]rune(got)) != 201 {
		t.Errorf("outputExcerpt(long) = %q, want ellipsis plus 200 runes", got)
	}
}

// TestRunSlice runs the real command path with trivial shell commands
// (issue 42): a successful slice lands in the output path, a failing
// slicer's stderr comes back in the error, and a clean failure stays
// clean.
func TestRunSlice(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.stl")
	out := filepath.Join(dir, "out.gcode")
	if err := os.WriteFile(in, []byte("BYTES"), 0o600); err != nil {
		t.Fatalf("write input: %v", err)
	}

	if _, err := runSlice(t.Context(), "cp {input} {output}", in, out); err != nil {
		t.Fatalf("runSlice: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "BYTES" {
		t.Errorf("sliced output = %q (err %v), want BYTES", got, err)
	}

	// A failing slicer: the complaint comes back in the error.
	_, err = runSlice(t.Context(), "printf 'boom\\n' >&2; exit 1", filepath.Join(dir, "missing.stl"), out)
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("runSlice failing = %v, want exit status 1 carrying boom", err)
	}

	// A clean failure: no output to carry.
	_, err = runSlice(t.Context(), "exit 1", in, out)
	if err == nil || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("runSlice silent failure = %v, want exit status 1", err)
	}
}
