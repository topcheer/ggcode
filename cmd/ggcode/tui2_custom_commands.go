package main

// Project slash commands (.ggcode/commands/*.md) in the opentui frontend: the
// legacy TUI dispatched them from the commands manager, offered them in
// completion and hot-reloaded the manager every 2 seconds; tui2 answered
// "Unknown command" (tui2-retirement audit F1, S1#86, S2#76, S2#108, S6#65).

import (
	"fmt"
	"sort"
	"strings"
	"time"

	commandspkg "github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tui2"
)

// tui2CustomCommands adapts the commands manager to the shell's catalog. The
// list is computed per call so the reload loop below is reflected live.
type tui2CustomCommands struct {
	mgr        *commandspkg.Manager
	workingDir func() string
}

func newTUI2CustomCommands(mgr *commandspkg.Manager, workingDir func() string) *tui2CustomCommands {
	return &tui2CustomCommands{mgr: mgr, workingDir: workingDir}
}

func (c *tui2CustomCommands) CustomCommands() []tui2.CustomCommandInfo {
	if c == nil || c.mgr == nil {
		return nil
	}
	user := c.mgr.UserSlashCommands()
	out := make([]tui2.CustomCommandInfo, 0, len(user))
	for name, cmd := range user {
		if cmd == nil || name == "" {
			continue
		}
		out = append(out, tui2.CustomCommandInfo{Name: name, Description: cmd.Description, ArgumentHint: cmd.ArgumentHint})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (c *tui2CustomCommands) ExpandCustomCommand(name, args string) (string, error) {
	if c == nil || c.mgr == nil {
		return "", tui2.ErrUnknownCustomCommand
	}
	cmd, ok := c.mgr.Get(name)
	if !ok || cmd == nil || cmd.LoadedFrom != commandspkg.LoadedFromCommands {
		return "", tui2.ErrUnknownCustomCommand
	}
	if !cmd.UserInvocable {
		return "", fmt.Errorf("%s is agent-only and cannot be run from the composer", cmd.SlashName())
	}
	c.mgr.RecordUsage(name)
	dir := c.workingDir()
	return strings.TrimSpace(cmd.Expand(map[string]string{"DIR": dir, "ARGS": strings.TrimSpace(args)})), nil
}

// startTUI2CommandReload hot-reloads the commands manager (the legacy TUI's
// 2-second loop) and refreshes the system prompt when the set changed, so a
// command or skill file added while tui2 runs is usable without a restart.
// The returned func stops the loop.
func startTUI2CommandReload(mgr *commandspkg.Manager, refresh func()) func() {
	if mgr == nil {
		return func() {}
	}
	stop := make(chan struct{})
	safego.Go("tui2.commandReload", func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if mgr.Reload() {
					debug.Log("tui2", "commands changed on disk; reloaded")
					if refresh != nil {
						refresh()
					}
				}
			case <-stop:
				return
			}
		}
	})
	return func() { close(stop) }
}
