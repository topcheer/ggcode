// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/hooks"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/widgets"
)

// ---- from zz_cmd_semantics_test.go ----

// /clear delegates to the host's new-session path (audit S1#24, S2#7).
func TestClearStartsFreshSessionThroughHost(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	newed := 0
	var sh *Shell
	sh = New(Options{
		App: app, SessionName: "clear", Backend: &fakeBackend{},
		Messages: []Message{{Role: "user", Text: "hello"}},
		// The host clears the view the way tui2_open.go does.
		OnNewSession: func() { newed++; sh.SetMessages(nil) },
	})
	startRun(t, app)
	waitText(t, app, sim, "hello")
	typeAndEnter(sim, "/clear")
	waitForUI(t, app, "/clear starts a new session", func() bool { return newed == 1 })
	if len(sh.entries) != 0 {
		t.Fatalf("entries after /clear = %d, want 0", len(sh.entries))
	}
}

// /regen drops the previous answer from the transcript and re-runs the prompt
// the backend hands back (audit S1#62, S2#50).
func TestRegenerateDropsLastAnswerAndRerunsPrompt(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.regenFn = func() (string, error) { return "hello", nil }
	// prompts is appended on the backend goroutine and read on the UI
	// goroutine: guard it (a -race flake, #6233 review round 3 verification).
	var promptMu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		promptMu.Lock()
		prompts = append(prompts, prompt)
		promptMu.Unlock()
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "regen", Backend: backend,
		Messages: []Message{{Role: "user", Text: "hello"}, {Role: "assistant", Text: "old answer"}},
	})
	startRun(t, app)
	waitText(t, app, sim, "old answer")
	typeAndEnter(sim, "/regen")
	waitForUI(t, app, "/regen re-runs the prompt", func() bool {
		promptMu.Lock()
		defer promptMu.Unlock()
		return len(prompts) == 1 && prompts[0] == "hello"
	})
	promptMu.Lock()
	regenPrompt := prompts[0]
	promptMu.Unlock()
	if regenPrompt != "hello" {
		t.Fatalf("regen prompt = %q", regenPrompt)
	}
	// sh.entries is written on the UI goroutine (the turn summary row lands
	// there after the re-run): read it there too.
	counts := uiEval(t, app, func() [2]int {
		counts := [2]int{}
		for _, e := range sh.entries {
			switch {
			case e.Kind == EntryUser && e.Text == "hello":
				counts[0]++
			case strings.Contains(e.Text, "old answer"):
				counts[1]++
			}
		}
		return counts
	})
	users, olds := counts[0], counts[1]
	if users != 1 || olds != 0 {
		t.Fatalf("after /regen: user rows = %d (want 1), old answer rows = %d (want 0)", users, olds)
	}
}

func TestRegenerateNothingYet(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(context.Context, string, TurnRequest) error { return nil }
	sh := New(Options{App: app, SessionName: "regen-none", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/regen")
	waitForUI(t, app, "nothing to regenerate", func() bool {
		return len(sh.entries) > 0 && sh.entries[len(sh.entries)-1].Kind == EntrySystem &&
			strings.Contains(sh.entries[len(sh.entries)-1].Text, "Nothing to regenerate")
	})
}

// A backend without a live context (no Regenerator) keeps the /retry
// behaviour for /regen.
func TestRegenerateFallsBackToRetryWithoutRegenerator(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	inner := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	// runFn appends on the backend goroutine while the waits below read on the
	// test goroutine: guard the slice (test-only race under -race).
	var promptsMu sync.Mutex
	var prompts []string
	inner.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		promptsMu.Lock()
		prompts = append(prompts, prompt)
		promptsMu.Unlock()
		return nil
	}
	promptCount := func() int {
		promptsMu.Lock()
		defer promptsMu.Unlock()
		return len(prompts)
	}
	sh := New(Options{App: app, SessionName: "regen-fallback", Backend: struct{ Backend }{inner}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "first turn done", func() bool { return promptCount() == 1 && !sh.Running() })
	typeAndEnter(sim, "/regen")
	waitForUI(t, app, "/regen resends without a regenerator", func() bool {
		promptsMu.Lock()
		defer promptsMu.Unlock()
		return len(prompts) == 2 && prompts[1] == "hello"
	})
}

// The agent backend removes the assistant group from the live context and
// the session history and hands back the prompt it answered.
func TestAgentBackendRegenerateLastTruncatesContextAndSession(t *testing.T) {
	ag := agent.NewAgent(&blockingProvider{started: make(chan struct{}), release: make(chan struct{})}, tool.NewRegistry(), "", 5)
	cm := ag.ContextManager()
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hello")}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("hi")}})
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pol := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	backend.AttachSession(st, &session.Session{ID: "regen-1", Title: "Regen", Workspace: "/tmp", Vendor: "zai", Endpoint: "default", Model: "glm"})
	// The in-memory history the legacy TUI truncated; JSONL stores own
	// ses.Messages through their per-message persist handler, so set it the
	// way a non-JSONL store would have it.
	backend.Session().Messages = []provider.Message{
		{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hello")}},
		{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("hi")}},
	}
	prompt, err := backend.RegenerateLast()
	if err != nil || prompt != "hello" {
		t.Fatalf("RegenerateLast = %q, %v; want \"hello\"", prompt, err)
	}
	msgs := cm.Messages()
	if len(msgs) != 1 || msgs[0].Role != "user" {
		t.Fatalf("context after regen = %d messages, want only the user message", len(msgs))
	}
	if ses := backend.Session(); ses == nil || len(ses.Messages) != 1 || ses.Messages[0].Role != "user" ||
		len(ses.ContextMessages) != 1 || ses.ContextMessages[0].Role != "user" {
		t.Fatalf("session history after regen must end at the user prompt (messages=%d context=%d)",
			len(ses.Messages), len(ses.ContextMessages))
	}
	if again, err := backend.RegenerateLast(); again != "" || err != nil {
		t.Fatalf("second RegenerateLast = %q, %v; want nothing", again, err)
	}
}

// Manual /compact fires the pre_compact and compaction hooks with trigger
// "manual" (audit S1#79, S2#29).
func TestCompactContextRunsManualHooks(t *testing.T) {
	dir := t.TempDir()
	pre, post := filepath.Join(dir, "pre"), filepath.Join(dir, "post")
	// Summarize streams the summary from the provider: release the scripted
	// stream up front so it completes.
	prov := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	close(prov.release)
	ag := agent.NewAgent(prov, tool.NewRegistry(), "", 5)
	ag.SetHookConfig(hooks.HookConfig{
		PreCompact:   []hooks.Hook{{Match: "*", Command: "echo fired >> " + pre}},
		OnCompaction: []hooks.Hook{{Match: "*", Command: "echo fired >> " + post}},
	})
	cm := ag.ContextManager()
	cm.Add(provider.Message{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("hello")}})
	cm.Add(provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("hi")}})
	pol := permission.NewConfigPolicyWithMode(nil, nil, permission.SupervisedMode)
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	if _, _, err := backend.CompactContext(context.Background()); err != nil {
		t.Fatalf("CompactContext: %v", err)
	}
	if _, err := os.Stat(pre); err != nil {
		t.Fatalf("pre_compact hook did not fire for a manual compact: %v", err)
	}
	// on_compaction hooks dispatch asynchronously (hooks.Dispatch).
	deadline := time.Now().Add(5 * time.Second)
	var statErr error
	for {
		if _, statErr = os.Stat(post); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("compaction hook did not fire for a manual compact: %v", statErr)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// /skill suggest lists the recorded suggestions; /skill accept <n> [confirm]
// previews, then writes the project skill and consumes the line (audit S1#85).
func TestSkillSuggestAndAcceptWriteProjectSkill(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	autoMem := memory.NewProjectAutoMemory(dir)
	if autoMem == nil {
		t.Fatal("project auto memory unavailable")
	}
	if err := autoMem.SaveMemoryWithSource(skillSuggestMemoryKey, "- [x] Deploy the site (tools: git, shell)\n- [y] Run the tests", "test"); err != nil {
		t.Fatal(err)
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised", WorkingDir: dir}}
	sh := New(Options{App: app, SessionName: "skill-accept", Backend: backend, Messages: []Message{{Role: "user", Text: "hi"}}})
	startRun(t, app)
	waitText(t, app, sim, "hi")

	typeAndEnter(sim, "/skill suggest")
	waitText(t, app, sim, "Recorded skill suggestions (2)")
	skillPath := filepath.Join(dir, ".ggcode", "skills", "deploy-the-site", "SKILL.md")
	if _, err := os.Stat(skillPath); err == nil {
		t.Fatal("listing must not write a skill")
	}

	typeAndEnter(sim, "/skill accept 1")
	waitForUI(t, app, "preview shown", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntrySystem && strings.Contains(e.Text, "Preview of") && strings.Contains(e.Text, "deploy-the-site") {
				return true
			}
		}
		return false
	})
	if _, err := os.Stat(skillPath); err == nil {
		t.Fatal("preview must not write the skill")
	}

	typeAndEnter(sim, "/skill accept 1 confirm")
	waitForUI(t, app, "skill written", func() bool {
		data, err := os.ReadFile(skillPath)
		return err == nil && strings.Contains(string(data), "name: deploy-the-site") && strings.Contains(string(data), "Observed tools: git, shell")
	})
	if got := loadSkillSuggestions(dir); len(got) != 1 || !strings.Contains(got[0], "Run the tests") {
		t.Fatalf("suggestion line not consumed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".ggcode", "memory")); err != nil {
		t.Fatalf("memory dir: %v", err)
	}
}

func TestSuggestionHelpers(t *testing.T) {
	if got := suggestionTaskKey("- [x] Deploy the site (tools: git)"); got != "Deploy the site" {
		t.Fatalf("suggestionTaskKey = %q", got)
	}
	if got := slugifySkillName("Deploy the site!"); got != "deploy-the-site" {
		t.Fatalf("slugifySkillName = %q", got)
	}
	if got := truncateSuggestion("abcdef", 3); got != "abc" {
		t.Fatalf("truncateSuggestion = %q", got)
	}
}

func TestCanonicalLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"zh": "zh", "zh-CN": "zh", "zh-Hans": "zh", "CHINESE": "zh", "中文": "zh",
		"zh-TW": "zh-TW", "zh-hk": "zh-TW", "tw": "zh-TW", "ja": "ja", "ja-JP": "ja", "ko": "ko", "ko-KR": "ko",
		"en": "en", "en-US": "en", "english": "en",
		"es": "es", "es-ES": "es", "spanish": "es", "fr": "fr", "french": "fr", "de-DE": "de", "german": "de",
		"ru-RU": "ru", "russian": "ru", "pt-BR": "pt", "pt-PT": "pt", "portuguese": "pt", "vi": "vi", "vietnamese": "vi",
	} {
		if got, ok := CanonicalLanguage(in); !ok || got != want {
			t.Fatalf("CanonicalLanguage(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	// Unknown codes stay rejected: tui2 must not accept a language it cannot
	// render ("it" is a real language the shared normalizer does not know, so
	// it falls to English there and the raw spelling is not an English one).
	for _, in := range []string{"", "klingon", "it"} {
		if got, ok := CanonicalLanguage(in); ok {
			t.Fatalf("CanonicalLanguage(%q) = %q, ok; tui2 cannot render it", in, got)
		}
	}
	sim := newSim(t, 100, 20)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "lang", Backend: &fakeBackend{}})
	sh.SetLanguage("zh-CN")
	if sh.language != "zh" {
		t.Fatalf("SetLanguage(zh-CN) left language %q, want zh", sh.language)
	}
	sh.SetLanguage("ja")
	if sh.language != "ja" {
		t.Fatalf("SetLanguage(ja) left language %q, want ja", sh.language)
	}
	sh.SetLanguage("fr")
	if sh.language != "fr" {
		t.Fatalf("SetLanguage(fr) left language %q, want fr", sh.language)
	}
	sh.SetLanguage("it")
	if sh.language != "en" {
		t.Fatalf("SetLanguage(it) left language %q, want en", sh.language)
	}
}

