package agent

import (
	"os"
	"path/filepath"
	"testing"
)

// Only the manual override store is left: a suppress written by the user is
// honoured by the guidance budget, a reset removes it, and nothing is ever
// written on its own (the auto-tuner is gone).
func TestHarnessOverrideManualSuppressAndReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "harness-overrides.json")
	oldFn, oldOverrides := harnessPathFn, harnessOverrides
	harnessPathFn = func() string { return path }
	harnessOverrides = nil
	t.Cleanup(func() { harnessPathFn, harnessOverrides = oldFn, oldOverrides })

	allow := ApplyOverridesToAllow(func(string) bool { return true })
	if !allow("## Detector A") {
		t.Fatal("without an override the tag must be allowed")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("no override file may be written before a manual action, stat err=%v", err)
	}

	if err := SetHarnessSuppressed("## Detector A"); err != nil {
		t.Fatalf("SetHarnessSuppressed: %v", err)
	}
	if allow("## Detector A") {
		t.Fatal("suppressed tag must be refused by the budget gate")
	}
	if !harnessOverrideSuppresses("## Detector A") {
		t.Fatal("harnessOverrideSuppresses must see the manual override")
	}
	if !allow("## Detector B") {
		t.Fatal("other tags must stay allowed")
	}

	// A fresh process (empty in-memory state) must see the stored override.
	harnessOverrides = nil
	if allow("## Detector A") {
		t.Fatal("stored override must be loaded from disk")
	}

	cleared, err := ClearHarnessOverride("## Detector A")
	if err != nil || !cleared {
		t.Fatalf("ClearHarnessOverride = %v, %v; want true, nil", cleared, err)
	}
	if !allow("## Detector A") {
		t.Fatal("reset tag must be allowed again")
	}
	cleared, err = ClearHarnessOverride("## Detector A")
	if err != nil || cleared {
		t.Fatalf("second reset = %v, %v; want false, nil", cleared, err)
	}
}
