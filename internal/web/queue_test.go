package web

import (
	"testing"

	"github.com/jrehkemper/3d-print-keeper/internal/queue"
)

// TestNormalizeQueueStatus covers the ?status= canonicalization (issue
// 016): the four status names, "all", and "open" pass through; empty
// and anything unknown fall back to the default view (empty string) —
// the pages' normalize-don't-reject answer to a malformed parameter.
func TestNormalizeQueueStatus(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty is the default view", in: "", want: ""},
		{name: "open is the default view", in: "open", want: "open"},
		{name: "all", in: "all", want: "all"},
		{name: "requested", in: "requested", want: "requested"},
		{name: "scheduled", in: "scheduled", want: "scheduled"},
		{name: "printed", in: "printed", want: "printed"},
		{name: "cancelled", in: "cancelled", want: "cancelled"},
		{name: "unknown falls back to the default view", in: "bogus", want: ""},
		{name: "case is not folded", in: "PRINTED", want: ""},
		{name: "whitespace is not trimmed here", in: " printed ", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeQueueStatus(tt.in); got != tt.want {
				t.Errorf("normalizeQueueStatus(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestStatusBadgeClass covers the badge classes the pages render
// statuses with (issue 75): the open statuses take the neutral accent
// badge, printed the success tint, cancelled the alert tint.
func TestStatusBadgeClass(t *testing.T) {
	tests := []struct {
		status queue.Status
		want   string
	}{
		{queue.StatusRequested, "badge"},
		{queue.StatusScheduled, "badge"},
		{queue.StatusPrinted, "badge badge-printed"},
		{queue.StatusCancelled, "badge badge-cancelled"},
	}
	for _, tt := range tests {
		if got := statusBadgeClass(tt.status); got != tt.want {
			t.Errorf("statusBadgeClass(%q) = %q, want %q", tt.status, got, tt.want)
		}
	}
}

// TestQueueStatuses covers the status-filter mapping (issue 016): "all"
// is every status, a single status name is that status, and the default
// (empty or "open") is the open requests — requested and scheduled.
func TestQueueStatuses(t *testing.T) {
	tests := []struct {
		name   string
		status string
		want   []queue.Status
	}{
		{
			name:   "empty is the open view",
			status: "",
			want:   []queue.Status{queue.StatusRequested, queue.StatusScheduled},
		},
		{
			name:   "open is the open view",
			status: "open",
			want:   []queue.Status{queue.StatusRequested, queue.StatusScheduled},
		},
		{
			name:   "all is every status",
			status: "all",
			want: []queue.Status{
				queue.StatusRequested, queue.StatusScheduled,
				queue.StatusPrinted, queue.StatusCancelled,
			},
		},
		{
			name:   "requested",
			status: "requested",
			want:   []queue.Status{queue.StatusRequested},
		},
		{
			name:   "scheduled",
			status: "scheduled",
			want:   []queue.Status{queue.StatusScheduled},
		},
		{
			name:   "printed",
			status: "printed",
			want:   []queue.Status{queue.StatusPrinted},
		},
		{
			name:   "cancelled",
			status: "cancelled",
			want:   []queue.Status{queue.StatusCancelled},
		},
		{
			name:   "unknown falls back to the open view",
			status: "bogus",
			want:   []queue.Status{queue.StatusRequested, queue.StatusScheduled},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := queueStatuses(tt.status)
			if len(got) != len(tt.want) {
				t.Fatalf("queueStatuses(%q) = %v, want %v", tt.status, got, tt.want)
			}
			for i, want := range tt.want {
				if got[i] != want {
					t.Errorf("queueStatuses(%q)[%d] = %q, want %q", tt.status, i, got[i], want)
				}
			}
		})
	}
}
