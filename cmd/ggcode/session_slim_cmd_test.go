package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// `ggcode session slim` is the manual twin of the post-resume automatic
// slimming: it must rewrite the named session, report the numbers, and refuse
// ambiguous invocations.
func TestSessionSlimCmdRewritesAndReports(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := session.NewDefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	// The append paths arm background work; join it before t.TempDir is
	// removed (a late index write otherwise fails the cleanup on Linux CI).
	t.Cleanup(func() { store.WaitMaintenance(10 * time.Second) })
	ses := &session.Session{ID: "slim-cmd-test", CreatedAt: time.Now(), UpdatedAt: time.Now(), Title: "cmd"}
	if err := store.Save(ses); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 600; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		msg := provider.Message{ID: fmt.Sprintf("c-%03d", i), Role: role, Content: []provider.ContentBlock{{Type: "text", Text: fmt.Sprintf("turn %d %s", i, strings.Repeat("padding-", 400))}}}
		if err := store.AppendMessageToDisk(ses, msg); err != nil {
			t.Fatal(err)
		}
	}
	summary := provider.Message{ID: "c-sum", Role: "system", Content: []provider.ContentBlock{{Type: "text", Text: "[Previous conversation summary] s"}}}
	if err := store.AppendMessageToDisk(ses, summary); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendCheckpointToDisk(ses, summary.ID, "c-599", 1); err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) (string, error) {
		var buf bytes.Buffer
		cmd := newSessionCmd()
		cmd.SetOut(&buf)
		cmd.SetErr(&buf)
		cmd.SetArgs(args)
		err := cmd.Execute()
		return buf.String(), err
	}

	out, err := run("slim", ses.ID)
	if err != nil {
		t.Fatalf("slim %s: %v (%s)", ses.ID, err, out)
	}
	if !strings.Contains(out, "moved 583 messages to history") {
		t.Fatalf("output = %q", out)
	}
	if out, err = run("slim", ses.ID); err != nil || !strings.Contains(out, "nothing to move") {
		t.Fatalf("second run = (%q, %v), want no-op", out, err)
	}
	if out, err = run("slim", ses.ID, "--all"); err == nil {
		t.Fatalf("id + --all accepted: %q", out)
	}
	if out, err = run("slim"); err == nil {
		t.Fatalf("no target accepted: %q", out)
	}
	if out, err = run("slim", "does-not-exist"); err == nil {
		t.Fatalf("unknown id accepted: %q", out)
	}
	// --all skips the freshly slimmed (now small) file.
	if out, err = run("slim", "--all"); err != nil || strings.Contains(out, ses.ID) {
		t.Fatalf("--all = (%q, %v), want the small file skipped", out, err)
	}
}