// The settings form rejects a language tui2 cannot render and applies the
// saved one immediately (audit S5#65, S5#66).
func TestSettingsFormValidatesAndAppliesLanguage(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	current := SettingsInput{Theme: "dark", Language: "en", DefaultMode: "supervised", MaxIterations: 0, SubagentsTimeout: "0s"}
	var saved []SettingsInput
	sh := New(Options{
		App: app, SessionName: "settings-lang", Backend: &fakeBackend{},
		ConfigProvider: func() []SettingInfo {
			return []SettingInfo{{Group: "ui", Key: "theme", Value: current.Theme}, {Group: "core", Key: "max_iterations", Value: "0"}}
		},
		SettingsProvider: func() SettingsInput { return current },
		OnSettingsSave:   func(in SettingsInput) error { saved = append(saved, in); current = in; return nil },
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/config")
	waitText(t, app, sim, "Configuration")
	clickText(t, sim, app, "Edit settings")
	waitForUI(t, app, "settings form open", func() bool { return sh.settingsForm != nil })
	uiEval(t, app, func() bool { sh.settingsForm.language.SetValue("klingon"); return true })
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "unsupported language rejected", func() bool {
		return sh.settingsForm != nil && strings.Contains(sh.settingsForm.errText.Value, "en, zh, zh-TW, ja, ko, es, fr, de, ru, pt, vi")
	})
	// A catalog language (ja) is saved under its canonical code and applied live.
	uiEval(t, app, func() bool { sh.settingsForm.language.SetValue("ja-jp"); return true })
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "ja saved and applied", func() bool {
		return len(saved) == 1 && saved[0].Language == "ja" && sh.language == "ja" && sh.settingsForm == nil
	})
	// The shell now renders ja, so the settings panel carries the ja labels
	// (the sim pads wide cells with blanks, so clickText cannot match them);
	// the form is reopened directly and saved through the same path.
	ja := langCatalog("ja")
	if !strings.Contains(sh.composer.Placeholder, ja["Message or /command…  (enter send · ctrl+j newline · ctrl+p palette)"]) {
		t.Fatalf("ja composer placeholder = %q", sh.composer.Placeholder)
	}
	uiEval(t, app, func() bool { sh.OpenSettingsForm(); return true })
	waitForUI(t, app, "settings form reopened", func() bool { return sh.settingsForm != nil })
	uiEval(t, app, func() bool {
		sh.settingsForm.language.SetValue("zh-CN")
		sh.saveSettingsForm(sh.settingsForm)
		return true
	})
	waitForUI(t, app, "language saved and applied", func() bool {
		return len(saved) == 2 && saved[1].Language == "zh" && sh.language == "zh" && sh.settingsForm == nil
	})
	// An L2 code through the same path: pt-BR is saved under its canonical
	// code and applied live (the shell renders the Portuguese catalog).
	uiEval(t, app, func() bool { sh.OpenSettingsForm(); return true })
	waitForUI(t, app, "settings form reopened for pt", func() bool { return sh.settingsForm != nil })
	uiEval(t, app, func() bool {
		sh.settingsForm.language.SetValue("pt-BR")
		sh.saveSettingsForm(sh.settingsForm)
		return true
	})
	waitForUI(t, app, "pt saved and applied", func() bool {
		return len(saved) == 3 && saved[2].Language == "pt" && sh.language == "pt" && sh.settingsForm == nil
	})
	pt := langCatalog("pt")
	if !strings.Contains(sh.composer.Placeholder, pt[composerIdlePlaceholder]) {
		t.Fatalf("pt composer placeholder = %q", sh.composer.Placeholder)
	}
}

// ---- from zz_connect_form_test.go ----

// connectFormErrorTextIn reads the form's error line (call on the UI goroutine).
func (sh *Shell) connectFormErrorTextIn() string {
	if sh.connectForm == nil || sh.connectForm.errText == nil {
		return ""
	}
	return sh.connectForm.errText.Value
}

// keyFacts is the key input's observable state read on the UI goroutine.
type keyFacts struct {
	present bool
	mask    rune
	value   string
}

