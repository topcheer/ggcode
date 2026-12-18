package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/daemon"
	"github.com/topcheer/ggcode/internal/session"
)

// `ggcode daemon` (foreground, 'd' to detach) and `ggcode daemon -b` re-exec
// os.Args plus a fresh --resume=<id>. The parent's own --resume/--resume-picker/
// --new-session used to be inherited verbatim, so cobra's mutually-exclusive
// check rejected the child ("[resume resume-picker] were all set") and the
// daemon never came up although the UI said it had switched to background.
func TestDaemonDetachChildArgvPassesFlagValidation(t *testing.T) {
	cases := []struct {
		name       string
		parent     []string
		extra      []string
		wantResume string
	}{
		{
			name:       "TUI started with --resume-picker, detach with d",
			parent:     []string{"ggcode", "daemon", "--resume-picker"},
			extra:      []string{"--resume=s1", "--bypass"},
			wantResume: "s1",
		},
		{
			name:       "daemon -b --resume-picker",
			parent:     []string{"ggcode", "daemon", "-b", "--resume-picker"},
			extra:      []string{"--bypass=false", "--resume=picker"},
			wantResume: "picker",
		},
		{
			name:       "daemon --resume abc, detach with d",
			parent:     []string{"ggcode", "daemon", "--resume", "abc", "--full"},
			extra:      []string{"--resume=s1", "--full"},
			wantResume: "s1",
		},
		{
			name:       "daemon --new-session, detach with d",
			parent:     []string{"ggcode", "daemon", "--new-session"},
			extra:      []string{"--resume=s1"},
			wantResume: "s1",
		},
	}
	for _, c := range cases {
		cfgFile := ""
		cmd := newDaemonCmd(&cfgFile)
		childArgv := daemon.DaemonChildArgv(c.parent, c.extra...)

		if err := cmd.ParseFlags(childArgv[1:]); err != nil {
			t.Errorf("%s: child argv %q does not parse: %v", c.name, childArgv, err)
			continue
		}
		if err := cmd.ValidateFlagGroups(); err != nil {
			t.Errorf("%s: child argv %q is rejected by the daemon command: %v", c.name, childArgv, err)
			continue
		}
		if got, _ := cmd.Flags().GetString("resume"); got != c.wantResume {
			t.Errorf("%s: child resume = %q, want %q", c.name, got, c.wantResume)
		}
		if d, _ := cmd.Flags().GetBool("__daemonized"); !d {
			t.Errorf("%s: child argv %q lacks --__daemonized", c.name, childArgv)
		}
		if p, _ := cmd.Flags().GetBool("resume-picker"); p {
			t.Errorf("%s: child inherited --resume-picker from the parent: %q", c.name, childArgv)
		}
		if n, _ := cmd.Flags().GetBool("new-session"); n {
			t.Errorf("%s: child inherited --new-session from the parent: %q", c.name, childArgv)
		}
	}
}

// The daemon command itself must still reject the conflicting combination -
// this pins that the fix lives in the argv construction, not in a loosened
// validation.
func TestDaemonCmdStillRejectsResumeWithResumePicker(t *testing.T) {
	cfgFile := ""
	cmd := newDaemonCmd(&cfgFile)
	if err := cmd.ParseFlags([]string{"--resume=s1", "--resume-picker"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	err := cmd.ValidateFlagGroups()
	if err == nil || !strings.Contains(err.Error(), "were all set") {
		t.Fatalf("expected the mutually-exclusive check to reject resume+resume-picker, got %v", err)
	}
}

// Detaching with 'd' forks a child that resumes the session by ID while the
// parent is still winding down. The parent's exit-time empty-session sweep used
// to run regardless, deleting the very file the child loads: a session detached
// before its first user message made the background daemon die with
// "loading session <id>".
func TestDaemonExitKeepsSessionForDetachedChild(t *testing.T) {
	dir := t.TempDir()
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatalf("NewJSONLStore: %v", err)
	}
	ses := session.NewSession("zai", "default", "model")
	if err := store.Save(ses); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// The argv detachToBackground hands to the forked child.
	childArgv := daemon.DaemonChildArgv([]string{"ggcode", "daemon"}, "--resume="+ses.ID)
	cfgFile := ""
	cmd := newDaemonCmd(&cfgFile)
	if err := cmd.ParseFlags(childArgv[1:]); err != nil {
		t.Fatalf("child argv %q does not parse: %v", childArgv, err)
	}
	resumeID, _ := cmd.Flags().GetString("resume")

	finalizeDaemonSession(store, ses, true)
	if _, err := store.Load(resumeID); err != nil {
		t.Fatalf("the detached child resumes %q but the session file is gone: %v", resumeID, err)
	}

	// Without a child resuming it, the empty session is still swept.
	finalizeDaemonSession(store, ses, false)
	if _, err := os.Stat(filepath.Join(dir, ses.ID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("empty session file must be deleted when no child resumes it (stat err=%v)", err)
	}
}
