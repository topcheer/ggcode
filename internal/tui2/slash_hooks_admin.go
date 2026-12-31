package tui2

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	hookspkg "github.com/topcheer/ggcode/internal/hooks"
)

// /hooks list | enable <n> | disable <n> | toggle <n> | inject <n> | edit <n>
// <command> | delete <n>: the editing surface the legacy TUI kept in its
// /hooks panel (internal/tui/hooks_panel.go, deleted in #6205: [a]dd,
// [d]elete, [e]dit, [Enter] toggled inject output). Enable/disable is new:
// a hook switched off here stays in the config with disabled: true and
// hooks.Dispatch skips it. Persistence follows the legacy saveHooksConfig
// (#4491): the config is saved FIRST and only then applied to the live
// agent, so a failed save leaves both sides unchanged.

// HookEditor reads and persists the hook configuration.
type HookEditor interface {
	Current() hookspkg.HookConfig
	Save(cfg hookspkg.HookConfig) error
}

// HookApplier is the live agent's hook switch (*agent.Agent satisfies it).
type HookApplier interface {
	GetHookConfig() hookspkg.HookConfig
	SetHookConfig(hookspkg.HookConfig)
}

// configHookEditor implements HookEditor over the user config and the live
// agent, in the legacy order.
type configHookEditor struct {
	cfg  *config.Config
	live HookApplier
}

// NewConfigHookEditor wires /hooks editing to the config file and the live
// agent; a nil config yields a nil HookEditor (the command reports it).
func NewConfigHookEditor(cfg *config.Config, live HookApplier) HookEditor {
	if cfg == nil {
		return nil
	}
	return configHookEditor{cfg: cfg, live: live}
}

func (e configHookEditor) Current() hookspkg.HookConfig {
	if e.live != nil {
		return e.live.GetHookConfig()
	}
	return e.cfg.Hooks
}

func (e configHookEditor) Save(cfg hookspkg.HookConfig) error {
	old := e.cfg.Hooks
	e.cfg.Hooks = cfg
	if err := e.cfg.Save(); err != nil {
		e.cfg.Hooks = old
		return err
	}
	if e.live != nil {
		e.live.SetHookConfig(cfg)
	}
	return nil
}

// hookAdminEvents is the enumeration order of /hooks list and of the panel's
// HookInfos (backend_agent.go); the two must stay aligned so an index shown
// by one is valid in the other.
var hookAdminEvents = []string{
	hookspkg.EventOnUserMessage, hookspkg.EventPreToolUse, hookspkg.EventPostToolUse,
	hookspkg.EventOnAgentStop, hookspkg.EventOnStreamStop, hookspkg.EventOnCompaction,
	hookspkg.EventPreCompact, hookspkg.EventOnSessionStart, hookspkg.EventOnSessionEnd,
}

type hookAdminEntry struct {
	Event string
	Hook  hookspkg.Hook
}

func hookAdminEntries(cfg hookspkg.HookConfig) []hookAdminEntry {
	var out []hookAdminEntry
	for _, event := range hookAdminEvents {
		for _, h := range hookAdminList(&cfg, event) {
			out = append(out, hookAdminEntry{Event: event, Hook: h})
		}
	}
	return out
}

func hookAdminList(cfg *hookspkg.HookConfig, event string) []hookspkg.Hook {
	switch event {
	case hookspkg.EventOnUserMessage:
		return cfg.OnUserMessage
	case hookspkg.EventPreToolUse:
		return cfg.PreToolUse
	case hookspkg.EventPostToolUse:
		return cfg.PostToolUse
	case hookspkg.EventOnAgentStop:
		return cfg.OnAgentStop
	case hookspkg.EventOnStreamStop:
		return cfg.OnStreamStop
	case hookspkg.EventOnCompaction:
		return cfg.OnCompaction
	case hookspkg.EventPreCompact:
		return cfg.PreCompact
	case hookspkg.EventOnSessionStart:
		return cfg.OnSessionStart
	case hookspkg.EventOnSessionEnd:
		return cfg.OnSessionEnd
	}
	return nil
}