func (sh *Shell) connectKeyFactsIn() keyFacts {
	if sh.connectForm == nil || sh.connectForm.apiKey == nil {
		return keyFacts{}
	}
	return keyFacts{present: true, mask: sh.connectForm.apiKey.Mask, value: sh.connectForm.apiKey.Value()}
}

// connectKeyReq is the request the panel builds for k on the openai/default
// row: a key that exists, coming from an env var.
func connectKeyReq(vendorScoped bool) connectFormReq {
	return connectFormReq{
		mode: connectModeKey, vendor: "openai", vendorName: "OpenAI", endpoint: "default", endpointName: "Default",
		keyEnvVar: "OPENAI_DEFAULT_API_KEY", hasKey: true, vendorScoped: vendorScoped, vendors: []string{"openai", "relay"},
	}
}

// openConnectFormIn opens a form on a running shell (UI thread).
func openConnectFormIn(t *testing.T, app *opentui.App, sh *Shell, req connectFormReq) {
	t.Helper()
	uiEval(t, app, func() bool {
		sh.openConnectForm(req, func(id string) { sh.ui(func() { sh.openConnectSelecting(id) }) })
		return true
	})
	waitForUI(t, app, "form open", func() bool { return sh.connectForm != nil })
}

// The key form never echoes a stored key: the input starts blank with the
// keep-current placeholder and the env var NAME hint; typing is masked on
// screen; blank + toggle off keeps (APIKey "" and ClearKey false), a typed value
// rotates, the toggle clears. The input is wiped when the dialog closes and
// the list reopens on the edited row.
func TestConnectFormKeyKeepRotateClear(t *testing.T) {
	cases := []struct {
		name      string
		typed     string
		toggle    bool
		wantKey   string
		wantClear bool
		wantToast string
	}{
		{"blank keeps", "", false, "", false, "Saved"},
		{"typed rotates", "sk-rotated-KEY-0000000000", false, "sk-rotated-KEY-0000000000", false, "Key updated - applies from the next request"},
		{"toggle clears", "", true, "", true, "Key removed - applies from the next request"},
	}
	for _, tc := range cases {
		sh, sim, app, st := connectTestShell(t, "", nil)
		waitText(t, app, sim, "Connections")
		openConnectFormIn(t, app, sh, connectKeyReq(false))
		// Masked, blank, keep-current placeholder, env NAME hint.
		facts := uiEval(t, app, func() keyFacts { return sh.connectKeyFactsIn() })
		present, mask, value := facts.present, facts.mask, facts.value
		if !present || mask != '\u2022' || value != "" {
			t.Fatalf("%s: key input present=%v mask=%q value=%q, want masked and blank", tc.name, present, mask, value)
		}
		if got := uiEval(t, app, func() string { return sh.connectForm.apiKey.Placeholder }); got != connectKeepPlaceholder {
			t.Fatalf("%s: placeholder = %q, want the keep-current hint", tc.name, got)
		}
		if got := uiText(t, app, sim); !strings.Contains(got, "OPENAI_DEFAULT_API_KEY") {
			t.Fatalf("%s: env NAME hint missing:\n%s", tc.name, got)
		}
		// Typing clears the toggle; the toggle clears the typed value.
		if tc.toggle {
			clickText(t, sim, app, "Clear key: off")
			waitForUI(t, app, tc.name+": toggle on", func() bool { return sh.connectForm.clearSelected && sh.connectForm.clearKey.Label == "Clear key: on" })
		}
		if tc.typed != "" {
			uiEval(t, app, func() bool { app.Focus(sh.connectForm.apiKey.Node); return true })
			sim.InjectKeyBytes([]byte(tc.typed))
			waitForUI(t, app, tc.name+": typed", func() bool { return sh.connectForm.apiKey.Value() == tc.typed })
			if screen := uiText(t, app, sim); strings.Contains(screen, tc.typed) {
				t.Fatalf("%s: typed key visible on screen:\n%s", tc.name, screen)
			}
			if !strings.Contains(uiText(t, app, sim), "\u2022\u2022\u2022\u2022\u2022\u2022") {
				t.Fatalf("%s: mask dots not rendered:\n%s", tc.name, uiText(t, app, sim))
			}
		}
		// Toggle then type: the toggle must drop.
		if tc.toggle && tc.typed != "" {
			sim.InjectKeyBytes([]byte("x"))
			if uiEval(t, app, func() bool { return sh.connectForm.clearSelected }) {
				t.Fatalf("%s: typing did not clear the toggle", tc.name)
			}
		}
		keyIn := uiEval(t, app, func() *widgets.Input { return sh.connectForm.apiKey })
		sim.InjectKey(tcell.KeyCtrlS, 0, 0)
		waitForUI(t, app, tc.name+": saved", func() bool { return len(st.savesSnapshot()) == 1 && sh.connectForm == nil })
		got := st.savesSnapshot()[0]
		if got.APIKey != tc.wantKey || got.ClearKey != tc.wantClear || got.Mode != connectModeKey || got.Vendor != "openai" || got.Endpoint != "default" {
			t.Fatalf("%s: host saw %+v, want key %q clear %v", tc.name, got, tc.wantKey, tc.wantClear)
		}
		if got := keyIn.Value(); got != "" {
			t.Fatalf("%s: key input still holds %q after close", tc.name, got)
		}
		if got := connectLastToast(sh); got != tc.wantToast {
			t.Fatalf("%s: toast = %q, want %q", tc.name, got, tc.wantToast)
		}
		waitForUI(t, app, tc.name+": list reopened on the row", func() bool {
			if sh.connectPanel == nil {
				return false
			}
			item, ok := sh.connectPanel.sel.SelectedItem()
			return ok && item.ID == connectRowID("openai", "default")
		})
		for _, rendered := range []string{uiText(t, app, sim), connectLastToast(sh)} {
			if strings.Contains(rendered, tc.typed) && tc.typed != "" {
				t.Fatalf("%s: key leaked after save: %q", tc.name, rendered)
			}
		}
	}
}

// The vendor-scoped key form (K) carries VendorScoped; a new endpoint's key
// field has the plain placeholder because nothing is stored yet.
func TestConnectFormKeyScopeAndNewKeyPlaceholder(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(true))
	if !uiEval(t, app, func() bool { return sh.connectForm.req.vendorScoped }) {
		t.Fatal("K must open the vendor-scoped key form")
	}
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "saved", func() bool { return len(st.savesSnapshot()) == 1 })
	if got := st.savesSnapshot()[0]; !got.VendorScoped {
		t.Fatalf("VendorScoped not passed to the host: %+v", got)
	}
	waitForUI(t, app, "panel back", func() bool { return sh.connectPanel != nil })

	// New endpoint under relay: no key stored -> plain placeholder.
	openConnectFormIn(t, app, sh, connectFormReq{mode: connectModeEndpoint, vendor: "relay", vendors: []string{"openai", "relay"}, endpoints: []string{"eu", "us"}})
	if got := uiEval(t, app, func() string { return sh.connectForm.apiKey.Placeholder }); got == connectKeepPlaceholder || got == "" {
		t.Fatalf("new endpoint key placeholder = %q, want the plain paste hint", got)
	}
	if facts := uiEval(t, app, func() keyFacts { return sh.connectKeyFactsIn() }); facts.mask != '\u2022' || facts.value != "" {
		t.Fatalf("new endpoint key input must be masked and blank, got %+v", facts)
	}
}

