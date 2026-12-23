package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/tui2"
)

// Production-path pin for `watch:` triggers (S6#37). runOpenTUI builds the
// session scheduler with a nil enqueue - cron.NewScheduler parks what it emits
// until an enqueue is installed (before #6229's second commit it substituted a
// no-op and dropped it) - and startOpenTUIWatchTriggers binds the poller to
// scheduler.Emit, so until installOpenTUICronEnqueue gives Emit a real enqueue
// the trigger never delivers its prompt. The test rebuilds exactly that wiring: the
// production constructor, the helper runOpenTUI installs, a real shell, and
// the trigger bound to scheduler.Emit. (tui2_watch_test.go injects its own
// closure into the constructor, which is why it alone could not see this.)
func TestOpenTUIWatchTriggerReachesTheShellThroughTheProductionScheduler(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the session scheduler reads its job store from $HOME
	dir := t.TempDir()
	file := filepath.Join(dir, "watched.txt")
	if err := os.WriteFile(file, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := make(chan string, 8)
	firing := make(chan string, 8)
	n, _ := newTestNotifier(&notifyRecorder{}, newLiveConfig("off", 0), time.Hour)
	sh := newNotifyShell(t, &notifyTestBackend{runFn: func(_ context.Context, prompt string, _ tui2.TurnRequest) error {
		got <- prompt
		return nil
	}}, n, func(o *tui2.Options) {
		o.OnCronFiring = func(text string) { firing <- text }
	})

	// Exactly tui2_open.go's construction (nil enqueue), then the helper.
	cronScheduler := agentruntime.NewSessionCronScheduler("", dir, nil)
	t.Cleanup(cronScheduler.Shutdown)
	installOpenTUICronEnqueue(sh, cronScheduler)

	// Exactly startOpenTUIWatchTriggers' binding: the trigger emits through
	// scheduler.Emit with its queue_if_busy flag.
	trig := agentruntime.NewFileWatchTrigger([]config.WatchTriggerConfig{{
		Globs:       []string{"watched.txt"},
		Prompt:      "watched: {files}",
		QueueIfBusy: true,
	}}, dir, cronScheduler.Emit)
	trig.Start()
	t.Cleanup(trig.Stop)

	// The poller primes its baseline on its first poll and fires once a
	// change has settled over two polls (2 s each). Re-touch the file until
	// the prompt arrives so the test does not depend on whether the first
	// poll ran before or after the first write.
	var prompt string
	deadline := time.Now().Add(8 * time.Second)
	for i := 2; prompt == ""; i++ {
		if time.Now().After(deadline) {
			t.Fatal("the watch trigger's prompt never reached the shell through scheduler.Emit")
		}
		if err := os.WriteFile(file, []byte(fmt.Sprintf("v%d-longer", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		select {
		case prompt = <-got:
		case <-time.After(500 * time.Millisecond):
		}
	}
	if !strings.Contains(prompt, "watched:") || !strings.Contains(prompt, file) {
		t.Fatalf("prompt missing the trigger text or the changed file: %q", prompt)
	}
	// Like a cron firing: the turn starts with the "[cron] firing" system row.
	select {
	case text := <-firing:
		if !strings.HasPrefix(text, "[cron] firing") {
			t.Fatalf("the watch-trigger turn must start like a cron firing, got %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no \"[cron] firing\" system row for the watch-trigger turn")
	}
	waitForTUI2Idle(t, sh)
	// Exactly one prompt for the one change: a double delivery (an enqueue
	// calling SubmitCron twice, a flush replaying a parked emission) would
	// land here - nothing else can fire within the trigger's 10 s cooldown.
	select {
	case p := <-got:
		t.Fatalf("the watch trigger was delivered more than once, second prompt %q", p)
	case <-time.After(200 * time.Millisecond):
	}
}

// The helper keeps the meta path (tui2 U2): a job the scheduler fires itself
// still reaches the shell through SubmitCronJob with its CronTurnInfo - here
// a one-shot that finishes while the user is away files a cron_result item
// named after the job - so installing the plain enqueue next to it did not
// regress the inbox metadata (S6#37).
func TestOpenTUICronEnqueueKeepsTheJobMetaAfterTheHelper(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	got := make(chan string, 8)
	firing := make(chan string, 8)
	n, _ := newTestNotifier(&notifyRecorder{}, newLiveConfig("off", 0), time.Hour)
	sh := newNotifyShell(t, &notifyTestBackend{runFn: func(_ context.Context, prompt string, _ tui2.TurnRequest) error {
		got <- prompt
		return nil
	}}, n, func(o *tui2.Options) {
		o.InboxAwayAfter = time.Nanosecond
		o.OnCronFiring = func(text string) { firing <- text }
	})

	cronScheduler := agentruntime.NewSessionCronScheduler("", t.TempDir(), nil)
	t.Cleanup(cronScheduler.Shutdown)
	installOpenTUICronEnqueue(sh, cronScheduler)

	job, err := cronScheduler.CreateOneShotAt(time.Now().Add(100*time.Millisecond), "re-check CI", false)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-got:
		if !strings.Contains(p, "re-check CI") {
			t.Fatalf("backend prompt = %q, want the job's prompt", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the scheduler-fired job never reached the shell")
	}
	select {
	case text := <-firing:
		if !strings.HasPrefix(text, "[cron] firing") {
			t.Fatalf("a scheduler-fired job must start like a cron firing, got %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no \"[cron] firing\" system row for the scheduler-fired job")
	}
	waitForTUI2Inbox(t, sh, 1)
	items, _ := inboxState(sh)
	if len(items) != 1 || items[0].Kind != tui2.InboxCronResult || items[0].Title != "Cron job "+job.ID+" finished" {
		t.Fatalf("one-shot items = %+v, want the cron_result item named after job %s", items, job.ID)
	}
}

// Production-path pin for the second half of #6229: a durable one-shot that
// fell due while ggcode was not running must reach the resumed TUI. runOpenTUI
// resumes through NewSessionCronScheduler(resumeID, workingDir, nil) - the
// Load inside runs on the session's store before the shell exists - and
// installOpenTUICronEnqueue runs only once the shell is up. The scheduler used
// to hand that one-shot to the no-op it substituted for the nil enqueue, so the
// reminder was lost; it now parks the emission until the helper installs the
// enqueue, and the prompt then arrives exactly once, through SubmitCronJob
// with its job id (the finished one-shot files a cron_result item named after
// it, asserted like TestOpenTUICronEnqueueKeepsTheJobMetaAfterTheHelper).
func TestOpenTUILoadExpiredOneShotReachesTheShell(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the session scheduler reads its job store from $HOME
	// A resumed session: with an empty session id there is no session store and
	// the construction-time Load reads nothing (rebindOpenTUICron binds one
	// later, after the enqueue is installed).
	const sessionID = "resume-expired-oneshot"
	storePath, _ := agentruntime.CronStorePaths(sessionID)
	past := time.Now().Add(-time.Minute).Format(time.RFC3339)
	// The store's on-disk shape (internal/cron's sessionStore): a durable
	// one-shot whose next_fire passed while ggcode was down.
	body, err := json.Marshal(map[string]any{"jobs": []map[string]any{{
		"id": "cron-4-expired", "prompt": "re-check CI", "recurring": false, "queue_if_busy": true,
		"persist": true, "next_fire": past, "created_at": past,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(storePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(storePath, body, 0o644); err != nil {
		t.Fatal(err)
	}

	got := make(chan string, 8)
	firing := make(chan string, 8)
	n, _ := newTestNotifier(&notifyRecorder{}, newLiveConfig("off", 0), time.Hour)
	sh := newNotifyShell(t, &notifyTestBackend{runFn: func(_ context.Context, prompt string, _ tui2.TurnRequest) error {
		got <- prompt
		return nil
	}}, n, func(o *tui2.Options) {
		o.InboxAwayAfter = time.Nanosecond
		o.OnCronFiring = func(text string) { firing <- text }
	})

	// Exactly tui2_open.go's construction for a resumed session (nil enqueue;
	// NewSessionCronScheduler runs Load inside): nothing reaches the shell yet.
	cronScheduler := agentruntime.NewSessionCronScheduler(sessionID, t.TempDir(), nil)
	t.Cleanup(cronScheduler.Shutdown)
	select {
	case p := <-got:
		t.Fatalf("nothing may reach the shell before the enqueue is installed, got %q", p)
	case <-time.After(200 * time.Millisecond):
	}

	// Then the helper runOpenTUI installs once the shell exists.
	installOpenTUICronEnqueue(sh, cronScheduler)

	select {
	case p := <-got:
		if !strings.Contains(p, "re-check CI") {
			t.Fatalf("backend prompt = %q, want the one-shot's prompt", p)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the one-shot that fell due while ggcode was down never reached the shell")
	}
	select {
	case text := <-firing:
		if !strings.HasPrefix(text, "[cron] firing") {
			t.Fatalf("the resumed one-shot must start like a cron firing, got %q", text)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no \"[cron] firing\" system row for the resumed one-shot")
	}
	// The job id travelled with the prompt: the finished one-shot files a
	// cron_result item named after it.
	waitForTUI2Inbox(t, sh, 1)
	items, _ := inboxState(sh)
	if len(items) != 1 || items[0].Kind != tui2.InboxCronResult || items[0].Title != "Cron job cron-4-expired finished" {
		t.Fatalf("one-shot items = %+v, want the cron_result item named after the job", items)
	}
	// And exactly once: a double flush of the parked emission would be the
	// obvious bug in the pending/flush design - no second prompt, no second
	// cron_result item.
	select {
	case p := <-got:
		t.Fatalf("the one-shot was delivered a second time: %q", p)
	case <-time.After(200 * time.Millisecond):
	}
	waitForTUI2Idle(t, sh)
	if items, _ := inboxState(sh); len(items) != 1 {
		t.Fatalf("one-shot items = %+v, want exactly the one cron_result item", items)
	}
}

// Source pin (the tui2_runtime_status_test.go style): the installation must
// live in runOpenTUI itself, where the shell exists. A helper called from
// anywhere else - or nowhere - leaves Emit as the construction-time no-op and
// `watch:` triggers dead again.
func TestOpenTUIInstallsTheCronEnqueueInRunOpenTUI(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	run := strings.Index(string(src), "func runOpenTUI(")
	if run < 0 {
		t.Fatal("runOpenTUI not found in tui2_open.go")
	}
	body := string(src[run:])
	if end := strings.Index(body, "\nfunc "); end > 0 {
		body = body[:end]
	}
	if !strings.Contains(body, "installOpenTUICronEnqueue(sh, cronScheduler)") {
		t.Fatal("runOpenTUI must install the session scheduler's enqueue via installOpenTUICronEnqueue(sh, cronScheduler)")
	}
}
