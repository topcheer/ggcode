package agent

import (
	"testing"
)

func TestCrossFileImpactStateReset(t *testing.T) {
	s := newCrossFileImpactState()
	s.fired = true
	s.reset()
	if s.fired {
		t.Error("expected fired=false after reset")
	}
}

func TestConfigSyntaxJSON5Skipped(t *testing.T) {
	if w := configSyntaxCheck("config.json5", "{unquoted: single, trailing: [1,2,],}"); w != "" {
		t.Fatalf("legal JSON5 must be skipped, got %q", w)
	}
}
