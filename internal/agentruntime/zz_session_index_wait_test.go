package agentruntime

import (
	"testing"
	"time"
)

// TestWaitForSessionIndexStartIsBounded pins the bound on the session-index
// hand-off wait (#6248 review item 1): a Start() that never returns must not
// block ReleaseForRebuild - the wait gives up after its timeout and the
// rebuild path goes on (the core is released, the manager stopped). The
// production bound is sessionIndexStartWait (2 s); the test passes its own
// short timeout so it runs in milliseconds.
func TestWaitForSessionIndexStartIsBounded(t *testing.T) {
	started := make(chan struct{}) // never closed: Start() hung on disk work
	const timeout = 20 * time.Millisecond
	t0 := time.Now()
	if waitForSessionIndexStart(started, timeout) {
		t.Fatalf("a hand-off that never comes must report false after %s", timeout)
	}
	if elapsed := time.Since(t0); elapsed > 2*time.Second {
		t.Fatalf("the bounded wait took %s, the rebuild path would be blocked", elapsed)
	}

	closed := make(chan struct{})
	close(closed)
	if !waitForSessionIndexStart(closed, timeout) {
		t.Fatal("a closed hand-off must report true")
	}
}
