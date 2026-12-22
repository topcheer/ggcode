package main

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/session"
)

// plainOnboardScript feeds the wizard fixed answers; out collects what it
// printed so the prompts can be asserted too.
func plainOnboardScript(t *testing.T, answers string) (*config.Config, *bytes.Buffer, *onboardOutcome, error) {
	t.Helper()
	cfg, _ := nativeOnboardTestConfig(t)
	var out bytes.Buffer
	outcome, err := runPlainOnboard(cfg, bufio.NewReader(strings.NewReader(answers)), &out)
	return cfg, &out, outcome, err
}

// TestRunPlainOnboardPresetDefaults: Enter everywhere keeps the defaults -
// first language, first vendor, its default endpoint and model, supervised,
// A2A on - the shape the Bubble Tea wizard produces for the same answers.
func TestRunPlainOnboardPresetDefaults(t *testing.T) {
	presets := config.VendorPresets()
	if len(presets) == 0 {
		t.Fatal("no vendor presets")
	}
	// The test config starts on a preset vendor, so Enter keeps it.
	cfg0, _ := nativeOnboardTestConfig(t)
	preset := presets[0]
	for _, p := range presets {
		if p.ID == cfg0.Vendor {
			preset = p
		}
	}
	_, out, got, err := plainOnboardScript(t, strings.Repeat("\n", 7))
	if err != nil {
		t.Fatalf("runPlainOnboard: %v", err)
	}
	wantEndpoint := preset.DefaultEndpoint
	if wantEndpoint == "" {
		wantEndpoint = preset.Endpoints[0].ID
	}
	if got.VendorID != preset.ID || got.EndpointID != wantEndpoint {
		t.Fatalf("vendor/endpoint = %q/%q, want %q/%q", got.VendorID, got.EndpointID, preset.ID, wantEndpoint)
	}
	if got.Language != "en" || got.Mode != "supervised" || !got.A2A || got.APIKey != "" {
		t.Fatalf("defaults = lang:%q mode:%q a2a:%v key:%q", got.Language, got.Mode, got.A2A, got.APIKey)
	}
	if got.Model == "" {
		t.Fatal("model must default to the preset's")
	}
	if !strings.Contains(out.String(), "ggcode setup") || !strings.Contains(out.String(), "Permission mode") {
		t.Fatalf("prompts missing from the transcript:\n%s", out.String())
	}
}

// TestRunPlainOnboardPickByNumberAndName mixes the two answer styles the
// menu accepts and checks the choices land in the outcome: language and
// vendor by number, mode and A2A by word, the rest by Enter.
func TestRunPlainOnboardPickByNumberAndName(t *testing.T) {
	presets := config.VendorPresets()
	if len(presets) < 2 {
		t.Skip("need two vendor presets")
	}
	second := presets[1]
	answers := "2\n2\n\n\n\nbypass\nn\n"
	_, _, got, err := plainOnboardScript(t, answers)
	if err != nil {
		t.Fatalf("runPlainOnboard: %v", err)
	}
	if got.Language != "zh-CN" {
		t.Fatalf("language = %q, want zh-CN", got.Language)
	}
	if got.VendorID != second.ID {
		t.Fatalf("vendor = %q, want %q", got.VendorID, second.ID)
	}
	if got.Mode != "bypass" || got.A2A {
		t.Fatalf("mode/a2a = %q/%v, want bypass/false", got.Mode, got.A2A)
	}
}

// TestRunPlainOnboardCustomProvider walks the custom-provider branch: the
// entry after the presets, protocol by number, then free-text fields.
func TestRunPlainOnboardCustomProvider(t *testing.T) {
	n := len(config.VendorPresets())
	answers := strings.Repeat("\n", 1) + // language
		itoa(n+1) + "\n" + // provider: custom
		"2\n" + // protocol: anthropic
		"Acme AI\nhttps://api.acme.test\nsk-acme\nacme-1\n\n" // name, url, key, model, mode
	_, _, got, err := plainOnboardScript(t, answers)
	if err != nil {
		t.Fatalf("runPlainOnboard: %v", err)
	}
	cp := got.CustomProvider
	if cp == nil {
		t.Fatal("custom provider not selected")
	}
	if cp.Name != "Acme AI" || cp.Protocol != "anthropic" || cp.BaseURL != "https://api.acme.test" || cp.APIKey != "sk-acme" || cp.Model != "acme-1" {
		t.Fatalf("custom provider = %#v", cp)
	}
	if got.VendorID != "" || got.Mode != "supervised" || !got.A2A {
		t.Fatalf("outcome = vendor:%q mode:%q a2a:%v", got.VendorID, got.Mode, got.A2A)
	}
}

// TestRunPlainOnboardCancelAtProvider: q anywhere is the cancelled sentinel,
// not a half-filled outcome.
func TestRunPlainOnboardCancelAtProvider(t *testing.T) {
	_, _, got, err := plainOnboardScript(t, "\nq\n")
	if got != nil || !errors.Is(err, plainOnboardCancelled) {
		t.Fatalf("cancel = (%v, %v), want (nil, cancelled)", got, err)
	}
}

