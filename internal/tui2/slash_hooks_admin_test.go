package tui2

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	hookspkg "github.com/topcheer/ggcode/internal/hooks"
)

// fakeHookApplier is the live agent's hook switch: it records what the
// editor applied after a successful save.
type fakeHookApplier struct {
	cfg  hookspkg.HookConfig
	sets int
}

func (a *fakeHookApplier) GetHookConfig() hookspkg.HookConfig { return a.cfg }
func (a *fakeHookApplier) SetHookConfig(cfg hookspkg.HookConfig) {
	a.cfg = cfg
	a.sets++
}

// newHookAdminFixture builds a real config file holding three hooks - a
// command hook, an inject_output post_tool_use hook and an http hook - plus
// the recording applier and the editor over both. FirstRun skips vendor
// validation so a hooks-only config saves.
func newHookAdminFixture(t *testing.T) (*config.Config, *fakeHookApplier, HookEditor) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{FilePath: filepath.Join(t.TempDir(), "ggcode.yaml"), FirstRun: true}
	cfg.Hooks = hookspkg.HookConfig{
		PreToolUse:  []hookspkg.Hook{{Match: "*", Command: "echo hi"}},
		PostToolUse: []hookspkg.Hook{{Match: "write_file", Command: "notify", InjectOutput: true}},
		OnAgentStop: []hookspkg.Hook{{Match: "*", Type: hookspkg.HookTypeHTTP, Method: "POST", URL: "https://example.test/hook"}},
	}
	applier := &fakeHookApplier{cfg: cfg.Hooks}
	return cfg, applier, NewConfigHookEditor(cfg, applier)
}

