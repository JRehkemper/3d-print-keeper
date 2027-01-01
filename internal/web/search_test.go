package web

import (
	"testing"
	"time"
)

// TestTimeMaxFromQuery covers the ?time_max= normalization (issue 014):
// Go duration strings parse ("2h", "90m", "3h12m45s"); anything that
// does not parse — and every non-positive duration — means "no
// condition". That is the pages' normalize-don't-reject answer to a
// malformed parameter: the raw value still echoes back in the form, and
// the search simply ignores it (the issue's search-page criterion).
func TestTimeMaxFromQuery(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want time.Duration
	}{
		{name: "hours", in: "2h", want: 2 * time.Hour},
		{name: "minutes", in: "90m", want: 90 * time.Minute},
		{name: "compound duration", in: "3h12m45s", want: 3*time.Hour + 12*time.Minute + 45*time.Second},
		{name: "surrounding whitespace", in: " 2h ", want: 2 * time.Hour},
		{name: "empty means no condition", in: "", want: 0},
		{name: "whitespace only means no condition", in: "   ", want: 0},
		{name: "unparsable means no condition", in: "soon", want: 0},
		{name: "bare number is not a duration", in: "120", want: 0},
		{name: "zero is not a bound", in: "0s", want: 0},
		{name: "negative is not a bound", in: "-1h", want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := timeMaxFromQuery(tt.in); got != tt.want {
				t.Errorf("timeMaxFromQuery(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}