// Every field is validated: the first bad field gets the error line (in the
// UI language) and focus, nothing reaches the host.
func TestConnectFormValidation(t *testing.T) {
	cases := []struct {
		name    string
		req     connectFormReq
		fill    func(st *connectFormState)
		wantErr string
		focus   func(st *connectFormState) *core.Node
	}{
		{"vendor id required", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.endpoint.SetValue("default")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Vendor id is required.", func(st *connectFormState) *core.Node { return st.vendor.Node }},
		{"vendor exists", connectFormReq{mode: connectModeVendor, vendors: []string{"openai"}}, func(st *connectFormState) {
			st.vendor.SetValue("OpenAI")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Vendor already exists.", func(st *connectFormState) *core.Node { return st.vendor.Node }},
		{"endpoint required", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Endpoint name is required.", func(st *connectFormState) *core.Node { return st.endpoint.Node }},
		{"protocol invalid", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("grpc")
			st.baseURL.SetValue("https://api.example.com/v1")
		}, "Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).", func(st *connectFormState) *core.Node { return st.protocol.Node }},
		{"base url invalid", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("anthropic")
			st.baseURL.SetValue("api.example.com/v1")
		}, "Base URL must be an http(s) URL.", func(st *connectFormState) *core.Node { return st.baseURL.Node }},
		{"base url scheme", connectFormReq{mode: connectModeVendor}, func(st *connectFormState) {
			st.vendor.SetValue("newv")
			st.endpoint.SetValue("default")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("ftp://api.example.com/v1")
		}, "Base URL must be an http(s) URL.", func(st *connectFormState) *core.Node { return st.baseURL.Node }},
		{"endpoint exists", connectFormReq{mode: connectModeEndpoint, vendor: "relay", endpoints: []string{"eu", "us"}}, func(st *connectFormState) {
			st.endpoint.SetValue("EU")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://eu.relay.test/v1")
		}, "Endpoint already exists.", func(st *connectFormState) *core.Node { return st.endpoint.Node }},
		{"ctx window negative", connectFormReq{mode: connectModeEndpoint, vendor: "relay", endpoints: []string{"eu"}}, func(st *connectFormState) {
			st.endpoint.SetValue("ap")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://ap.relay.test/v1")
			st.ctxWin.SetValue("-1")
		}, "Context window must be a non-negative integer.", func(st *connectFormState) *core.Node { return st.ctxWin.Node }},
		{"max tokens not a number", connectFormReq{mode: connectModeEndpoint, vendor: "relay", endpoints: []string{"eu"}}, func(st *connectFormState) {
			st.endpoint.SetValue("ap")
			st.protocol.SetValue("openai")
			st.baseURL.SetValue("https://ap.relay.test/v1")
			st.ctxWin.SetValue("1000")
			st.maxTok.SetValue("lots")
		}, "Max tokens must be a non-negative integer.", func(st *connectFormState) *core.Node { return st.maxTok.Node }},
		{"limits max tokens", connectFormReq{mode: connectModeLimits, vendor: "openai", endpoint: "default", contextWindow: 1000, maxTokens: 5}, func(st *connectFormState) {
			st.maxTok.SetValue("-5")
		}, "Max tokens must be a non-negative integer.", func(st *connectFormState) *core.Node { return st.maxTok.Node }},
		{"url protocol", connectFormReq{mode: connectModeURL, vendor: "openai", endpoint: "default", protocol: "openai", baseURL: "https://api.openai.com/v1"}, func(st *connectFormState) {
			st.protocol.SetValue("ws")
		}, "Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).", func(st *connectFormState) *core.Node { return st.protocol.Node }},
		{"models empty", connectFormReq{mode: connectModeModels, vendor: "openai", endpoint: "default", models: []string{"gpt-a"}}, func(st *connectFormState) {
			st.models.SetValue("  \n\n")
		}, "Enter at least one model id.", func(st *connectFormState) *core.Node { return st.models.Node }},
	}
	for _, tc := range cases {
		sh, _, app, st := connectTestShell(t, "", nil)
		openConnectFormIn(t, app, sh, tc.req)
		uiEval(t, app, func() bool { tc.fill(sh.connectForm); return true })
		uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
		if got := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() }); got != tc.wantErr {
			t.Errorf("%s: errText = %q, want %q", tc.name, got, tc.wantErr)
		}
		if got := uiEval(t, app, func() *core.Node { return app.Focused() }); got != tc.focus(sh.connectForm) {
			t.Errorf("%s: focus not on the bad field", tc.name)
		}
		if got := st.savesSnapshot(); len(got) != 0 {
			t.Errorf("%s: invalid form reached the host: %+v", tc.name, got)
		}
		if sh.connectForm == nil {
			t.Errorf("%s: form closed on a validation error", tc.name)
		}
	}
}

// Valid saves carry the typed values: a new vendor (lowercased ids), a new
// endpoint with limits, a URL change, limits, and models split per line.
func TestConnectFormValidSaves(t *testing.T) {
	sh, _, app, st := connectTestShell(t, "", nil)
	open := func(req connectFormReq, fill func(*connectFormState)) ConnectConfigInfo {
		openConnectFormIn(t, app, sh, req)
		uiEval(t, app, func() bool { fill(sh.connectForm); return true })
		before := len(st.savesSnapshot())
		uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
		waitForUI(t, app, "saved", func() bool { return len(st.savesSnapshot()) == before+1 })
		return st.savesSnapshot()[len(st.savesSnapshot())-1]
	}
	got := open(connectFormReq{mode: connectModeVendor, vendors: []string{"openai"}}, func(st *connectFormState) {
		st.vendor.SetValue("My-Relay")
		st.vname.SetValue("My Relay")
		st.endpoint.SetValue("Default")
		st.protocol.SetValue("Anthropic")
		st.baseURL.SetValue(" https://relay.example.com/v1 ")
		st.apiKey.SetValue("sk-new-vendor-KEY-000000000")
	})
	want := ConnectConfigInfo{Mode: "vendor", Vendor: "my-relay", VendorName: "My Relay", Endpoint: "default", EndpointName: "Default",
		Protocol: "anthropic", BaseURL: "https://relay.example.com/v1", APIKey: "sk-new-vendor-KEY-000000000"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("vendor save = %+v\nwant %+v", got, want)
	}
	got = open(connectFormReq{mode: connectModeEndpoint, vendor: "relay", vendors: []string{"openai", "relay"}, endpoints: []string{"eu"}, protocol: "openai"}, func(st *connectFormState) {
		st.endpoint.SetValue("AP")
		st.baseURL.SetValue("https://ap.relay.test/v1")
		st.ctxWin.SetValue("200000")
		st.maxTok.SetValue("0")
	})
	want = ConnectConfigInfo{Mode: "endpoint", Vendor: "relay", Endpoint: "ap", EndpointName: "AP", Protocol: "openai", BaseURL: "https://ap.relay.test/v1", ContextWindow: 200000}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("endpoint save = %+v\nwant %+v", got, want)
	}
	got = open(connectFormReq{mode: connectModeURL, vendor: "openai", endpoint: "default", protocol: "openai", baseURL: "https://api.openai.com/v1"}, func(st *connectFormState) {
		st.baseURL.SetValue("https://proxy.example.com/openai/v1")
	})
	if got.BaseURL != "https://proxy.example.com/openai/v1" || got.Protocol != "openai" || got.Mode != "url" {
		t.Fatalf("url save = %+v", got)
	}
	got = open(connectFormReq{mode: connectModeLimits, vendor: "openai", endpoint: "default", contextWindow: 1000, maxTokens: 5}, func(st *connectFormState) {
		st.ctxWin.SetValue("300000")
		st.maxTok.SetValue("64000")
	})
	if got.ContextWindow != 300000 || got.MaxTokens != 64000 || got.Mode != "limits" {
		t.Fatalf("limits save = %+v", got)
	}
	got = open(connectFormReq{mode: connectModeModels, vendor: "openai", endpoint: "default", models: []string{"gpt-a"}}, func(st *connectFormState) {
		st.models.SetValue("gpt-a\n  gpt-b  \n\ngpt-a\ngpt-c")
	})
	if strings.Join(got.Models, ",") != "gpt-a,gpt-b,gpt-c" {
		t.Fatalf("models save = %v (want trimmed, unique, in order)", got.Models)
	}
}

