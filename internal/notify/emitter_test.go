package notify

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// recordingEmitter is the injectable sink: every bell / desktop call is
// recorded with its timestamp so the policy can be verified without a terminal.
type recordingEmitter struct {
	mu      sync.Mutex
	bells   []time.Time
	desktop []string
}

func (r *recordingEmitter) Bell() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bells = append(r.bells, time.Now())
}

func (r *recordingEmitter) Desktop(title, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.desktop = append(r.desktop, title+"|"+body)
}

func (r *recordingEmitter) counts() (bells int, desktop []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bells), append([]string(nil), r.desktop...)
}

// Completion policy per mode: every mode, success and failure, plus the
// min_duration boundary of "long" mode (just below is silent, at/above rings).
func TestNotifierCompletionHonoursMode(t *testing.T) {
	tests := []struct {
		name         string
		cfg          config.NotificationConfig
		duration     time.Duration
		failed       bool
		wantBells    int
		wantDesktop  int
		wantTitleHas string
	}{
		{name: "off never rings", cfg: config.NotificationConfig{Mode: "off"}, duration: time.Hour, wantBells: 0},
		{name: "off never rings on failure", cfg: config.NotificationConfig{Mode: "off"}, duration: time.Hour, failed: true, wantBells: 0},
		{name: "errors skips success", cfg: config.NotificationConfig{Mode: "errors"}, duration: time.Hour, wantBells: 0},
		{name: "errors rings on failure", cfg: config.NotificationConfig{Mode: "errors"}, duration: 10 * time.Millisecond, failed: true, wantBells: 1},
		{name: "long skips a short success", cfg: config.NotificationConfig{Mode: "long"}, duration: 2999 * time.Millisecond, wantBells: 0},
		{name: "long rings at the threshold", cfg: config.NotificationConfig{Mode: "long"}, duration: 3 * time.Second, wantBells: 1},
		{name: "long rings on failure regardless of duration", cfg: config.NotificationConfig{Mode: "long"}, duration: time.Millisecond, failed: true, wantBells: 1},
		{name: "all rings for a short success", cfg: config.NotificationConfig{Mode: "all"}, duration: 0, wantBells: 1},
		{name: "unknown mode falls back to long", cfg: config.NotificationConfig{Mode: "bogus"}, duration: 2999 * time.Millisecond, wantBells: 0},
		{name: "bell off silences the bell only", cfg: config.NotificationConfig{Mode: "all", Bell: bellPtr(false), Desktop: true}, duration: 0, wantBells: 0, wantDesktop: 1, wantTitleHas: "task complete"},
		{name: "desktop failure title", cfg: config.NotificationConfig{Mode: "all", Bell: bellPtr(false), Desktop: true}, duration: 0, failed: true, wantBells: 0, wantDesktop: 1, wantTitleHas: "task failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recordingEmitter{}
			New(rec).OnCompletion(tt.cfg, tt.duration, tt.failed, "did things")
			bells, desktop := rec.counts()
			if bells != tt.wantBells {
				t.Errorf("bells = %d, want %d", bells, tt.wantBells)
			}
			if len(desktop) != tt.wantDesktop {
				t.Fatalf("desktop = %v, want %d call(s)", desktop, tt.wantDesktop)
			}
			for _, d := range desktop {
				if !strings.Contains(d, tt.wantTitleHas) {
					t.Errorf("desktop %q lacks %q", d, tt.wantTitleHas)
				}
			}
		})
	}
}

// min_duration is compared in whole seconds (legacy: int(duration.Seconds())),
// so 2999ms is below a 3s threshold and 3000ms is at it; an explicit
// min_duration of 1s moves the boundary to 999ms / 1000ms.
func TestNotifierCompletionMinDurationBoundary(t *testing.T) {
	tests := []struct {
		minDuration int
		duration    time.Duration
		wantBells   int
	}{
		{minDuration: 1, duration: 999 * time.Millisecond, wantBells: 0},
		{minDuration: 1, duration: 1000 * time.Millisecond, wantBells: 1},
		{minDuration: 1, duration: 1500 * time.Millisecond, wantBells: 1},
		{minDuration: 3, duration: 2999 * time.Millisecond, wantBells: 0},
		{minDuration: 3, duration: 3000 * time.Millisecond, wantBells: 1},
		{minDuration: 0, duration: 2999 * time.Millisecond, wantBells: 0},
		{minDuration: 0, duration: 3 * time.Second, wantBells: 1},
	}
	for _, tt := range tests {
		rec := &recordingEmitter{}
		New(rec).OnCompletion(config.NotificationConfig{Mode: "long", MinDuration: tt.minDuration}, tt.duration, false, "ok")
		bells, _ := rec.counts()
		if bells != tt.wantBells {
			t.Errorf("min_duration=%d duration=%s: bells = %d, want %d", tt.minDuration, tt.duration, bells, tt.wantBells)
		}
	}
}

// Input-needed policy: only mode "off" silences it; desktop carries the
// "ggcode: input needed" title and a default body when the summary is empty.
func TestNotifierInputNeeded(t *testing.T) {
	rec := &recordingEmitter{}
	New(rec).OnInputNeeded(config.NotificationConfig{Mode: "off", Bell: bellPtr(true), Desktop: true}, "Approval needed: bash")
	if bells, desktop := rec.counts(); bells != 0 || len(desktop) != 0 {
		t.Fatalf("off mode: bells=%d desktop=%v, want silence", bells, desktop)
	}

	rec = &recordingEmitter{}
	New(rec).OnInputNeeded(config.NotificationConfig{Mode: "long"}, "Approval needed: bash")
	if bells, desktop := rec.counts(); bells != 1 || len(desktop) != 0 {
		t.Fatalf("long mode: bells=%d desktop=%v, want one bell and no desktop", bells, desktop)
	}

	rec = &recordingEmitter{}
	New(rec).OnInputNeeded(config.NotificationConfig{Mode: "all", Bell: bellPtr(false), Desktop: true}, "")
	bells, desktop := rec.counts()
	if bells != 0 || len(desktop) != 1 {
		t.Fatalf("bell off: bells=%d desktop=%v, want desktop only", bells, desktop)
	}
	if want := "ggcode: input needed|The agent is waiting for your response."; desktop[0] != want {
		t.Errorf("desktop = %q, want %q", desktop[0], want)
	}

	rec = &recordingEmitter{}
	New(rec).OnInputNeeded(config.NotificationConfig{Mode: "all", Bell: bellPtr(true), Desktop: true}, "Question: Setup")
	bells, desktop = rec.counts()
	if bells != 1 || len(desktop) != 1 || desktop[0] != "ggcode: input needed|Question: Setup" {
		t.Fatalf("bell+desktop: bells=%d desktop=%v", bells, desktop)
	}
}

// New(nil) is the production notifier; it must not be nil and the package-level
// entry points must keep the same shape (legacy callers).
func TestNewNilUsesDefaultEmitter(t *testing.T) {
	n := New(nil)
	if n == nil || n.em == nil {
		t.Fatal("New(nil) must fall back to the default emitter")
	}
	// A silent config exercises the path without touching stdout.
	n.OnCompletion(config.NotificationConfig{Mode: "off"}, time.Second, false, "")
	n.OnInputNeeded(config.NotificationConfig{Mode: "off"}, "")
	OnCompletion(config.NotificationConfig{Mode: "off"}, time.Second, false, "")
	OnInputNeeded(config.NotificationConfig{Mode: "off"}, "")
}
