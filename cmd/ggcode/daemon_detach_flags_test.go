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

// parseDaemonChild feeds an argv to the daemon command the way the forked child
// does and returns the parsed follow/etunnel state.
func parseDaemonChild(t *testing.T, name string, argv []string) (follow, etunnel bool) {
	t.Helper()
	cfgFile := ""
	cmd := newDaemonCmd(&cfgFile)
	// Skip a leading `--config <file>` (a root flag) and the command word.
	for len(argv) > 0 && (argv[0] == "--config" || argv[0] == "daemon") {
		if argv[0] == "--config" {
			argv = argv[1:]
		}
		argv = argv[1:]
	}
	if err := cmd.ParseFlags(argv); err != nil {
		t.Fatalf("%s: child argv %q does not parse: %v", name, argv, err)
	}
	if err := cmd.ValidateFlagGroups(); err != nil {
		t.Fatalf("%s: child argv %q is rejected by the daemon command: %v", name, argv, err)
	}
	follow, _ = cmd.Flags().GetBool("follow")
	etunnel, _ = cmd.Flags().GetBool("etunnel")
	return follow, etunnel
}

// 'd' forks a child that inherits os.Args. Follow is toggled with 'f' after
// startup, so the inherited --follow was stale in both directions: a follow
// switched on was lost on detach, one switched off came back. --etunnel is
// handed over explicitly as well, and `daemon -b` names it too.
func TestDaemonDetachPassesRuntimeFollowAndEtunnel(t *testing.T) {
	cases := []struct {
		name        string
		parent      []string
		handoff     daemonHandoff
		background  bool
		wantFollow  bool
		wantEtunnel bool
	}{
		{
			name:       "f switched follow on after a plain start, detach with d",
			parent:     []string{"ggcode", "daemon"},
			handoff:    daemonHandoff{follow: true},
			wantFollow: true,
		},
		{
			name:    "f switched follow off after a --follow start, detach with d",
			parent:  []string{"ggcode", "daemon", "--follow"},
			handoff: daemonHandoff{},
		},
		{
			name:        "--etunnel daemon detached with d keeps the tunnel",
			parent:      []string{"ggcode", "daemon", "--etunnel", "--follow"},
			handoff:     daemonHandoff{etunnel: true},
			wantEtunnel: true,
		},
		{
			name:        "full runtime state detached with d",
			parent:      []string{"ggcode", "daemon", "--follow", "--etunnel"},
			handoff:     daemonHandoff{bypass: true, follow: true, tunnel: true, fullLoad: true, etunnel: true},
			wantFollow:  true,
			wantEtunnel: true,
		},
		{
			name:        "daemon -b --etunnel",
			parent:      []string{"ggcode", "daemon", "-b", "--etunnel"},
			background:  true,
			wantEtunnel: true,
		},
	}
	for _, c := range cases {
		var extra []string
		if c.background {
			extra = backgroundExtraArgs(false, "s1", false, false, true)
		} else {
			extra = append(c.handoff.detachFlags(), "--resume=s1")
		}
		argv := daemon.DaemonChildArgv(c.parent, extra...)
		follow, etunnel := parseDaemonChild(t, c.name, argv)
		if follow != c.wantFollow {
			t.Errorf("%s: child follow = %v, want %v (argv %q)", c.name, follow, c.wantFollow, argv)
		}
		if etunnel != c.wantEtunnel {
			t.Errorf("%s: child etunnel = %v, want %v (argv %q)", c.name, etunnel, c.wantEtunnel, argv)
		}
		for _, a := range argv {
			if a == "--follow" && !c.wantFollow {
				t.Errorf("%s: stale --follow leaked into the child argv %q", c.name, argv)
			}
		}
	}
}

// 'r' execs an argv rebuilt from scratch. It used to force --follow on and
// never carry --etunnel, so a daemon restarted after 'f' switched follow off
// came back with it on, and one started with --etunnel lost the tunnel.
func TestDaemonRestartArgvCarriesRuntimeState(t *testing.T) {
	cases := []struct {
		name        string
		handoff     daemonHandoff
		cfg         string
		want        string
		wantFollow  bool
		wantEtunnel bool
	}{
		{
			name:        "follow switched off with f, etunnel on",
			handoff:     daemonHandoff{etunnel: true},
			cfg:         "/x/y.yaml",
			want:        "--config /x/y.yaml daemon --__daemonized --resume s1 --etunnel",
			wantEtunnel: true,
		},
		{
			name:        "follow on and every other flag",
			handoff:     daemonHandoff{bypass: true, follow: true, tunnel: true, fullLoad: true, etunnel: true},
			want:        "daemon --follow --__daemonized --resume s1 --bypass --tunnel --etunnel --full",
			wantFollow:  true,
			wantEtunnel: true,
		},
	}
	for _, c := range cases {
		argv := c.handoff.restartArgv(c.cfg, "s1")
		if got := strings.Join(argv, " "); got != c.want {
			t.Errorf("%s: restart argv = %q, want %q", c.name, got, c.want)
			continue
		}
		follow, etunnel := parseDaemonChild(t, c.name, argv)
		if follow != c.wantFollow || etunnel != c.wantEtunnel {
			t.Errorf("%s: restarted follow/etunnel = %v/%v, want %v/%v", c.name, follow, etunnel, c.wantFollow, c.wantEtunnel)
		}
		if !strings.Contains(c.want, "--__daemonized") {
			t.Errorf("%s: restart argv lacks --__daemonized: %q", c.name, c.want)
		}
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