// A host error lands in the error line through the safe mapping (the raw
// error - with its sentinel key - never shows) and the form stays open; esc
// cancels without saving and wipes the typed key.
func TestConnectFormHostErrorRedactedAndEscCancels(t *testing.T) {
	sh, sim, app, st := connectTestShell(t, "", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(false))
	st.setSaveErr(errors.New(`persisting API key for openai/default: POST https://relay.test/v1/keys: status 500 {"detail":"key sk-sentinel-123 rejected"}`))
	uiEval(t, app, func() bool { app.Focus(sh.connectForm.apiKey.Node); return true })
	sim.InjectKeyBytes([]byte("sk-typed-KEY-000000000000"))
	waitForUI(t, app, "typed", func() bool { return sh.connectForm.apiKey.Value() == "sk-typed-KEY-000000000000" })
	sim.InjectKey(tcell.KeyCtrlS, 0, 0)
	waitForUI(t, app, "save attempted", func() bool { return len(st.savesSnapshot()) == 1 })
	if sh.connectForm == nil {
		t.Fatal("form closed on a host error")
	}
	errLine := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() })
	if errLine == "" || !strings.HasPrefix(errLine, "Request failed. Please retry shortly") {
		t.Fatalf("errText = %q, want the friendly mapping", errLine)
	}
	screen := uiText(t, app, sim)
	status := uiEval(t, app, func() string { return sh.statusText.Value })
	for _, rendered := range []string{errLine, screen, connectLastToast(sh), status} {
		if strings.Contains(rendered, "sk-sentinel-123") || strings.Contains(rendered, "Raw error") || strings.Contains(rendered, "sk-typed-KEY") {
			t.Fatalf("a key leaked into rendered text: %q", rendered)
		}
	}
	// The host saw the typed key once (it is the host's to persist), then esc
	// wipes the input and reopens the list without a second save.
	if got := st.savesSnapshot()[0].APIKey; got != "sk-typed-KEY-000000000000" {
		t.Fatalf("host did not receive the typed key: %q", got)
	}
	keyIn := uiEval(t, app, func() *widgets.Input { return sh.connectForm.apiKey })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "form closed by esc", func() bool { return sh.connectForm == nil })
	if len(st.savesSnapshot()) != 1 {
		t.Fatalf("esc saved the form: %+v", st.savesSnapshot())
	}
	if got := keyIn.Value(); got != "" {
		t.Fatalf("typed key survived esc in the input: %q", got)
	}
	waitForUI(t, app, "list reopened", func() bool { return sh.connectPanel != nil })
	if strings.Contains(uiText(t, app, sim), "sk-typed-KEY") {
		t.Fatal("typed key visible after esc")
	}
}

