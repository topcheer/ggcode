package tui2

import (
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
)

// /memory clear | /memory forget <key> | /memory restore <key> | /memory
// forgotten: the auto-memory correction surface, mirroring the legacy TUI's
// handleMemoryCommand (internal/tui/commands_slash_info.go, deleted in
// #6205). forget marks one entry in the store's user-forgotten sidecar (a
// soft delete the GC digests later), restore lifts that mark, forgotten lists
// the marked keys and clear empties the store. One deliberate difference: the
// legacy cleared immediately; here /memory clear asks for confirmation and
// /memory clear confirm performs it, because Clear() removes every memory
// file for good.

// MemoryAdmin is the auto-memory store behind the /memory subcommands; the
// runtime's *memory.AutoMemory satisfies it. nil keeps the subcommands on
// their "unavailable" reply (bare /memory still opens /instructions).
type MemoryAdmin interface {
	ForgetKey(key string) error
	RestoreKey(key string) error
	ListForgotten() []string
	Clear() error
}

// handleMemorySlash runs the /memory subcommands and reports whether arg
// named one of them; an empty or unknown argument falls through to the
// instructions panel, which shows the loaded memory context.
func (s *Shell) handleMemorySlash(arg string) bool {
	sub, rest := splitSlashSub(arg)
	switch sub {
	case "list":
		s.OpenInstructions()
		return true
	case "clear", "forget", "restore", "forgotten":
	default:
		return false
	}
	mem := s.opts.MemoryAdmin
	if mem == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Auto memory is not available in this session.")}, true)
		return true
	}
	switch sub {
	case "clear":
		s.clearAutoMemory(mem, rest)
	case "forget", "restore":
		s.toggleForgottenMemory(mem, sub, rest)
	case "forgotten":
		s.listForgottenMemory(mem)
	}
	return true
}

func (s *Shell) clearAutoMemory(mem MemoryAdmin, rest string) {
	if strings.EqualFold(strings.TrimSpace(rest), "confirm") {
		if err := mem.Clear(); err != nil {
			debug.Log("tui2", "/memory clear: %v", err)
			s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Clearing auto memory failed: %v", err)}, true)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("All auto memories cleared.")}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("/memory clear deletes every auto memory file for good. Re-run as /memory clear confirm.")}, true)
}

func (s *Shell) toggleForgottenMemory(mem MemoryAdmin, sub, rest string) {
	key := strings.TrimSpace(rest)
	if key == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Usage: /memory forget <key> | /memory restore <key> | /memory forgotten")}, true)
		return
	}
	if sub == "forget" {
		if err := mem.ForgetKey(key); err != nil {
			debug.Log("tui2", "/memory forget %s: %v", key, err)
			s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Forgetting memory failed: %v", err)}, true)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("Memory %q forgotten (restorable via /memory restore until next GC).", key)}, true)
		return
	}
	if err := mem.RestoreKey(key); err != nil {
		debug.Log("tui2", "/memory restore %s: %v", key, err)
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Restoring memory failed: %v", err)}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trf("Memory %q restored.", key)}, true)
}

func (s *Shell) listForgottenMemory(mem MemoryAdmin) {
	items := mem.ListForgotten()
	if len(items) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("No forgotten memories.")}, true)
		return
	}
	var b strings.Builder
	b.WriteString(s.trUI("Forgotten memories:"))
	b.WriteString("\n")
	for _, it := range items {
		b.WriteString("  " + it + "\n")
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: b.String()}, true)
}
