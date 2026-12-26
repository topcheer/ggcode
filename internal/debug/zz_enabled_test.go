package debug

import "testing"

// setGate swaps the package's logging gate for a test and returns the
// restore func. The vars are only touched under mu; the probes run unlocked
// because Enabled/CategoryForTag take mu themselves.
func setGate(on bool, filter map[string]bool) (restore func()) {
	mu.Lock()
	savedEnabled, savedFilter := enabled, tagFilter
	enabled, tagFilter = on, filter
	mu.Unlock()
	return func() {
		mu.Lock()
		enabled, tagFilter = savedEnabled, savedFilter
		mu.Unlock()
	}
}

// Enabled is the guard callers use to skip building a log line that Log
// would drop: off -> false for every tag; on without a filter -> true for a
// registered tag; on with GGCODE_DEBUG=<other> -> false for a tag outside
// the filter; an unregistered tag ("" category) is never enabled, which is
// exactly how Log drops it (#6332 review: the session tag was unregistered).
func TestEnabledMirrorsLogGate(t *testing.T) {
	restore := setGate(false, nil)
	defer restore()
	if Enabled("session") || Enabled("no-such-tag") {
		t.Fatal("logging off: Enabled must be false for every tag")
	}

	restore()
	restore = setGate(true, nil)
	if !Enabled("session") {
		t.Fatal("no filter: a registered tag must be enabled")
	}
	if Enabled("no-such-tag") {
		t.Fatal("no filter: an unregistered tag must not be enabled (Log drops it)")
	}

	restore()
	restore = setGate(true, map[string]bool{"cron": true})
	if Enabled("session") {
		t.Fatal("filter selects another category: session must not be enabled")
	}
	if !Enabled("cron") {
		t.Fatal("filter selects cron: the cron tag must be enabled")
	}
	if CategoryForTag("no-such-tag") != "" {
		t.Fatal("CategoryForTag must return an empty category for an unregistered tag")
	}
	if CategoryForTag("session") != "session" {
		t.Fatalf(`CategoryForTag("session") = %q, want "session"`, CategoryForTag("session"))
	}
}