// TestRunPlainOnboardClosedStdinWithoutDefault: EOF on a required free-text
// answer is an error, so a closed stdin cannot spin the prompt loop.
func TestRunPlainOnboardClosedStdinWithoutDefault(t *testing.T) {
	n := len(config.VendorPresets())
	_, _, got, err := plainOnboardScript(t, "\n"+itoa(n+1)+"\n\n") // custom: protocol default, then EOF at the name
	_ = got
	if err == nil {
		t.Fatal("EOF at a required answer must be an error")
	}
}

// TestPlainOnboardChooseRetriesOnBadInput: out-of-range numbers and text
// that matches nothing re-prompt; the option's name selects it.
func TestPlainOnboardChooseRetriesOnBadInput(t *testing.T) {
	var out bytes.Buffer
	in := bufio.NewReader(strings.NewReader("99\nnope\nAnthropic\n"))
	idx, ok, err := plainOnboardChoose(in, &out, "Protocol", []string{"OpenAI - openai", "Anthropic - anthropic"}, 0)
	if err != nil || !ok {
		t.Fatalf("choose = (%v, %v)", ok, err)
	}
	if idx != 1 {
		t.Fatalf("idx = %d, want 1", idx)
	}
	if !strings.Contains(out.String(), "Enter a number between 1 and 2") || !strings.Contains(out.String(), "Not an option") {
		t.Fatalf("retry hints missing:\n%s", out.String())
	}
}

// TestRunPlainOnboardAndRestartAppliesAndReexecs is the dumb-terminal first
// run end to end: the wizard's answers are written to the config and the
// original argv is re-exec'd, exactly like the screen wizards.
func TestRunPlainOnboardAndRestartAppliesAndReexecs(t *testing.T) {
	cfg, _ := nativeOnboardTestConfig(t)
	origExec, origIn, origOut := onboardReexec, plainOnboardStdin, plainOnboardStdout
	t.Cleanup(func() { onboardReexec, plainOnboardStdin, plainOnboardStdout = origExec, origIn, origOut })
	var argv []string
	onboardReexec = func(_ string, a []string, _ []string) error { argv = a; return nil }
	before, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load before: %v", err)
	}
	// Enter everywhere keeps the existing key, and the wizard only clears the
	// first-run marker when a usable key exists (persistOnboardOutcome): pin
	// the key so the assertion does not depend on the developer's exported
	// ZAI_API_KEY (CI has none - review note).
	t.Setenv("ZAI_API_KEY", "sk-test-onboard-key-000")
	plainOnboardStdin = strings.NewReader(strings.Repeat("\n", 10))
	var out bytes.Buffer
	plainOnboardStdout = &out

	if err := runPlainOnboardAndRestart(cfg, true); err != nil {
		t.Fatalf("runPlainOnboardAndRestart: %v", err)
	}
	if argv == nil {
		t.Fatal("the automatic first-run path must re-exec the original argv")
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// Enter everywhere keeps the config's current preset vendor and writes a
	// model; the first-run marker is cleared (review note: the old assertion
	// compared the reloaded file with itself).
	if reloaded.Vendor != before.Vendor || reloaded.Model == "" {
		t.Fatalf("reloaded = vendor:%q model:%q (before: vendor %q)", reloaded.Vendor, reloaded.Model, before.Vendor)
	}
	if reloaded.OnboardIncomplete {
		t.Fatalf("the first-run marker must be cleared by the wizard")
	}
}

// TestPickResumeSessionPlainListsGroupsAndResumesByNumber: the text picker
// shows the current workspace first, numbers run across both groups, and
// Enter / q start a new session.
func TestPickResumeSessionPlainListsGroupsAndResumesByNumber(t *testing.T) {
	dir := t.TempDir()
	wd, _ := plainPickerWorkspace(t)
	store := &plainPickerStore{sessions: []*session.Session{
		{ID: "cur-1", Title: "Tidy imports", Workspace: wd, UpdatedAt: time.Now()},
		{ID: "oth-1", Title: "", Workspace: dir, UpdatedAt: time.Now()},
	}}
	var out bytes.Buffer
	id, err := pickResumeSessionPlain(store, wd, bufio.NewReader(strings.NewReader("2\n")), &out)
	if err != nil {
		t.Fatalf("pickResumeSessionPlain: %v", err)
	}
	if id != "oth-1" {
		t.Fatalf("picked %q, want oth-1", id)
	}
	listed := out.String()
	if !strings.Contains(listed, "Current workspace (1)") || !strings.Contains(listed, "Other workspaces (1)") ||
		!strings.Contains(listed, "Untitled session") || !strings.Contains(listed, "Tidy imports") {
		t.Fatalf("listing missing groups/titles:\n%s", listed)
	}
	if strings.Index(listed, "Tidy imports") > strings.Index(listed, "Untitled session") {
		t.Fatalf("current workspace must be listed first:\n%s", listed)
	}

	for name, answers := range map[string]string{"enter": "\n", "q": "q\n"} {
		out.Reset()
		id, err := pickResumeSessionPlain(store, wd, bufio.NewReader(strings.NewReader(answers)), &out)
		if err != nil || id != "" {
			t.Fatalf("%s: picked (%q, %v), want a new session", name, id, err)
		}
	}
}

