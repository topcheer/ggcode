package notify

import (
	"bytes"
	"io"
	"os"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func TestOnCompletionMode(t *testing.T) {
	tests := []struct {
		name     string
		cfg      config.NotificationConfig
		duration time.Duration
		failed   bool

		wantMode string
	}{
		{
			name:     "off mode never notifies",
			cfg:      config.NotificationConfig{Mode: "off", Bell: bellPtr(true)},
			duration: 10 * time.Second,
			failed:   false,
			wantMode: "off",
		},
		{
			name:     "errors mode skips success",
			cfg:      config.NotificationConfig{Mode: "errors", Bell: bellPtr(true)},
			duration: 10 * time.Second,
			failed:   false,
			wantMode: "errors",
		},
		{
			name:     "long mode skips short runs",
			cfg:      config.NotificationConfig{Mode: "long", Bell: bellPtr(true)},
			duration: 1 * time.Second,
			failed:   false,
			wantMode: "long",
		},
		{
			name:     "long mode fires for long runs",
			cfg:      config.NotificationConfig{Mode: "long", Bell: bellPtr(true)},
			duration: 10 * time.Second,
			failed:   false,
			wantMode: "long",
		},
		{
			name:     "all mode always fires",
			cfg:      config.NotificationConfig{Mode: "all", Bell: bellPtr(true)},
			duration: 0,
			failed:   false,
			wantMode: "all",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.EffectiveMode(); got != tt.wantMode {
				t.Errorf("EffectiveMode() = %q, want %q", got, tt.wantMode)
			}

			OnCompletion(tt.cfg, tt.duration, tt.failed, "test summary")
		})
	}
}

// TestDefaultEmitterEntryPoints folds the two former DoesNotPanic pins. The
// package-level entry points run on the production stdout emitter, so the
// observable is the BEL byte count: every row states how often the bell must
// ring for a success / failure completion, or for a filled / empty input
// summary. The per-mode policy itself is pinned with a recording emitter in
// TestNotifierCompletionHonoursMode and TestNotifierInputNeeded (emitter_test.go).
func TestDefaultEmitterEntryPoints(t *testing.T) {
	t.Run("OnCompletion", func(t *testing.T) {
		bells := captureStdoutBells(t)
		cases := []struct {
			name        string
			cfg         config.NotificationConfig
			wantSuccess int
			wantFailure int
		}{
			{name: "default mode is long and rings for a long run", cfg: config.NotificationConfig{}, wantSuccess: 1, wantFailure: 1},
			{name: "off never rings", cfg: config.NotificationConfig{Mode: "off"}},
			{name: "all always rings", cfg: config.NotificationConfig{Mode: "all", Bell: bellPtr(true), Desktop: true}, wantSuccess: 1, wantFailure: 1},
			{name: "errors rings only on failure", cfg: config.NotificationConfig{Mode: "errors", Desktop: true}, wantFailure: 1},
			{name: "bell off silences the bell", cfg: config.NotificationConfig{Mode: "long", Bell: bellPtr(false), Desktop: false}},
			{name: "unknown mode falls back to long", cfg: config.NotificationConfig{Mode: "unknown", Bell: bellPtr(true)}, wantSuccess: 1, wantFailure: 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := bells.ring(func() { OnCompletion(tc.cfg, 5*time.Second, false, "test") }); got != tc.wantSuccess {
					t.Errorf("success: %d bell(s), want %d", got, tc.wantSuccess)
				}
				if got := bells.ring(func() { OnCompletion(tc.cfg, 5*time.Second, true, "test") }); got != tc.wantFailure {
					t.Errorf("failure: %d bell(s), want %d", got, tc.wantFailure)
				}
			})
		}
	})

	t.Run("OnInputNeeded", func(t *testing.T) {
		bells := captureStdoutBells(t)
		cases := []struct {
			name     string
			cfg      config.NotificationConfig
			wantBell int // per call, the same for a filled and an empty summary
		}{
			{name: "default mode rings", cfg: config.NotificationConfig{}, wantBell: 1},
			{name: "off stays silent", cfg: config.NotificationConfig{Mode: "off"}},
			{name: "all rings", cfg: config.NotificationConfig{Mode: "all", Bell: bellPtr(true), Desktop: true}, wantBell: 1},
			{name: "errors rings", cfg: config.NotificationConfig{Mode: "errors", Desktop: true}, wantBell: 1},
			{name: "bell off silences the bell", cfg: config.NotificationConfig{Mode: "long", Bell: bellPtr(false), Desktop: false}},
			{name: "unknown mode falls back to long and rings", cfg: config.NotificationConfig{Mode: "unknown", Bell: bellPtr(true)}, wantBell: 1},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				for _, summary := range []string{"test", ""} {
					if got := bells.ring(func() { OnInputNeeded(tc.cfg, summary) }); got != tc.wantBell {
						t.Errorf("summary %q: %d bell(s), want %d", summary, got, tc.wantBell)
					}
				}
			})
		}
	})
}

