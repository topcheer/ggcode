package main

import (
	"reflect"
	"testing"
)

func TestTUI2RestartArgsPreserveFrontendConfigResumeBypass(t *testing.T) {
	cases := []struct {
		name       string
		configPath string
		resumeID   string
		bypass     bool
		want       []string
	}{
		{
			name:       "full handoff",
			configPath: "/tmp/ggcode.yaml",
			resumeID:   "sess-1",
			bypass:     true,
			want:       []string{"--tui=opentui", "--config", "/tmp/ggcode.yaml", "--resume", "sess-1", "--bypass"},
		},
		{
			name:       "minimal update handoff",
			configPath: "",
			resumeID:   "",
			bypass:     false,
			want:       []string{"--tui=opentui"},
		},
		{
			name:       "workspace join",
			configPath: "/tmp/profile.yaml",
			resumeID:   "active-session",
			bypass:     false,
			want:       []string{"--tui=opentui", "--config", "/tmp/profile.yaml", "--resume", "active-session"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tui2RestartArgs(tc.configPath, tc.resumeID, tc.bypass)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("tui2RestartArgs(%q, %q, %v) = %v, want %v", tc.configPath, tc.resumeID, tc.bypass, got, tc.want)
			}
		})
	}
}