// TestPickResumeSessionPlainRetriesOnBadNumber: a number outside the list
// re-prompts instead of resuming something else.
func TestPickResumeSessionPlainRetriesOnBadNumber(t *testing.T) {
	wd, _ := plainPickerWorkspace(t)
	store := &plainPickerStore{sessions: []*session.Session{{ID: "s-1", Title: "one", Workspace: wd}}}
	var out bytes.Buffer
	id, err := pickResumeSessionPlain(store, wd, bufio.NewReader(strings.NewReader("7\n1\n")), &out)
	if err != nil || id != "s-1" {
		t.Fatalf("picked (%q, %v), want s-1", id, err)
	}
	if !strings.Contains(out.String(), "Enter a number between 1 and 1") {
		t.Fatalf("retry hint missing:\n%s", out.String())
	}
}

// TestPickResumeSessionPlainEOFStartsNew: a closed stdin on the picker is
// "start a new session", like Enter and q (review note).
func TestPickResumeSessionPlainEOFStartsNew(t *testing.T) {
	wd, _ := plainPickerWorkspace(t)
	store := &plainPickerStore{sessions: []*session.Session{{ID: "s-1", Title: "one", Workspace: wd}}}
	var out bytes.Buffer
	id, err := pickResumeSessionPlain(store, wd, bufio.NewReader(strings.NewReader("")), &out)
	if err != nil || id != "" {
		t.Fatalf("closed stdin picked (%q, %v), want a new session", id, err)
	}
}

// TestPickResumeSessionPlainEmptyStoreStartsNew: nothing to list, nothing
// asked.
func TestPickResumeSessionPlainEmptyStoreStartsNew(t *testing.T) {
	wd, _ := plainPickerWorkspace(t)
	var out bytes.Buffer
	id, err := pickResumeSessionPlain(&plainPickerStore{}, wd, bufio.NewReader(strings.NewReader("")), &out)
	if err != nil || id != "" {
		t.Fatalf("picked (%q, %v), want a new session", id, err)
	}
	if strings.Contains(out.String(), "Resume which session") {
		t.Fatalf("must not prompt on an empty store:\n%s", out.String())
	}
}

// plainPickerStore is an in-memory session.Store; only List is ever called
// by the picker (the rest of the interface stays on the nil embed).
type plainPickerStore struct {
	session.Store
	sessions []*session.Session
}

func (s *plainPickerStore) List() ([]*session.Session, error) { return s.sessions, nil }

func plainPickerWorkspace(t *testing.T) (string, string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return wd, wd
}

func itoa(n int) string { return strconv.Itoa(n) }

// TestRunPlainOnboardTypedModelId: the model step takes a model id that is
// not on the list.
func TestRunPlainOnboardTypedModelId(t *testing.T) {
	_, _, got, err := plainOnboardScript(t, "\n\n\n\nmy-model-x\n\n\n")
	if err != nil {
		t.Fatalf("runPlainOnboard: %v", err)
	}
	if got.Model != "my-model-x" {
		t.Fatalf("model = %q, want my-model-x", got.Model)
	}
}

// TestRunPlainOnboardNeverPrintsLiteralKeyHint: a vendor shipped with a
// literal key has that key as its APIKeyEnvHint; the key prompt must show
// the display name (or env var name) only, and the typed key must never be
// printed back. The script reaches the key prompt of a literal-hint vendor
// and types a key (review B2: the old script cancelled at the provider menu
// and never reached the prompt it was asserting about).
func TestRunPlainOnboardNeverPrintsLiteralKeyHint(t *testing.T) {
	var literal *config.VendorPreset
	for i := range config.VendorPresets() {
		p := config.VendorPresets()[i]
		hint := strings.TrimSpace(p.APIKeyEnvHint)
		if p.NeedsAPIKey && len(hint) >= 8 && !plainOnboardLooksLikeEnvName(hint) {
			literal = &p
			break
		}
	}
	if literal == nil {
		t.Skip("no vendor preset ships a literal key hint")
	}
	typed := "sk-typed-SECRET-key-12345"
	// Model discovery must not leave the machine: a dead proxy fails it at
	// once and the wizard falls back to the preset list.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:9")
	answers := "1\n" + literal.DisplayName + "\n" + typed + "\n\n\n\n\n"
	_, out, got, err := plainOnboardScript(t, answers)
	if err != nil {
		t.Fatalf("runPlainOnboard: %v\ntranscript:\n%s", err, out.String())
	}
	transcript := out.String()
	if !strings.Contains(transcript, "API key") {
		t.Fatalf("the script must reach the key prompt:\n%s", transcript)
	}
	if got.APIKey != typed {
		t.Fatalf("typed key must be taken as the provider key, got %q", got.APIKey)
	}
	if strings.Contains(transcript, literal.APIKeyEnvHint) {
		t.Fatalf("vendor %s: the literal key hint leaked into the wizard output", literal.ID)
	}
	if strings.Contains(transcript, typed) {
		t.Fatalf("the typed key leaked into the wizard output")
	}
}
