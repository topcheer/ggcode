package tui2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/hooks"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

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