func hookAdminSet(cfg *hookspkg.HookConfig, event string, list []hookspkg.Hook) {
	switch event {
	case hookspkg.EventOnUserMessage:
		cfg.OnUserMessage = list
	case hookspkg.EventPreToolUse:
		cfg.PreToolUse = list
	case hookspkg.EventPostToolUse:
		cfg.PostToolUse = list
	case hookspkg.EventOnAgentStop:
		cfg.OnAgentStop = list
	case hookspkg.EventOnStreamStop:
		cfg.OnStreamStop = list
	case hookspkg.EventOnCompaction:
		cfg.OnCompaction = list
	case hookspkg.EventPreCompact:
		cfg.PreCompact = list
	case hookspkg.EventOnSessionStart:
		cfg.OnSessionStart = list
	case hookspkg.EventOnSessionEnd:
		cfg.OnSessionEnd = list
	}
}

// hookAdminDetail is the hook's command, or its request for an http hook.
func hookAdminDetail(h hookspkg.Hook) string {
	if h.HasType() == hookspkg.HookTypeHTTP {
		return strings.TrimSpace(h.Method + " " + h.URL)
	}
	return h.Command
}

// handleHooksSlash runs the /hooks subcommands and reports whether arg named
// one of them; otherwise the hooks panel opens as before.
func (s *Shell) handleHooksSlash(arg string) bool {
	sub, rest := splitSlashSub(arg)
	switch sub {
	case "":
		return false
	case "list":
		s.listHooksAdmin()
	default:
		s.hooksAdminAction(sub, rest)
	}
	return true
}

// toggleHookFromPanel is the /hooks panel's Enable/Disable action. The panel
// enumerates HookInfos in the same event order as /hooks list, so its row
// index is the list index.
func (s *Shell) toggleHookFromPanel(n int) { s.hooksAdminAction("toggle", strconv.Itoa(n)) }

func (s *Shell) listHooksAdmin() {
	editor := s.opts.HookEditor
	if editor == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Hook editing is unavailable in this session.")}, true)
		return
	}
	entries := hookAdminEntries(editor.Current())
	if len(entries) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("No hooks configured.")}, true)
		return
	}
	var b strings.Builder
	b.WriteString(s.trf("Hooks (%d):", len(entries)))
	b.WriteString("\n")
	for i, e := range entries {
		line := fmt.Sprintf("  [%d] %s · %s · %s", i, e.Event, e.Hook.HasType(), hookAdminDetail(e.Hook))
		if e.Hook.Disabled {
			line += s.trUI(" (disabled)")
		}
		if e.Hook.InjectOutput {
			line += s.trUI(" [inject]")
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	b.WriteString(s.trUI("Switch with /hooks enable <n> or /hooks disable <n>; the choice persists in the config file."))
	s.appendEntry(&Entry{Kind: EntrySystem, Text: b.String()}, true)
}

// hookAdminAt resolves a /hooks list index to its event, position in that
// event's list and the hook itself.
func hookAdminAt(cfg hookspkg.HookConfig, idx int) (event string, pos int, h hookspkg.Hook, ok bool) {
	n := 0
	for _, ev := range hookAdminEvents {
		for i, hk := range hookAdminList(&cfg, ev) {
			if n == idx {
				return ev, i, hk, true
			}
			n++
		}
	}
	return "", 0, hookspkg.Hook{}, false
}

// withHookReplaced returns list with position pos replaced by h. The copy
// keeps the live config's backing arrays untouched, so a failed save leaves
// the agent exactly as it was (#4491).
func withHookReplaced(list []hookspkg.Hook, pos int, h hookspkg.Hook) []hookspkg.Hook {
	out := append([]hookspkg.Hook(nil), list...)
	out[pos] = h
	return out
}

func (s *Shell) hooksAdminAction(sub, rest string) {
	editor := s.opts.HookEditor
	if editor == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Hook editing is unavailable in this session.")}, true)
		return
	}
	idxText, tail := splitSlashSub(rest)
	idx, err := strconv.Atoi(idxText)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Usage: /hooks list | /hooks enable <n> | /hooks disable <n> | /hooks toggle <n> | /hooks edit <n> <command> | /hooks delete <n>")}, true)
		return
	}
	cfg := editor.Current()
	event, pos, h, ok := hookAdminAt(cfg, idx)
	if !ok {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("No hook %d; list with /hooks list", idx)}, true)
		return
	}
	label := fmt.Sprintf("%s · %s", event, hookAdminDetail(h))
	switch sub {
	case "delete", "rm":
		list := append([]hookspkg.Hook(nil), hookAdminList(&cfg, event)...)
		list = append(list[:pos], list[pos+1:]...)
		hookAdminSet(&cfg, event, list)
		s.saveHooksAdmin(editor, cfg, s.trf("Hook %d deleted (%s).", idx, label))
		return
	case "enable", "on", "disable", "off", "toggle", "inject", "edit":
	default:
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Usage: /hooks list | /hooks enable <n> | /hooks disable <n> | /hooks toggle <n> | /hooks edit <n> <command> | /hooks delete <n>")}, true)
		return
	}
	msg, ok := s.mutateHookAdmin(sub, hookAdminRef{idx: idx, label: label, event: event}, &h, tail)
	if !ok {
		return // the usage / validation row is already printed
	}
	hookAdminSet(&cfg, event, withHookReplaced(hookAdminList(&cfg, event), pos, h))
	s.saveHooksAdmin(editor, cfg, msg)
}

