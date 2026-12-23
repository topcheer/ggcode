package tui2

import (
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// imOutputModeTestShell is a /im panel with one bound adapter whose output
// mode callbacks record their calls and update the fakes the panel re-reads.
func imOutputModeTestShell(t *testing.T, language string) (*Shell, tcell.SimulationScreen, *opentui.App, *imOutputModeTestState) {
	t.Helper()
	st := &imOutputModeTestState{}
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-mode", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			st.mu.Lock()
			defer st.mu.Unlock()
			return []IMAdapterInfo{{Name: "tg-main", Platform: "telegram", Enabled: true, Bound: true, OutputMode: st.adapterMode}}
		},
		IMOutputModeProvider: func() string {
			st.mu.Lock()
			defer st.mu.Unlock()
			return st.global
		},
		OnIMOutputMode: func(mode string) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.globalCalls = append(st.globalCalls, mode)
			st.global = mode
			return nil
		},
		OnIMAdapterOutputMode: func(name, mode string) error {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.adapterCalls = append(st.adapterCalls, name+"="+mode)
			st.adapterMode = mode
			return nil
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-mode")
	typeAndEnter(sim, "/im")
	waitForUI(t, app, "im panel listed", func() bool {
		return sh.imPanel != nil && sh.imPanel.sel != nil && sh.imPanel.sel.SelectedIndex() >= 0
	})
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })
	return sh, sim, app, st
}

type imOutputModeTestState struct {
	mu           sync.Mutex
	global       string // "" = verbose
	adapterMode  string // "" = inherit
	globalCalls  []string
	adapterCalls []string
}

func (st *imOutputModeTestState) snapshot() (global, adapterMode string, globalCalls, adapterCalls []string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.global, st.adapterMode, append([]string(nil), st.globalCalls...), append([]string(nil), st.adapterCalls...)
}

// o cycles the GLOBAL mode (verbose -> quiet -> summary -> verbose) through
// OnIMOutputMode, O cycles the SELECTED adapter's own mode (inherit -> verbose
// -> quiet -> summary -> inherit) through OnIMAdapterOutputMode. The global
// mode shows in the footer status line and the adapter's in the detail pane
// title; the toasts carry the legacy mode descriptions
// (tui2-retirement S4#18).
func TestIMPanelOutputModeKeysCycleGlobalAndAdapter(t *testing.T) {
	sh, sim, app, st := imOutputModeTestShell(t, "")

	waitText(t, app, sim, "output: verbose (o)")
	waitText(t, app, sim, "tg-main · telegram · output: inherit (O)")

	for _, want := range []string{"quiet", "summary", "verbose"} {
		sim.InjectKey(tcell.KeyRune, 'o', 0)
		waitForUI(t, app, "global mode "+want, func() bool {
			global, _, calls, _ := st.snapshot()
			return global == want && len(calls) > 0 && calls[len(calls)-1] == want
		})
		waitText(t, app, sim, "output: "+want+" (o)")
	}
	if got := imBulkLastToast(sh); got != "Output mode: verbose - every tool result sent individually" {
		t.Fatalf("toast after the last o = %q", got)
	}
	if _, _, _, adapterCalls := st.snapshot(); len(adapterCalls) != 0 {
		t.Fatalf("o touched the adapter override: %v", adapterCalls)
	}

	// O: inherit -> verbose -> quiet -> summary -> inherit ("" on the wire).
	steps := []struct {
		recorded, label, toast string
	}{
		{"verbose", "verbose", "tg-main output mode: verbose - every tool result sent individually"},
		{"quiet", "quiet", "tg-main output mode: quiet - aggregated summary + errors"},
		{"summary", "summary", "tg-main output mode: summary - final LLM text only"},
		{"", "inherit", "tg-main output mode: inherit"},
	}
	for i, step := range steps {
		sim.InjectKey(tcell.KeyRune, 'O', 0)
		waitForUI(t, app, "adapter mode "+step.label, func() bool {
			_, adapterMode, _, calls := st.snapshot()
			return len(calls) == i+1 && calls[i] == "tg-main="+step.recorded && adapterMode == step.recorded
		})
		waitText(t, app, sim, "tg-main · telegram · output: "+step.label+" (O)")
		if got := imBulkLastToast(sh); got != step.toast {
			t.Fatalf("toast after O = %q, want %q", got, step.toast)
		}
	}
	if got := imBulkStatus(t, app, sh); got != "IM: tg-main output mode inherit" {
		t.Fatalf("status after the last O = %q", got)
	}
}

// zh users see the status line, the pane title and the toasts in Chinese; the
// mode names stay as the config values.
func TestIMPanelOutputModeKeysZh(t *testing.T) {
	sh, sim, app, st := imOutputModeTestShell(t, "zh")

	// The test screen interleaves CJK rows with stray glyphs, so the zh rows
	// are pinned through the translation table (house style) and the toast /
	// status - read from the shell, not the screen - in Chinese.
	for _, key := range append([]string{"output: %s (o)", " · output: %s (O)", "inherit", "Output mode: %s", "%s output mode: %s", "IM output modes are unavailable", "o output mode", "O adapter output mode"}, imOutputModeDescriptions...) {
		if got := sh.trUI(key); got == key {
			t.Fatalf("zh translation missing for %q", key)
		}
	}
	if got := sh.trUI("inherit"); strings.Contains(got, "inherit") {
		t.Fatalf("zh label for inherit must be Chinese: %q", got)
	}
	waitText(t, app, sim, "tg-main")
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "global mode quiet", func() bool {
		global, _, _, _ := st.snapshot()
		return global == "quiet"
	})
	if got := imBulkLastToast(sh); got != "输出模式：quiet - 汇总摘要 + 错误" {
		t.Fatalf("zh toast = %q", got)
	}
	if got := imBulkStatus(t, app, sh); got != "IM：输出模式 quiet" {
		t.Fatalf("zh status = %q", got)
	}
	sim.InjectKey(tcell.KeyRune, 'O', 0)
	waitForUI(t, app, "adapter mode verbose", func() bool {
		_, adapterMode, _, _ := st.snapshot()
		return adapterMode == "verbose"
	})
	if got := imBulkLastToast(sh); got != "tg-main 输出模式：verbose - 每个工具结果单独发送" {
		t.Fatalf("zh adapter toast = %q", got)
	}
}

func TestIMOutputModeCycleOrder(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"", "quiet"},
		{"verbose", "quiet"},
		{"quiet", "summary"},
		{"summary", "verbose"},
	}
	for _, tc := range cases {
		if got := cycleIMOutputMode(tc.in); got != tc.want {
			t.Fatalf("cycleIMOutputMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	adapter := []struct {
		in, want string
	}{
		{"", "verbose"},
		{"compact", "verbose"}, // an unknown stored value counts as inherit
		{"verbose", "quiet"},
		{"quiet", "summary"},
		{"summary", ""},
	}
	for _, tc := range adapter {
		if got := cycleIMAdapterOutputMode(tc.in); got != tc.want {
			t.Fatalf("cycleIMAdapterOutputMode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	for mode, want := range map[string]string{
		"verbose": "verbose - every tool result sent individually",
		"quiet":   "quiet - aggregated summary + errors",
		"summary": "summary - final LLM text only",
		"inherit": "",
	} {
		if got := imOutputModeDescription(mode); got != want {
			t.Fatalf("imOutputModeDescription(%q) = %q, want %q", mode, got, want)
		}
	}
}