func readHookYAML(t *testing.T, cfg *config.Config) string {
	t.Helper()
	raw, err := os.ReadFile(cfg.FilePath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	return string(raw)
}

func TestHooksSlashListsEditsAndPersists(t *testing.T) {
	cfg, applier, editor := newHookAdminFixture(t)
	sh, app := newAdminShell(t, func(o *Options) { o.HookEditor = editor })

	if got := slashReply(t, app, sh, "/hooks list"); !strings.Contains(got, "Hooks (3):") ||
		!strings.Contains(got, "[0] pre_tool_use · command · echo hi") ||
		!strings.Contains(got, "[1] post_tool_use · command · notify [inject]") ||
		!strings.Contains(got, "[2] on_agent_stop · http · POST https://example.test/hook") {
		t.Fatalf("/hooks list = %q", got)
	}

	// disable: the hook stays in the config with disabled: true, the file is
	// written first and the live agent gets the new config second.
	if got := slashReply(t, app, sh, "/hooks disable 0"); !strings.Contains(got, "Hook 0 (pre_tool_use · echo hi) disabled.") {
		t.Fatalf("disable reply = %q", got)
	}
	if !strings.Contains(readHookYAML(t, cfg), "disabled: true") {
		t.Fatalf("config after disable:\n%s", readHookYAML(t, cfg))
	}
	if applier.sets != 1 || !applier.cfg.PreToolUse[0].Disabled {
		t.Fatalf("live agent after disable: sets=%d cfg=%+v", applier.sets, applier.cfg.PreToolUse)
	}
	if got := slashReply(t, app, sh, "/hooks list"); !strings.Contains(got, "echo hi (disabled)") {
		t.Fatalf("list should mark the disabled hook: %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks toggle 0"); !strings.Contains(got, "Hook 0 (pre_tool_use · echo hi) enabled.") {
		t.Fatalf("toggle reply = %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks off 2"); !strings.Contains(got, "Hook 2 (on_agent_stop · POST https://example.test/hook) disabled.") {
		t.Fatalf("off alias = %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks on 2"); !strings.Contains(got, "Hook 2 (on_agent_stop · POST https://example.test/hook) enabled.") {
		t.Fatalf("on alias = %q", got)
	}

	// The legacy [Enter]: inject_output flips.
	if got := slashReply(t, app, sh, "/hooks inject 1"); !strings.Contains(got, "Hook 1 (post_tool_use · notify) inject output disabled.") {
		t.Fatalf("inject reply = %q", got)
	}
	if applier.cfg.PostToolUse[0].InjectOutput {
		t.Fatal("inject_output still set after toggle")
	}
	// A post_tool_use hook that carries inject_output edits fine: validation
	// runs under the hook's own event (the legacy form validated under
	// on_user_message and rejected this).
	if got := slashReply(t, app, sh, "/hooks inject 1"); !strings.Contains(got, "inject output enabled.") {
		t.Fatalf("inject reply = %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks edit 1 notify-slack --webhook x"); !strings.Contains(got, "Hook 1 command updated to: notify-slack --webhook x") {
		t.Fatalf("edit reply = %q", got)
	}
	if cfg.Hooks.PostToolUse[0].Command != "notify-slack --webhook x" || applier.cfg.PostToolUse[0].Command != "notify-slack --webhook x" {
		t.Fatalf("edit did not reach config (%q) and agent (%q)", cfg.Hooks.PostToolUse[0].Command, applier.cfg.PostToolUse[0].Command)
	}
	if got := slashReply(t, app, sh, "/hooks edit 2 curl x"); !strings.Contains(got, "Hook 2 is an http hook; /hooks edit replaces a command hook's command.") {
		t.Fatalf("http edit = %q", got)
	}

	// delete removes it from the event list and the file, and a reload of
	// the real file sees the section without it (Config.Save used to keep
	// the on-disk list an edit emptied; see TestSaveHooksDeleteLastHookPersists).
	if got := slashReply(t, app, sh, "/hooks delete 1"); !strings.Contains(got, "Hook 1 deleted (post_tool_use · notify-slack --webhook x).") {
		t.Fatalf("delete reply = %q", got)
	}
	if len(cfg.Hooks.PostToolUse) != 0 || len(applier.cfg.PostToolUse) != 0 {
		t.Fatalf("delete left hooks: config=%d agent=%d", len(cfg.Hooks.PostToolUse), len(applier.cfg.PostToolUse))
	}
	if strings.Contains(readHookYAML(t, cfg), "notify-slack") {
		t.Fatalf("config still has the deleted hook:\n%s", readHookYAML(t, cfg))
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(reloaded.Hooks.PostToolUse) != 0 || len(reloaded.Hooks.PreToolUse) != 1 || len(reloaded.Hooks.OnAgentStop) != 1 {
		t.Fatalf("reloaded hooks = %+v", reloaded.Hooks)
	}

	// Rejections.
	if got := slashReply(t, app, sh, "/hooks disable 9"); !strings.Contains(got, "No hook 9; list with /hooks list") {
		t.Fatalf("out of range = %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks disable x"); !strings.Contains(got, "Usage: /hooks list | /hooks enable <n>") {
		t.Fatalf("usage = %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks edit 0"); !strings.Contains(got, "/hooks edit needs the new command: /hooks edit <n> <command>") {
		t.Fatalf("edit usage = %q", got)
	}
	if got := slashReply(t, app, sh, "/hooks bogus 0"); !strings.Contains(got, "Usage: /hooks list | /hooks enable <n>") {
		t.Fatalf("unknown verb = %q", got)
	}

	// Validation runs under the edited hook's own event: a regex that does
	// not compile is refused, and inject_output is only valid on
	// post_tool_use.
	if verrs := validateHookAt("pre_tool_use", hookspkg.Hook{Match: "(", MatchMode: "regex", Command: "grep"}); len(verrs) == 0 || !strings.Contains(verrs[0], "invalid regex") {
		t.Fatalf("invalid regex hook passed validation: %v", verrs)
	}
	if verrs := validateHookAt("pre_tool_use", hookspkg.Hook{Match: "*", Command: "x", InjectOutput: true}); len(verrs) == 0 {
		t.Fatal("inject_output on pre_tool_use passed validation")
	}
	if verrs := validateHookAt("post_tool_use", hookspkg.Hook{Match: "*", Command: "x", InjectOutput: true}); len(verrs) != 0 {
		t.Fatalf("inject_output on post_tool_use rejected: %v", verrs)
	}
}

// The legacy saveHooksConfig order (#4491): a failed save leaves the
// config's hooks and the live agent exactly as they were.
func TestHooksEditorSaveFailureLeavesBothSidesUnchanged(t *testing.T) {
	cfg, applier, _ := newHookAdminFixture(t)
	// An empty path makes Config.Save fail before anything is written.
	cfg.FilePath = ""
	editor := NewConfigHookEditor(cfg, applier)
	sh, app := newAdminShell(t, func(o *Options) { o.HookEditor = editor })

	if got := slashReply(t, app, sh, "/hooks disable 0"); !strings.Contains(got, "Saving hooks failed:") || !strings.Contains(got, "(the configuration is unchanged)") {
		t.Fatalf("save failure reply = %q", got)
	}
	if cfg.Hooks.PreToolUse[0].Disabled {
		t.Fatal("config kept the edit after a failed save")
	}
	if applier.sets != 0 {
		t.Fatalf("live agent was updated after a failed save (sets=%d)", applier.sets)
	}
	// Current() reads the live agent when there is one.
	applier.cfg = hookspkg.HookConfig{PreCompact: []hookspkg.Hook{{Match: "*", Command: "from-agent"}}}
	if got := editor.Current(); len(got.PreCompact) != 1 || got.PreCompact[0].Command != "from-agent" {
		t.Fatalf("Current() = %+v, want the live agent's config", got)
	}
	// Without a live agent, Current() reads the config.
	cfgOnly := NewConfigHookEditor(cfg, nil)
	cfg.Hooks.PreCompact = []hookspkg.Hook{{Match: "*", Command: "from-config"}}
	if got := cfgOnly.Current(); len(got.PreCompact) != 1 || got.PreCompact[0].Command != "from-config" {
		t.Fatalf("Current() = %+v, want the config's hooks", got)
	}
	if NewConfigHookEditor(nil, applier) != nil {
		t.Fatal("a nil config must yield a nil HookEditor")
	}
}

// emptyHookEditor serves an empty hook configuration.
type emptyHookEditor struct{}

func (emptyHookEditor) Current() hookspkg.HookConfig   { return hookspkg.HookConfig{} }
func (emptyHookEditor) Save(hookspkg.HookConfig) error { return nil }

func TestHooksSlashWithoutEditorEmptyListAndPanelToggle(t *testing.T) {
	sh, app := newAdminShell(t, nil)
	for _, cmd := range []string{"/hooks list", "/hooks disable 0"} {
		if got := slashReply(t, app, sh, cmd); !strings.Contains(got, "Hook editing is unavailable in this session.") {
			t.Fatalf("%s without an editor = %q", cmd, got)
		}
	}
	if handled := uiEval(t, app, func() bool { return sh.handleHooksSlash("") }); handled {
		t.Fatal("bare /hooks must fall through to the panel")
	}
	sh2, app2 := newAdminShell(t, func(o *Options) { o.HookEditor = emptyHookEditor{} })
	if got := slashReply(t, app2, sh2, "/hooks list"); !strings.Contains(got, "No hooks configured.") {
		t.Fatalf("empty list = %q", got)
	}

	// The panel's Enable/Disable action is the list's toggle on the same
	// index (HookInfos and /hooks list share the event order).
	cfg, applier, editor := newHookAdminFixture(t)
	sh3, app3 := newAdminShell(t, func(o *Options) { o.HookEditor = editor })
	if got := uiEval(t, app3, func() string {
		sh3.toggleHookFromPanel(1)
		return sh3.entries[len(sh3.entries)-1].Text
	}); !strings.Contains(got, "Hook 1 (post_tool_use · notify) disabled.") {
		t.Fatalf("panel toggle reply = %q", got)
	}
	if !cfg.Hooks.PostToolUse[0].Disabled || !applier.cfg.PostToolUse[0].Disabled {
		t.Fatal("panel toggle did not persist")
	}
	entries := hookAdminEntries(editor.Current())
	if len(entries) != 3 || entries[0].Event != hookspkg.EventPreToolUse || entries[2].Event != hookspkg.EventOnAgentStop {
		t.Fatalf("hookAdminEntries order = %+v", entries)
	}
	if _, _, _, ok := hookAdminAt(editor.Current(), 3); ok {
		t.Fatal("index 3 must be out of range")
	}
}
