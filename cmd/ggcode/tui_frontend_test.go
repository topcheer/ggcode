package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// run() validates the deprecated --tui flag before it resolves a provider or
// touches the config: a handoff from an older install that still passes
// --tui=bubbletea stops with the removal message instead of starting anything.
func TestRunRejectsRemovedTUIFrontendBeforeResolvingProvider(t *testing.T) {
	prev := tuiFrontendFlag
	t.Cleanup(func() { tuiFrontendFlag = prev })
	for _, raw := range []string{"bubbletea", "legacy"} {
		tuiFrontendFlag = raw
		err := run(&config.Config{}, "", "", false, false)
		if err == nil || !strings.Contains(err.Error(), "removed") || !strings.Contains(err.Error(), "--plain") {
			t.Fatalf("run with --tui=%s = %v, want the removed-frontend error naming --plain", raw, err)
		}
	}
}

func TestNormalizeTUIFrontend(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		bad  bool
	}{
		{"", "opentui", false},
		{"opentui", "opentui", false},
		{" OpenTUI ", "opentui", false},
		{"bubbletea", "", true},
		{"legacy", "", true},
		{"tea", "", true},
	}
	for _, tc := range cases {
		got, err := normalizeTUIFrontend(tc.raw)
		if tc.bad {
			if err == nil {
				t.Fatalf("normalizeTUIFrontend(%q) = %q, want error", tc.raw, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("normalizeTUIFrontend(%q) = %q, %v; want %q", tc.raw, got, err, tc.want)
		}
	}
}

// The Bubble Tea frontend is gone: its old selector must fail with a message
// that names both remaining frontends instead of silently starting something
// else, and an unknown value gets the same guidance.
func TestNormalizeTUIFrontendRemovedBubbleTeaNamesTheAlternatives(t *testing.T) {
	for _, raw := range []string{"bubbletea", "legacy", "tea", "BUBBLETEA"} {
		_, err := normalizeTUIFrontend(raw)
		if err == nil {
			t.Fatalf("normalizeTUIFrontend(%q) = nil error, want the removed-frontend error", raw)
		}
		msg := err.Error()
		if !strings.Contains(msg, "--plain") || !strings.Contains(msg, "opentui") || !strings.Contains(msg, "removed") {
			t.Fatalf("normalizeTUIFrontend(%q) error = %q, want it to mention the removal, opentui and --plain", raw, msg)
		}
	}
}

// --tui stays registered (restart/update handoffs from older installs pass
// --tui=opentui) as a deprecated no-op defaulting to the only frontend.
func TestTUIFlagStaysRegisteredAsDeprecatedNoOp(t *testing.T) {
	cmd := NewRootCmd()
	f := cmd.Flags().Lookup("tui")
	if f == nil {
		t.Fatal("--tui flag missing")
	}
	if f.DefValue != "opentui" {
		t.Fatalf("--tui default = %q, want opentui", f.DefValue)
	}
	if !strings.Contains(f.Usage, "deprecated") || !strings.Contains(f.Usage, "removed") {
		t.Fatalf("--tui usage must say deprecated/removed, got %q", f.Usage)
	}
	if !strings.Contains(f.Deprecated, "removed") || !strings.Contains(f.Deprecated, "--plain") {
		t.Fatalf("--tui must carry a deprecation message naming the removal and --plain, got %q", f.Deprecated)
	}
}