// hookAdminRef names the hook an edit acts on: its /hooks list index, the
// "event | command" label and the event it belongs to (validation context).
type hookAdminRef struct {
	idx   int
	label string
	event string
}

// validateHookAt runs hooks.ValidateHooks with h placed under its own event
// (the legacy form validated under on_user_message, which rejected a
// post_tool_use hook that carries inject_output).
func validateHookAt(event string, h hookspkg.Hook) []string {
	var cfg hookspkg.HookConfig
	hookAdminSet(&cfg, event, []hookspkg.Hook{h})
	return hookspkg.ValidateHooks(cfg)
}

// mutateHookAdmin applies one editing verb to h and returns the confirmation
// text; ok is false when the verb was rejected (printed as a row).
func (s *Shell) mutateHookAdmin(sub string, ref hookAdminRef, h *hookspkg.Hook, tail string) (msg string, ok bool) {
	idx, label := ref.idx, ref.label
	switch sub {
	case "enable", "on":
		h.Disabled = false
		return s.trf("Hook %d (%s) enabled.", idx, label), true
	case "disable", "off":
		h.Disabled = true
		return s.trf("Hook %d (%s) disabled.", idx, label), true
	case "toggle":
		h.Disabled = !h.Disabled
		if h.Disabled {
			return s.trf("Hook %d (%s) disabled.", idx, label), true
		}
		return s.trf("Hook %d (%s) enabled.", idx, label), true
	case "inject":
		// The legacy panel's [Enter]: flip inject_output.
		h.InjectOutput = !h.InjectOutput
		state := s.trUI("disabled")
		if h.InjectOutput {
			state = s.trUI("enabled")
		}
		return s.trf("Hook %d (%s) inject output %s.", idx, label, state), true
	case "edit":
		command := strings.TrimSpace(tail)
		if command == "" {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("/hooks edit needs the new command: /hooks edit <n> <command>")}, true)
			return "", false
		}
		if h.HasType() == hookspkg.HookTypeHTTP {
			s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Hook %d is an %s hook; /hooks edit replaces a command hook's command.", idx, hookspkg.HookTypeHTTP)}, true)
			return "", false
		}
		h.Command = command
		if verrs := validateHookAt(ref.event, *h); len(verrs) > 0 {
			s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Invalid hook: %s", strings.Join(verrs, "; "))}, true)
			return "", false
		}
		return s.trf("Hook %d command updated to: %s", idx, h.Command), true
	}
	return "", false
}

// saveHooksAdmin persists first (the editor's order) and refreshes the open
// hooks panel so the list shows the new state.
func (s *Shell) saveHooksAdmin(editor HookEditor, cfg hookspkg.HookConfig, msg string) {
	if err := editor.Save(cfg); err != nil {
		debug.Log("tui2", "/hooks: config save failed: %v", err)
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trf("Saving hooks failed: %v (the configuration is unchanged)", err)}, true)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: msg}, true)
	if s.hooksPanel != nil {
		s.hooksPanel.refresh(true)
	}
}