// stdoutBells captures os.Stdout so the BEL bytes of the production emitter
// can be counted. The capture is armed only for the duration of ring's fn, so
// the test framework's own output never lands in the pipe.
type stdoutBells struct {
	t       *testing.T
	restore *os.File
	r, w    *os.File
}

func captureStdoutBells(t *testing.T) *stdoutBells {
	t.Helper()
	c := &stdoutBells{t: t, restore: os.Stdout}
	t.Cleanup(func() {
		os.Stdout = c.restore
		c.closePipe()
	})
	return c
}

// ring redirects os.Stdout, runs fn, restores it and reports the BEL bytes
// fn wrote.
func (c *stdoutBells) ring(fn func()) int {
	c.t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		c.t.Fatal(err)
	}
	c.r, c.w = r, w
	os.Stdout = w
	defer func() {
		os.Stdout = c.restore
		c.closePipe()
	}()
	fn()
	os.Stdout = c.restore
	c.w.Close()
	buf, err := io.ReadAll(c.r)
	c.r.Close()
	c.r, c.w = nil, nil
	if err != nil {
		c.t.Fatalf("reading the captured stdout: %v", err)
	}
	return bytes.Count(buf, []byte("\a"))
}

func (c *stdoutBells) closePipe() {
	if c.r != nil {
		c.r.Close()
	}
	if c.w != nil {
		c.w.Close()
	}
	c.r, c.w = nil, nil
}

func TestEffectiveMinDuration(t *testing.T) {
	tests := []struct {
		cfg  config.NotificationConfig
		want int
	}{
		{config.NotificationConfig{}, 3},
		{config.NotificationConfig{MinDuration: 0}, 3},
		{config.NotificationConfig{MinDuration: 10}, 10},
		{config.NotificationConfig{MinDuration: -1}, 3},
	}
	for _, tt := range tests {
		if got := tt.cfg.EffectiveMinDuration(); got != tt.want {
			t.Errorf("EffectiveMinDuration() = %d, want %d", got, tt.want)
		}
	}
}

func TestEffectiveInputBellDelay(t *testing.T) {
	tests := []struct {
		cfg  config.NotificationConfig
		want int
	}{
		{config.NotificationConfig{}, 5},
		{config.NotificationConfig{InputBellDelay: 0}, 5},
		{config.NotificationConfig{InputBellDelay: 10}, 10},
		{config.NotificationConfig{InputBellDelay: -1}, 0},
	}
	for _, tt := range tests {
		if got := tt.cfg.EffectiveInputBellDelay(); got != tt.want {
			t.Errorf("EffectiveInputBellDelay() = %d, want %d", got, tt.want)
		}
	}
}

func TestShouldBell(t *testing.T) {
	tests := []struct {
		cfg  config.NotificationConfig
		want bool
	}{
		{config.NotificationConfig{}, true},
		{config.NotificationConfig{Bell: bellPtr(true)}, true},
		{config.NotificationConfig{Bell: bellPtr(false)}, false},
		{config.NotificationConfig{Desktop: true}, true},
		{config.NotificationConfig{Bell: bellPtr(true), Desktop: true}, true},
		{config.NotificationConfig{Bell: bellPtr(false), Desktop: true}, false},
	}
	for _, tt := range tests {
		if got := tt.cfg.ShouldBell(); got != tt.want {
			t.Errorf("ShouldBell() = %v, want %v", got, tt.want)
		}
	}
}