// zh: every fixed string of the form has a zh entry and the rendered form
// shows them (title, labels, placeholder, hint, buttons, error line, toast).
func TestConnectFormZhStrings(t *testing.T) {
	for _, key := range connectFormStrings {
		sh := &Shell{}
		sh.SetLanguage("zh")
		if got := sh.trUI(key); got == key {
			t.Errorf("zh translation missing for %q", key)
		}
	}
	sh, _, app, _ := connectTestShell(t, "zh", nil)
	openConnectFormIn(t, app, sh, connectKeyReq(false))
	if got := uiEval(t, app, func() string { return sh.connectForm.dlg.Title.Value }); got != "端点密钥" {
		t.Fatalf("zh title = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.connectForm.apiKey.Placeholder }); got != "••••（留空保留当前密钥）" {
		t.Fatalf("zh placeholder = %q", got)
	}
	if got := uiEval(t, app, func() string { return sh.connectForm.clearKey.Label }); got != "清除密钥：关" {
		t.Fatalf("zh toggle label = %q", got)
	}
	uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
	waitForUI(t, app, "saved", func() bool { return sh.connectForm == nil })
	if got := connectLastToast(sh); got != "已保存" {
		t.Fatalf("zh toast = %q", got)
	}
	// Validation message in zh.
	openConnectFormIn(t, app, sh, connectFormReq{mode: connectModeVendor, vendors: []string{"openai"}})
	uiEval(t, app, func() bool { sh.saveConnectForm(sh.connectForm); return true })
	if got := uiEval(t, app, func() string { return sh.connectFormErrorTextIn() }); got != "服务商 ID 不能为空。" {
		t.Fatalf("zh validation = %q", got)
	}
}

// connectFormStrings is every fixed string the form passes through trUI
// (labels, hints, titles, buttons, validation messages, toasts).
var connectFormStrings = []string{
	"Editing connections is unavailable in this session", "Editing", "new vendor", "new endpoint under %s",
	"New vendor", "Vendor key", "Endpoint key", "Base URL and protocol", "Limits", "Models", "Connection",
	"Vendor id (lowercase, e.g. openai, my-relay)", "Display name", "First endpoint name", "Endpoint name", "Protocol",
	"API key (optional)", "paste the API key; empty to skip", "Context window (0 = relay default)", "Max tokens (0 = relay default)",
	"API key", "paste the API key", "•••• (leave blank to keep current)", "Current key env var: %s",
	"Clear key: off", "Clear key: on", "Leave the key blank to keep the current one; Clear key removes it.",
	"Models (one id per line)", "r on the list replaces these with the discovered models; one id per line.",
	"ctrl+s save · esc cancel", "Save", "Cancel",
	"Vendor id is required.", "Vendor already exists.", "Endpoint name is required.", "Endpoint already exists.",
	"Unsupported protocol (use openai, openai-responses, anthropic, gemini, copilot or ollama).", "Base URL must be an http(s) URL.",
	"Context window must be a non-negative integer.", "Max tokens must be a non-negative integer.", "Enter at least one model id.",
	"Key removed - applies from the next request", "Key updated - applies from the next request", "Saved",
}

// connectFormState helpers used by the table: setSaveErr records the next
// host error.
func (st *connectTestState) setSaveErr(err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.saveErr = err
}

// ---- from zz_f4_n1_test.go ----

// F4 #6286 note (1): the "N queued" suffix used to be folded into the text
// BEFORE SetStatus stored statusRaw, so while a turn ran with a queued prompt
// the raw value was no longer a catalog key and a live /lang switch left the
// line in the old language. statusDisplay now renders the count at draw time
// over the raw key. The flow is the real one: two prompts queued behind a
// parked turn, the first turn released so the second starts with one still
// queued (the turn-start "Thinking…" line then carries the count), then the
// switch through SetLanguage (what /lang and the tunnel call) and through the
// /lang slash command itself, then the drain that must drop the suffix.
// Mutation: fold the suffix back into text before statusRaw is stored (the
// pre-F4 SetStatus) -> RED at the raw/value pairs below. F6: the suffix is a
// catalog key (statusQueuedSuffixKey) rendered per language at draw time, so
// every leg expects its catalog's suffix; English stays the pre-F6 sentence
// byte for byte. Reverting the suffix to the English sentence -> RED at the
// zh / ja / fr legs.
func TestQueuedStatusSuffixFollowsALiveLanguageSwitch(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	// Every turn parks on its own gate so each in-flight state (second
	// running with one queued, third running with none) is observable.
	gates := map[string]chan struct{}{
		"first":  make(chan struct{}),
		"second": make(chan struct{}),
		"third":  make(chan struct{}),
	}
	var rmu sync.Mutex
	released := map[string]bool{}
	letFinish := func(name string) {
		rmu.Lock()
		defer rmu.Unlock()
		if !released[name] {
			released[name] = true
			close(gates[name])
		}
	}
	letAllFinish := func() {
		for _, name := range []string{"first", "second", "third"} {
			letFinish(name)
		}
	}
	var mu sync.Mutex
	var prompts []string
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		mu.Lock()
		prompts = append(prompts, prompt)
		mu.Unlock()
		select {
		case <-gates[prompt]:
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}
	var persisted []string
	sh := New(Options{App: app, SessionName: "queued-lang", Backend: backend, Language: "zh",
		OnLanguageChange: func(lang string) error { persisted = append(persisted, lang); return nil }})
	stop := startRun(t, app)
	defer stop()
	// Deferred after stop, so it runs first: on a failure path the parked turns
	// must not keep the backend goroutine alive past Quit.
	defer letAllFinish()
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	typeAndEnter(sim, "first")
	waitForUI(t, app, "first turn running", func() bool { return sh.running })
	typeAndEnter(sim, "second")
	waitForUI(t, app, "second queued", func() bool { return sh.queuedCount() == 1 })
	typeAndEnter(sim, "third")
	waitForUI(t, app, "third queued", func() bool { return sh.queuedCount() == 2 })
	started := func(n int) func() bool {
		return func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(prompts) == n
		}
	}

	// The first turn ends; the second starts with the third still queued, so
	// the turn-start status renders with the live count.
	letFinish("first")
	waitForUI(t, app, "second turn running with one queued", func() bool {
		return started(2)() && sh.running && sh.queuedCount() == 1
	})
	const suffix = " \u00b7 1 queued"
	inLang := func(lang string) string {
		if lang == "en" {
			return suffix
		}
		return fmt.Sprintf(langCatalog(lang)[statusQueuedSuffixKey], 1)
	}
	type line struct{ raw, text string }
	read := func() line {
		return uiEval(t, app, func() line { return line{raw: sh.statusRaw, text: sh.statusText.Value} })
	}
	// In flight in zh: the catalog value with the count, the raw value still the key.
	if got, want := read(), (line{raw: "Thinking…", text: zhUIStrings["Thinking…"] + inLang("zh")}); got != want {
		t.Fatalf("second turn in flight in zh = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
	// The remote-approval projection hands out the rendered line, count included.
	if got, want := uiEval(t, app, func() string { _, st := sh.TunnelRunState(); return st }), zhUIStrings["Thinking…"]+inLang("zh"); got != want {
		t.Fatalf("TunnelRunState status in flight = %q, want %q", got, want)
	}
	if got := uiEval(t, app, func() bool { busy, _ := sh.TunnelRunState(); return busy }); !got {
		t.Fatalf("TunnelRunState busy = false while the second turn runs")
	}

	// The live switch (/lang and SetLanguageExternal both call SetLanguage on the
	// UI goroutine): the key re-translates and the count stays.
	uiEval(t, app, func() bool { sh.SetLanguage("ja"); return true })
	if got, want := read(), (line{raw: "Thinking…", text: jaUIStrings["Thinking…"] + inLang("ja")}); got != want {
		t.Fatalf("second turn after the switch to ja = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}

	// The /lang slash command itself: the switch, then its own status line,
	// still carries the count.
	typeAndEnter(sim, "/lang fr")
	waitForUI(t, app, "/lang fr applied", func() bool { return sh.language == "fr" })
	frLang := fmt.Sprintf(frUIStrings["Language: %s"], "fr")
	if got, want := read(), (line{raw: frLang, text: frLang + inLang("fr")}); got != want {
		t.Fatalf("status after /lang fr with one queued = raw %q / text %q, want %q and %q", got.raw, got.text, want.raw, want.text)
	}
	if got := uiEval(t, app, func() string { return persisted[len(persisted)-1] }); got != "fr" {
		t.Fatalf("/lang fr persisted %q, want fr", got)
	}

	// When the queue drains the suffix goes with it: the second turn ends, the
	// third starts with nothing behind it, and the line is a bare key.
	letFinish("second")
	waitForUI(t, app, "third turn running with an empty queue", func() bool {
		return started(3)() && sh.running && sh.queuedCount() == 0
	})
	if got, want := read(), (line{raw: "Thinking…", text: frUIStrings["Thinking…"]}); got != want {
		t.Fatalf("third turn in flight in fr = raw %q / text %q, want the key and %q with no suffix", got.raw, got.text, want.text)
	}
	letFinish("third")
	waitForUI(t, app, "third turn finished", func() bool { return !sh.running })
	if got, want := read(), (line{raw: "Ready", text: frUIStrings["Ready"]}); got != want {
		t.Fatalf("status after the run in fr = raw %q / text %q, want the key and %q", got.raw, got.text, want.text)
	}
}

// ---- from zz_im_prereview_test.go ----

// Guards of the WeChat login's lifetime that an adversarial pre-review found
// unpinned (PR #6221): a poll result that lands after the login ended, `a`
// while a run is in progress, and a login dropped while its QR request was in
// flight must all leave the shell alone.

// A poll result that arrives after the login ended (Esc, then the in-flight
// request returns "confirmed") must neither re-arm, close anything, nor hand
// a token to the host.
func TestIMWechatLoginIgnoresPollResultAfterEnd(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "dialog open", func() bool { return sh.qrDlg != nil })
	login := uiEval(t, app, func() *imWechatLoginState { return sh.imWechatLogin })
	if login == nil {
		t.Fatal("no login state while the dialog is up")
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "login ended", func() bool { return sh.qrDlg == nil && sh.imWechatLogin == nil })
	_, polls, confirms := st.snapshot()

	// The poll that was already in flight reports a confirmation.
	st.mu.Lock()
	st.statuses = []string{"confirmed"}
	st.mu.Unlock()
	uiEval(t, app, func() bool { sh.handleIMWechatPoll(login, "confirmed", "bot-token-1", nil); return true })
	time.Sleep(3 * imWechatPollInterval)
	if _, pollsAfter, confirmsAfter := st.snapshot(); len(pollsAfter) != len(polls) || len(confirmsAfter) != len(confirms) {
		t.Fatalf("polls/confirms after the login ended: %d/%d -> %d/%d; a late result must be ignored", len(polls), len(confirms), len(pollsAfter), len(confirmsAfter))
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil }) {
		t.Fatal("a late poll result must not reopen a dialog")
	}
}

// `a` while a run is in progress is refused with the running-guard toast and
// never reaches the host.
func TestIMWechatLoginRefusedWhileRunning(t *testing.T) {
	sh, sim, app, st := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	uiEval(t, app, func() bool { sh.running = true; return true })
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForUI(t, app, "guard toast", func() bool { return imBulkLastToast(sh) == "Run in progress · IM actions are read-only while running" })
	if qrCalls, polls, _ := st.snapshot(); len(qrCalls) != 0 || len(polls) != 0 {
		t.Fatalf("host calls while running: qr=%v poll=%v", qrCalls, polls)
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil || sh.imWechatLogin != nil }) {
		t.Fatal("no dialog and no login state may exist after the guard")
	}
}

// A login that is dropped while its QR request is in flight opens no dialog
// and arms no poll when the request finally returns.
func TestIMWechatLoginEndedBeforeRequestReturns(t *testing.T) {
	shortIMWechatPoll(t)
	release := make(chan struct{})
	requested := make(chan string, 1)
	polls := make(chan string, 1)
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-wechat", Backend: &fakeBackend{info: SessionInfo{WorkingDir: "/ws"}},
		IMProvider: func() []IMAdapterInfo {
			return []IMAdapterInfo{{Name: "wx-main", Platform: "wechat", Enabled: true, Status: "waiting_for_auth"}}
		},
		IMConfigProvider: func() []IMAdapterConfigInfo {
			return []IMAdapterConfigInfo{{Name: "wx-main", Platform: "wechat", Enabled: true}}
		},
		OnIMWechatQR: func(name string) (string, string, error) {
			requested <- name
			<-release
			return "https://weixin.qq.com/x/login-qr", "qr-token-1", nil
		},
		OnIMWechatPoll: func(name, token string) (string, string, error) {
			polls <- name + ":" + token
			return "wait", "", nil
		},
		OnIMWechatConfirm: func(name, botToken string) (string, error) { return "wechat", nil },
	})
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-wechat")
	typeAndEnter(sim, "/wechat")
	waitForUI(t, app, "wechat panel open", func() bool { return sh.imPanel != nil && sh.imPanel.sel != nil })
	uiEval(t, app, func() bool { app.Focus(sh.imPanel.sel.Node); return true })

	sim.InjectKey(tcell.KeyRune, 'a', 0)
	select {
	case name := <-requested:
		if name != "wx-main" {
			t.Fatalf("QR requested for %q, want wx-main", name)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the QR request never started")
	}
	// The login is dropped while the request is in flight (what a teardown or
	// a refused dialog does); then the request returns.
	uiEval(t, app, func() bool { sh.endIMWechatLogin(sh.imWechatLogin); return true })
	close(release)
	time.Sleep(3 * imWechatPollInterval)
	if uiEval(t, app, func() bool { return sh.qrDlg != nil || sh.imWechatLogin != nil }) {
		t.Fatal("a dropped login must not open a dialog when its request returns")
	}
	select {
	case p := <-polls:
		t.Fatalf("a dropped login polled: %v", p)
	case <-time.After(100 * time.Millisecond):
	}
}

