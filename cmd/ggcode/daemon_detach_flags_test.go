package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/daemon"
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
