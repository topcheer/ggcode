package main

import "testing"

func TestNormalizeTUIFrontend(t *testing.T) {
	cases := []struct {
		raw  string
		want string
		bad  bool
	}{
		{"", "opentui", false},
		{"opentui", "opentui", false},
		{" OpenTUI ", "opentui", false},
		{"bubbletea", "bubbletea", false},
		{"legacy", "bubbletea", false},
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

func TestTUIFlagDefaultsToOpenTUI(t *testing.T) {
	cmd := NewRootCmd()
	f := cmd.Flags().Lookup("tui")
	if f == nil {
		t.Fatal("--tui flag missing")
	}
	if f.DefValue != "opentui" {
		t.Fatalf("--tui default = %q, want opentui", f.DefValue)
	}
}
