package main

import (
	"fmt"
	"os"

	"github.com/topcheer/ggcode/internal/daemon"
	"github.com/topcheer/ggcode/internal/safego"
	"golang.org/x/term"
)

func readKeyboard(ch chan<- byte) func() {
	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		return func() {}
	}

	safego.Go("daemon.keyboard.read", func() {
		defer close(ch)
		buf := make([]byte, 1)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 0 {
				return
			}
			ch <- buf[0]
		}
	})

	return func() {
		term.Restore(int(os.Stdin.Fd()), oldState)
	}
}

// daemonHandoff is the live daemon state a successor process must receive
// explicitly. 'd' forks a child that inherits os.Args and 'r' execs a fresh
// argv, and both copies used to drift from the runtime state: 'r' forced
// --follow on even after 'f' switched it off and never carried --etunnel, and
// 'd' inherited the --follow the parent happened to be started with.
type daemonHandoff struct {
	bypass   bool
	follow   bool
	tunnel   bool
	fullLoad bool
	etunnel  bool
}

// detachFlags are the extra flags the 'd' fork appends to the child argv.
// DaemonChildArgv strips --follow/--etunnel from the inherited argv, so the
// live values ride here instead.
func (h daemonHandoff) detachFlags() []string {
	var flags []string
	if h.bypass {
		flags = append(flags, "--bypass")
	}
	if h.follow {
		flags = append(flags, "--follow")
	}
	if h.tunnel {
		flags = append(flags, "--tunnel")
	}
	if h.etunnel {
		flags = append(flags, "--etunnel")
	}
	if h.fullLoad {
		flags = append(flags, "--full")
	}
	return flags
}

// restartArgv is the complete argv of the 'r' / WebUI restart exec. Nothing is
// inherited from os.Args here, so every runtime-toggled flag has to be named.
func (h daemonHandoff) restartArgv(cfgFile, sessionID string) []string {
	var args []string
	if cfgFile != "" {
		args = append(args, "--config", cfgFile)
	}
	args = append(args, "daemon")
	if h.follow {
		args = append(args, "--follow")
	}
	args = append(args, "--__daemonized")
	if sessionID != "" {
		args = append(args, "--resume", sessionID)
	}
	if h.bypass {
		args = append(args, "--bypass")
	}
	if h.tunnel {
		args = append(args, "--tunnel")
	}
	if h.etunnel {
		args = append(args, "--etunnel")
	}
	if h.fullLoad {
		args = append(args, "--full")
	}
	return args
}

func detachToBackground(lang daemon.Lang, cfgFile, workingDir, sessionID string, runtimeFlags []string) bool {

	if err := daemon.EnsureDaemonSlot(workingDir); err != nil {
		fmt.Fprintf(os.Stderr, "%s\r\n", daemon.Tr(lang, "daemon.bg_fail", err))
		return false
	}

	var extra []string
	if sessionID != "" {
		extra = append(extra, "--resume="+sessionID)
	}
	extra = append(extra, runtimeFlags...)
	pid, err := daemon.ForkIntoBackground(cfgFile, workingDir, sessionID, extra...)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\r\n", daemon.Tr(lang, "daemon.bg_fail", err))
		return false
	}
	fmt.Fprintf(os.Stderr, "%s\r\n", daemon.Tr(lang, "daemon.bg_ok", pid))
	return true
}
