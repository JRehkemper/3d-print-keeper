package ingest

import (
	"errors"
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/errs"
)

// TestValidateTarget covers the target rules of the pipeline contract:
// exactly one of an existing model id or a new model name (issue 005).
func TestValidateTarget(t *testing.T) {
	tests := []struct {
		name   string
		target Target
		want   error
	}{
		{
			name:   "existing model",
			target: Target{ModelID: 3},
		},
		{
			name:   "existing model with label",
			target: Target{ModelID: 3, Label: "v2 — fixed overhang"},
		},
		{
			name:   "new model",
			target: Target{NewName: "Bracket"},
		},
		{
			name:   "new model with label",
			target: Target{NewName: "Bracket", Label: "v1"},
			want:   nil,
		},
		{
			name:   "no target",
			target: Target{},
			want:   errs.ErrNoTarget,
		},
		{
			name:   "both targets",
			target: Target{ModelID: 3, NewName: "Bracket"},
			want:   errs.ErrBothTargets,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateTarget(tt.target)
			if tt.want == nil {
				if err != nil {
					t.Errorf("validateTarget(%+v) = %v, want nil", tt.target, err)
				}
				return
			}
			if !errors.Is(err, tt.want) {
				t.Errorf("validateTarget(%+v) = %v, want %v", tt.target, err, tt.want)
			}
		})
	}
}