// The host may have persisted a Nostr key and only failed to start the
// adapter: the one-time nsec is still shown (dialog + toast) before the error,
// because the keygen button disappears once a key exists.
func TestIMNostrKeygenShowsNsecWhenStartFails(t *testing.T) {
	sh, _, app, st := imNostrTestShell(t, "")
	uiEval(t, app, func() bool {
		sh.imForm.dlg.Close()
		sh.OpenIM()
		app.Focus(sh.imPanel.sel.Node)
		st.keygenErr = errors.New("saved, but adapter failed to start: dial: refused")
		return true
	})
	waitForUI(t, app, "unified panel open", func() bool { return sh.imPanel != nil && sh.imPanel.id == "im.panel" })
	uiEval(t, app, func() bool {
		n := sh.imPanel.buttons[0].Node
		n.EventFunc(n, &core.Event{Type: core.EventMouse, Mouse: core.MouseEvent{Action: core.MouseClick}})
		return true
	})
	waitForUI(t, app, "nsec shown despite the error", func() bool {
		_, keygens := st.snapshot()
		return len(keygens) == 1 && sh.qrDlg != nil
	})
	if got := qrDialogSubtitle(t, app, sh); got != "Generated key for nostr-bot — save this nsec: nsec1testsecret" {
		t.Fatalf("subtitle = %q, want the one-time nsec notice", got)
	}
	if got := imBulkLastToast(sh); got != "Nostr key generation failed: saved, but adapter failed to start: dial: refused" {
		t.Fatalf("toast = %q, want the start failure reported after the notice", got)
	}
}

// Same for the form save: the key is on disk, so the nsec is shown before the
// form reports the start failure.
func TestIMNostrSaveShowsNsecWhenStartFails(t *testing.T) {
	sh, sim, app, st := imNostrTestShell(t, "")
	uiEval(t, app, func() bool { st.saveErr = errors.New("saved, but adapter failed to start: dial: refused"); return true })
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "save answered", func() bool {
		saved, _ := st.snapshot()
		return len(saved) == 1
	})
	waitForUI(t, app, "nsec shown despite the error", func() bool { return sh.qrDlg != nil })
	if got := qrDialogSubtitle(t, app, sh); got != "Generated key for nostr-bot — save this nsec: nsec1testsecret" {
		t.Fatalf("subtitle = %q, want the one-time nsec notice", got)
	}
	waitForUI(t, app, "form reports the error", func() bool { return sh.imForm != nil && sh.imForm.errText.Value != "" })
}

// closeQRDialog pops only when the QR dialog is the top route: a questionnaire
// pushed above it during a login stays (closing it would auto-deny) and the
// QR dialog is closed directly.
func TestCloseQRDialogKeepsRouteAbove(t *testing.T) {
	sh, _, app, _ := imWechatLoginTestShell(t, "", IMAdapterConfigInfo{Name: "wx-main", Platform: "wechat", Enabled: true})
	uiEval(t, app, func() bool { sh.OpenQRDialog("qr test", "", "QR-LINE", ""); return true })
	waitForUI(t, app, "qr dialog open", func() bool { return sh.qrDlg != nil })
	uiEval(t, app, func() bool {
		above := widgets.NewDialog(widgets.DialogOptions{ID: "ask", Title: "Question", Width: 40})
		r := route.Route{Kind: route.Dialog, ID: "ask.1"}
		sh.nav.Bind(r, opentui.ViewBinding{Node: above.Root, Focus: above.Root, Modal: true, Close: above.Close})
		sh.nav.Push(r)
		return true
	})
	uiEval(t, app, func() bool { sh.closeQRDialog(); return true })
	topID := uiEval(t, app, func() string {
		if r, ok := sh.nav.Top(); ok {
			return r.ID
		}
		return ""
	})
	if topID != "ask.1" {
		t.Fatalf("top route after closeQRDialog = %q, want the questionnaire kept", topID)
	}
	if uiEval(t, app, func() bool { return sh.qrDlg != nil }) {
		t.Fatal("the QR dialog must be closed directly when it is not the top route")
	}
}

// ---- from zz_l2b_g_test.go ----

// L2b g (#6252): "Switched to <name>" and "Switch failed: <err>" are single
// catalog sentences with a placeholder, so a zh shell reads "已切换到 alpha"
// / "切换失败：boom" - the toast, and the mobile projection line that mirrors
// the toast - in the translator's word order instead of an English label with
// a value glued on.
func TestSwitchedToToastLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	fail := false
	var projected []string
	sh := New(Options{
		App: app, SessionName: "switched-zh", Backend: &fakeBackend{}, Language: "zh",
		OnWorkspaceSelect: func(string) error {
			mu.Lock()
			defer mu.Unlock()
			if fail {
				return errors.New("boom")
			}
			return nil
		},
	})
	sh.SetSystemRowSink(func(text string) {
		mu.Lock()
		defer mu.Unlock()
		projected = append(projected, text)
	})
	startRun(t, app)
	waitStripped(t, app, sim, zhUIStrings["Ask a question or describe a task"])

	uiEval(t, app, func() bool { sh.switchWorkspace("/ws/alpha"); return true })
	want := fmt.Sprintf(zhUIStrings["Switched to %s"], "alpha")
	if want != "已切换到 alpha" {
		t.Fatalf("zh Switched to %%s drifted from the pinned sentence: %q", want)
	}
	if got := lastToastText(sh); got != want {
		t.Errorf("toast after the switch = %q, want %q", got, want)
	}
	mu.Lock()
	got := append([]string(nil), projected...)
	mu.Unlock()
	if len(got) != 1 || got[0] != want {
		t.Errorf("projected system lines = %q, want [%q]", got, want)
	}

	mu.Lock()
	fail = true
	mu.Unlock()
	uiEval(t, app, func() bool { sh.switchWorkspace("/ws/beta"); return true })
	wantFail := fmt.Sprintf(zhUIStrings["Switch failed: %s"], "boom")
	if wantFail == "Switch failed: boom" {
		t.Fatalf("zh Switch failed: %%s is untranslated: %q", wantFail)
	}
	if got := lastToastText(sh); got != wantFail {
		t.Errorf("toast after the failure = %q, want %q", got, wantFail)
	}
}

// L2b f6: the ko catalog speaks 합니다체 / 하십시오 throughout ("다시
// 시도하십시오", "먼저 세션을 여십시오"); a value ending in a 해요체 ending
// mixes registers on one screen (the login-timeout line and the four "switch
// with /model first" refusals used to end in "하세요"). Every sentence of a
// value is checked (the /lang confirmation carries a parenthetical after its
// full stop) against every 해요체 ending, so "...전환했어요. (일부 ...)" and
// "...전환했어요)" are caught as well: sentence closers are trimmed from the
// end of each segment before the suffix check.
func TestKOCatalogUsesFormalImperative(t *testing.T) {
	for _, offence := range koCatalogHaeYoChe(koUIStrings) {
		t.Error(offence)
	}
}

// koOffence is one sentence of a Korean UI string that ends in a 해요체
// ending: the segment and the ending it was caught by.
type koOffence struct{ seg, suffix string }

// koHaeYoChe lists the sentences of a Korean UI string that end in a 해요체
// ending - every one of them, in sentence order, as main's loop reported
// them (the F1 refactor returned on the first, so a value that mixed the
// register twice was fixed in two rounds). Sentences split on ". ! ?". The
// closers trimmed from a segment's end are the half-width and full-width
// brackets and quotes and the CJK brackets: "...전환했어요)" and
// "...해제했어요）" are offences too (L2b F1 NB5: the cutset lacked the
// full-width ）］｝, so a value ending in a full-width paren evaded the pin).
// The endings are the plain 어요 / 아요 / 여요 / 해요 and the generic -(으)세요,
// which covers 하세요 / 보세요 / 주세요 / 가세요 / 오세요 / 이세요 and any stem the
// old enumerated list did not name ("누르세요"); the 합니다체 forms end in
// 십시오 / 습니다 and never in 세요, so the generic suffix raises no false
// positive.
func koHaeYoChe(v string) []koOffence {
	sentenceEnd := func(r rune) bool { return r == '.' || r == '!' || r == '?' }
	const closers = ")]})〕』」》”’\"\\ ）］｝"
	var offences []koOffence
	for _, s := range strings.FieldsFunc(v, sentenceEnd) {
		s = strings.TrimRight(strings.TrimSpace(s), closers)
		for _, suffix := range []string{"어요", "아요", "여요", "해요", "세요"} {
			if strings.HasSuffix(s, suffix) {
				offences = append(offences, koOffence{seg: s, suffix: suffix})
				break
			}
		}
	}
	return offences
}

