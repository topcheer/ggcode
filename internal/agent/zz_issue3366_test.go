package agent

import (
	"strings"
	"testing"
	"time"
)

func TestIssue3366_FailedCallAbsentFromSidecarDoesNotSuppressRetry(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-3366"

	writeSidecar(t, sid, nil)
	g := newCrashReplayGuard()
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid); n != 0 {
		t.Fatalf("seeded = %d, want 0 (empty sidecar)", n)
	}
	if res := g.suppressCrashReplay("git_commit", `{"message":"build"}`); res != nil {
		t.Fatalf("retry after a failed call must not be suppressed, got: %s", res.Content)
	}
}

func TestIssue3366_RecordedSuccessfulCallStillSuppressed(t *testing.T) {
	withCrashSidecarDir(t)
	sid := "crash-3366-ok"
	writeSidecar(t, sid, []crashMutatingCall{
		{Name: "git_commit", Args: `{"message":"build"}`, At: time.Now().Add(-2 * time.Minute)},
	})
	g := newCrashReplayGuard()
	if n := SeedCrashDedup(&Agent{sessionID: sid, crashGuard: g}, sid); n != 1 {
		t.Fatalf("seeded = %d, want 1", n)
	}
	res := g.suppressCrashReplay("git_commit", `{"message":"build"}`)
	if res == nil || !strings.Contains(res.Content, "[crash-window dedup]") {
		t.Fatalf("successful call replay must stay suppressed, got: %v", res)
	}
}
