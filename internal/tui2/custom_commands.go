package tui2

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// CustomCommandInfo is a user-defined slash command (.ggcode/commands/*.md)
// exposed to completion.
type CustomCommandInfo struct {
	Name         string
	Description  string
	ArgumentHint string
}

// CustomCommandCatalog is implemented by the host over the commands manager so
// /name runs the project's command template instead of answering "Unknown
// command" (tui2-retirement audit F1, S1#86, S2#76, S2#108, S6#65). The list is
// read on every use so a hot-reloaded manager is reflected without a restart.
type CustomCommandCatalog interface {
	// CustomCommands lists the user-invocable commands.
	CustomCommands() []CustomCommandInfo
	// ExpandCustomCommand records the use and expands the template with
	// $DIR/$ARGS. ErrUnknownCustomCommand makes the shell fall through to its
	// "Unknown command" reply; any other error is shown to the user.
	ExpandCustomCommand(name, args string) (prompt string, err error)
}

// ErrUnknownCustomCommand is the catalog's "not one of mine" answer: the
// shell then falls through to its "Unknown command" reply.
var ErrUnknownCustomCommand = errors.New("unknown custom command")

// dispatchCustomCommand runs a project command; it reports whether the name
// belonged to one.
func (s *Shell) dispatchCustomCommand(cmd, arg string) bool {
	cat := s.opts.CustomCommands
	if cat == nil {
		return false
	}
	name := strings.TrimPrefix(cmd, "/")
	prompt, err := cat.ExpandCustomCommand(name, arg)
	if errors.Is(err, ErrUnknownCustomCommand) {
		return false
	}
	if err != nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: err.Error()}, true)
		s.SetStatus("Command not run")
		return true
	}
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return true
	}
	// The template's words, not the user's own: show the slash command in the
	// transcript and keep the expanded prompt out of the refusal ledger (same
	// as /init).
	s.appendEntry(&Entry{Kind: EntryUser, Text: strings.TrimSpace(cmd + " " + arg)}, true)
	if inhibitor, ok := s.backend.(RefusalInhibitor); ok {
		inhibitor.InhibitNextRefusalRuleWrite()
	}
	s.recordHistory(strings.TrimSpace(cmd + " " + arg))
	s.SetStatus("Running " + cmd)
	s.startTurn(prompt, nil)
	return true
}

// customCommandMatches returns the custom commands whose name starts with the
// lowercase prefix (without the slash), sorted by name.
func (s *Shell) customCommandMatches(prefix string) []slashCommandSpec {
	cat := s.opts.CustomCommands
	if cat == nil {
		return nil
	}
	var out []slashCommandSpec
	for _, c := range cat.CustomCommands() {
		name := strings.ToLower(strings.TrimPrefix(c.Name, "/"))
		if name == "" || !strings.HasPrefix(name, prefix) {
			continue
		}
		out = append(out, slashCommandSpec{name: "/" + strings.TrimPrefix(c.Name, "/"), desc: customCommandDesc(c)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func customCommandDesc(c CustomCommandInfo) string {
	desc := strings.TrimSpace(c.Description)
	if hint := strings.TrimSpace(c.ArgumentHint); hint != "" {
		if desc == "" {
			desc = fmt.Sprintf("Project command \u00b7 %s", hint)
		} else {
			desc = fmt.Sprintf("%s \u00b7 %s", desc, hint)
		}
	}
	if desc == "" {
		desc = "Project command"
	}
	return desc
}