// koCatalogHaeYoChe lists the 해요체 endings in a Korean catalog: one line
// per offending sentence, in the pin's wording, sorted so the report is
// stable.
func koCatalogHaeYoChe(cat map[string]string) []string {
	var offences []string
	for k, v := range cat {
		for _, o := range koHaeYoChe(v) {
			offences = append(offences, fmt.Sprintf("ko %q = %q ends a sentence in the 해요체 %q (%q); use the 합니다체 form", k, v, o.suffix, o.seg))
		}
	}
	sort.Strings(offences)
	return offences
}

// TestKOCatalogPinClosersAndSeuyoForms pins the pin itself (L2b F1 NB5): the
// full-width closers ）］｝ are trimmed, every -(으)세요 form is an offence
// through the generic 세요 suffix - the ones the old list named and the ones
// it did not - the plain 어요 / 아요 / 여요 / 해요 stay, and the 합니다체 forms
// pass even behind a full-width closer. Each case runs through the catalog
// loop the real pin uses, so a one-entry catalog stands in for a value that
// slips into koUIStrings; the report carries one line per offending sentence,
// each naming its ending, and a value with two 해요체 sentences names both
// segments (L2b F2: the F1 refactor reported the first one only). Mutations:
// drop ）］｝ from the cutset -> the three full-width cases RED; replace 세요
// with the old enumerated list -> "누르세요" RED; drop the 세요 check ->
// "보세요" and "누르세요" RED; return on the first offence -> the two-sentence
// case reports 1 offence, want 2.
func TestKOCatalogPinClosersAndSeuyoForms(t *testing.T) {
	for _, tc := range []struct {
		name, value string
		endings     []string // the 해요체 ending of each offending sentence; nil = the value passes
	}{
		{"full-width paren closer", "설정을 해제했어요）", []string{"어요"}},
		{"full-width bracket closer", "설정을 해제했어요］", []string{"어요"}},
		{"full-width brace closer", "설정을 해제했어요｝", []string{"어요"}},
		{"half-width paren closer", "전환했어요)", []string{"어요"}},
		{"parenthetical after the full stop", "전환했어요. (일부 세션은 제외)", []string{"어요"}},
		{"two 해요체 sentences in one value", "먼저 로그인하세요. 전환했어요)", []string{"세요", "어요"}},
		{"아요", "취소됐아요", []string{"아요"}},
		{"여요", "그렇게 하여요", []string{"여요"}},
		{"해요", "완료해요", []string{"해요"}},
		{"하세요", "먼저 로그인하세요", []string{"세요"}},
		{"보세요", "도움말을 보세요", []string{"세요"}},
		{"-(으)세요 the old list did not name", "Enter를 누르세요", []string{"세요"}},
		{"-(으)세요 behind a full-width paren", "저장하세요）", []string{"세요"}},
		{"합니다체 imperative", "먼저 세션을 여십시오", nil},
		{"합니다체 declarative", "전환했습니다", nil},
		{"합니다체 behind a full-width paren", "해제했습니다）", nil},
		{"합니다체 with a parenthetical", "전환했습니다. (일부 세션은 제외)", nil},
		{"noun phrase", "API 키", nil},
		{"합니다체 in a longer sentence", "변경 사항을 기록합니다", nil},
	} {
		got := koCatalogHaeYoChe(map[string]string{"k": tc.value})
		report := strings.Join(got, "\n")
		if len(got) != len(tc.endings) {
			t.Errorf("%s: %q reported %d offences, want %d:\n%s", tc.name, tc.value, len(got), len(tc.endings), report)
			continue
		}
		for _, ending := range tc.endings {
			if !strings.Contains(report, "해요체 "+strconv.Quote(ending)) {
				t.Errorf("%s: %q reported %q, want the ending %q", tc.name, tc.value, report, ending)
			}
		}
		if tc.name == "two 해요체 sentences in one value" {
			for _, seg := range []string{"먼저 로그인하세요", "전환했어요"} {
				if !strings.Contains(report, "("+strconv.Quote(seg)+")") {
					t.Errorf("%s: %q reported %q, want the segment %q named", tc.name, tc.value, report, seg)
				}
			}
		}
	}
}

// ---- from zz_line_emitter_helper_test.go ----

// lineEmitterLines / lineEmitterInterval are the stream
// TestPausedRowCountsLinesFromRealRunCommandPayloads asks the helper for:
// the 300 lines at 10 ms per line the bash `for i in $(seq 1 300)` loop used
// to produce.
const (
	lineEmitterLines    = 300
	lineEmitterInterval = "10ms"
)

// TestHelperEmitLines is the line emitter behind
// TestPausedRowCountsLinesFromRealRunCommandPayloads (the os.Args[0]
// helper-process pattern, like TestHelperFakeMCPServerProcess in
// agentruntime). Re-run as
//
//	'<test binary>' '-test.run=^TestHelperEmitLines$' -- <n> <interval>
//
// it prints line-1..line-<n>, sleeping <interval> between lines, and exits
// before the testing framework can add its own trailing "PASS" line - the
// stream's newline count is the contract under test. RunCommand's input has
// no env field, so the `--` args are the guard; a plain `go test` run leaves
// this a no-op. Emitting from the binary instead of
// `for i in $(seq 1 300); do echo line-$i; sleep 0.01; done` keeps the
// fixture off POSIX shell syntax, which the PowerShell runner on Windows
// rejects (parse error -> IsError before the first window).
func TestHelperEmitLines(t *testing.T) {
	var rest []string
	for i, a := range os.Args {
		if a == "--" {
			rest = os.Args[i+1:]
			break
		}
	}
	if len(rest) == 0 {
		return
	}
	n, err := strconv.Atoi(rest[0])
	if err != nil || n < 0 {
		os.Exit(2)
	}
	interval := 10 * time.Millisecond
	if len(rest) > 1 {
		if interval, err = time.ParseDuration(rest[1]); err != nil {
			os.Exit(2)
		}
	}
	for i := 1; i <= n; i++ {
		fmt.Println("line-" + strconv.Itoa(i))
		if i < n {
			time.Sleep(interval)
		}
	}
	os.Exit(0)
}

// ---- from zz_mcp_oauth_host_i18n_test.go ----

// mcpOAuthHostTexts are the sentences cmd/ggcode/tui2_mcp_oauth.go maps
// OAuth failures (and login preconditions) to. The panel shows them through
// the failed state and the toast via trUI, so every one needs a zh entry -
// and the cmd/ggcode mapping table test pins the same literals.
var mcpOAuthHostTexts = []string{
	"Device code expired, please try again",
	"Authorization was denied",
	"This server does not support dynamic client registration and no client_id is configured; set oauth_client_id in your MCP server config",
	"This server does not advertise a device authorization endpoint",
	"This server does not support dynamic client registration",
	"No OAuth authorization server was found for this MCP server",
	"Dynamic client registration was refused by the authorization server",
	"OAuth discovery is incomplete; reconnect and try again",
	"Could not start the local OAuth callback listener",
	"The authorization server rejected the request",
	"Timed out waiting for authorization",
	"This server is not waiting for a login",
	"MCP server not found for reconnect",
	"MCP runtime unavailable",
}

func TestMCPOAuthHostTextsHaveChinese(t *testing.T) {
	for _, text := range mcpOAuthHostTexts {
		zh, ok := zhUIStrings[text]
		if !ok || strings.TrimSpace(zh) == "" {
			t.Errorf("host text %q has no zh entry", text)
			continue
		}
		if zh == text {
			t.Errorf("host text %q: zh entry is the English text", text)
		}
		if !strings.ContainsFunc(zh, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			t.Errorf("host text %q: zh entry %q has no Chinese", text, zh)
		}
		if strings.ContainsAny(text, "%") {
			t.Errorf("host text %q must be a fixed sentence (no verbs) so trUI can look it up", text)
		}
	}
}
