// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// ---- from zz_issue2239_test.go ----

type stopSeqStubProvider struct {
	mu       sync.Mutex
	seqs     []string
	sets     [][]string
	override *provider.SamplingOverride
}

func (s *stopSeqStubProvider) Name() string { return "stub" }

func (s *stopSeqStubProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {

	s.mu.Lock()
	live := s.seqs
	if s.override != nil && len(s.override.StopSequences) > 0 {
		live = s.override.StopSequences
	}
	s.sets = append(s.sets, append([]string(nil), live...))
	s.mu.Unlock()
	return &provider.ChatResponse{
		Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("ok")}},
	}, nil
}
func (s *stopSeqStubProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	ch := make(chan provider.StreamEvent)
	close(ch)
	return ch, nil
}

func (s *stopSeqStubProvider) CountTokens(ctx context.Context, messages []provider.Message) (int, error) {
	return 1, nil
}

func (s *stopSeqStubProvider) SetStopSequences(seqs []string) { s.seqs = seqs }

func (s *stopSeqStubProvider) SetSamplingOverride(o *provider.SamplingOverride) { s.override = o }
func (s *stopSeqStubProvider) SamplingOverride() *provider.SamplingOverride     { return s.override }
func (s *stopSeqStubProvider) StopSequences() []string                          { return s.seqs }

func TestIssue2239StopSequencesReachProviderAndRestore(t *testing.T) {
	stub := &stopSeqStubProvider{seqs: []string{"PREV"}}
	params := mcp.SamplingParams{
		SystemPrompt:  "sys",
		MaxTokens:     100,
		StopSequences: []string{"END", "\n\nUSER:"},
		Messages: []mcp.SamplingMessage{
			{Role: "user", Content: mcp.SamplingContent{Type: "text", Text: "hi"}},
		},
	}
	if _, err := mcpSamplingHandlerWith(context.Background(), params, stub); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if len(stub.sets) != 1 || len(stub.sets[0]) != 2 || stub.sets[0][0] != "END" {
		t.Fatalf("chat must see the request stop sequences, got %v", stub.sets)
	}
	if got := stub.StopSequences(); len(got) != 1 || got[0] != "PREV" {
		t.Fatalf("previous sequences must be restored, got %v", got)
	}
	if o := stub.SamplingOverride(); o != nil {
		t.Fatalf("override pointer must be restored to its previous value, got %+v", o)
	}
}

func TestIssue2239NoSequencesLeavesProviderUntouched(t *testing.T) {
	stub := &stopSeqStubProvider{seqs: []string{"PREV"}}
	params := mcp.SamplingParams{
		Messages: []mcp.SamplingMessage{{Role: "user", Content: mcp.SamplingContent{Type: "text", Text: "hi"}}},
	}
	if _, err := mcpSamplingHandlerWith(context.Background(), params, stub); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if len(stub.sets) != 1 && stub.sets[0] != nil {

	}
	if got := stub.StopSequences(); len(got) != 1 || got[0] != "PREV" {
		t.Fatalf("empty request must not touch provider sequences, got %v", got)
	}
}

var _ = json.RawMessage{}

// ---- from zz_issue2283_test.go ----

func TestIssue2283MimelessImageDefaults(t *testing.T) {

	msg := mcp.SamplingMessage{
		Role: "user",
		Content: mcp.SamplingContent{
			Type: "image",
			Data: "aGVsbG8=",
		},
	}
	mime := msg.Content.MIMEType
	if mime == "" {
		mime = "image/png"
	}
	block := provider.ImageBlock(mime, msg.Content.Data)
	if block.ImageMIME != "image/png" {
		t.Errorf("empty MIMEType must default to image/png, got %q", block.ImageMIME)
	}

	block2 := provider.ImageBlock("image/webp", msg.Content.Data)
	if block2.ImageMIME != "image/webp" {
		t.Errorf("explicit MIMEType must pass through, got %q", block2.ImageMIME)
	}
	if !strings.EqualFold(block.Type, "image") {
		t.Errorf("block type must be image, got %q", block.Type)
	}
}

// ---- from zz_issue2689_test.go ----

func TestIssue2689_TeardownKeepsNewlyAttachedBroker(t *testing.T) {
	h := NewTunnelHost()
	newBroker := &tunnel.Broker{}
	h.onlineBroker = newBroker

	oldRef := &tunnelSessionRef{}

	h.teardownShareRef(oldRef, nil)

	h.mu.Lock()
	got := h.onlineBroker
	h.mu.Unlock()
	if got != newBroker {
		t.Fatal("teardown of the OLD share cleared the NEWLY attached broker (#2689): recordEvent forwarding severed")
	}
}

func TestIssue2689_TeardownDetachesWhenStillOldBroker(t *testing.T) {
	h := NewTunnelHost()
	h.onlineBroker = nil
	oldRef := &tunnelSessionRef{}

	h.teardownShareRef(oldRef, nil)

	h.mu.Lock()
	got := h.onlineBroker
	h.mu.Unlock()
	if got != nil {
		t.Fatalf("expected onlineBroker cleared, got %v", got)
	}
}

// ---- from zz_issue3064_test.go ----

func TestIssue3064_DiffChangedDetectsDeletion(t *testing.T) {
	base := map[string]fileFingerprint{
		"a.txt": {mtime: time.Unix(1, 0), size: 10},
		"b.txt": {mtime: time.Unix(1, 0), size: 20},
	}
	cur := map[string]fileFingerprint{

		"b.txt": {mtime: time.Unix(2, 0), size: 99},
	}
	changed := diffChanged(base, cur)
	if !changed["a.txt"] {
		t.Error("deleted path (baseline-only) not detected as changed")
	}
	if !changed["b.txt"] {
		t.Error("modified path not detected as changed")
	}
	if len(changed) != 2 {
		t.Errorf("changed = %v, want exactly a.txt+b.txt", changed)
	}
}

func TestIssue3064_DeletedFileFires(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "gone.txt")
	if err := os.WriteFile(file, []byte("rotate me"), 0o644); err != nil {
		t.Fatal(err)
	}
	fired := make(chan string, 2)
	trig := newTestWatch(dir, "gone.txt", "logs rotated: {files}", 3600, func(p string, q bool) { fired <- p })
	trig.Start()
	defer trig.Stop()

	time.Sleep(80 * time.Millisecond)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-fired:
		if !strings.Contains(p, "gone.txt") {
			t.Errorf("fired prompt missing deleted path: %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deletion of watched file never fired (#3064 V1)")
	}
	select {
	case p := <-fired:
		t.Fatalf("duplicate fire for one deletion: %q", p)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestIssue3064_MixedDeleteAndModifyIncludesDeletedPath(t *testing.T) {
	dir := t.TempDir()
	del := filepath.Join(dir, "del.txt")
	mod := filepath.Join(dir, "mod.txt")
	os.WriteFile(del, []byte("x"), 0o644)
	os.WriteFile(mod, []byte("1"), 0o644)
	fired := make(chan string, 2)
	trig := newTestWatch(dir, "*.txt", "changed: {files}", 3600, func(p string, q bool) { fired <- p })
	trig.Start()
	defer trig.Stop()

	time.Sleep(80 * time.Millisecond)
	os.Remove(del)
	os.WriteFile(mod, []byte("22222"), 0o644)
	select {
	case p := <-fired:
		if !strings.Contains(p, "del.txt") {
			t.Errorf("mixed change set lost the deleted path: %q", p)
		}
		if !strings.Contains(p, "mod.txt") {
			t.Errorf("mixed change set lost the modified path: %q", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("mixed delete+modify never fired")
	}
}

func TestIssue3064_CooldownDefersNotDrops(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "e.txt")
	os.WriteFile(file, []byte("v1"), 0o644)
	var fires atomic.Int32
	last := make(chan string, 4)
	trig := newTestWatch(dir, "e.txt", "edit seen: {files}", 1, func(p string, q bool) {
		fires.Add(1)
		last <- p
	})
	trig.Start()
	defer trig.Stop()

	time.Sleep(80 * time.Millisecond)
	os.WriteFile(file, []byte("v2-longer"), 0o644)
	if !waitFor(2*time.Second, func() bool { return fires.Load() == 1 }) {
		t.Fatalf("first fire missing, fires=%d", fires.Load())
	}

	os.WriteFile(file, []byte("v3-totally-different"), 0o644)
	time.Sleep(500 * time.Millisecond)
	if n := fires.Load(); n != 1 {
		t.Fatalf("cooldown violated: fires=%d during active window, want 1", n)
	}

	if !waitFor(4*time.Second, func() bool { return fires.Load() == 2 }) {
		t.Fatalf("independent edit inside cooldown was dropped forever: fires=%d, want 2 (#3064 V2)", fires.Load())
	}
	select {
	case p := <-last:
		if !strings.Contains(p, "e.txt") {
			t.Errorf("deferred fire missing path: %q", p)
		}
	default:
	}
	time.Sleep(300 * time.Millisecond)
	if n := fires.Load(); n != 2 {
		t.Errorf("deferred change fired more than once: fires=%d", n)
	}
}

// ---- from zz_issue3544_test.go ----

type winFake struct {
	mu      sync.Mutex
	seq     int
	launchN map[string]int
	names   []string
	polls   map[string]int
}

func newWinFake() *winFake {
	return &winFake{launchN: map[string]int{}, polls: map[string]int{}}
}

func (f *winFake) Launch(_ context.Context, opts tool.LaunchOptions) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.launchN[opts.Name] = f.seq
	f.names = append(f.names, opts.Name)
	return "w-" + opts.Name, "", nil
}

func (f *winFake) Snapshot(id string) (subagent.Snapshot, bool) {
	f.mu.Lock()
	f.polls[id]++
	n := f.polls[id]
	f.mu.Unlock()
	if id == "w-wf-s0" && n >= 2 {
		return subagent.Snapshot{ID: id, Status: subagent.StatusCompleted, Result: "s0 done"}, true
	}
	return subagent.Snapshot{ID: id, Status: subagent.StatusRunning}, true
}

func (f *winFake) RunningCount() int { return 0 }

func TestIssue3544_FinishedStepFreesWindowForDownstream(t *testing.T) {
	if workflowLayerCap < 2 {
		t.Fatalf("probe assumes cap >= 2, cap=%d", workflowLayerCap)
	}
	f := newWinFake()

	wide := workflowLayerCap - 1
	spec := WorkflowSpec{
		Steps:     []WorkflowStep{{ID: "s0", Task: "t"}, {ID: "s0b", Task: "t", DependsOn: []string{"s0"}}},
		Synthesis: "fold",
	}
	for i := 0; i < wide; i++ {
		spec.Steps = append(spec.Steps, WorkflowStep{ID: fmt.Sprintf("w%d", i), Task: "t"})
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			f.mu.Lock()
			_, launched := f.launchN["wf-s0b"]
			f.mu.Unlock()
			if launched {
				cancel()
				return
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	rep := RunWorkflow(ctx, f, f, spec, time.Millisecond)

	f.mu.Lock()
	defer f.mu.Unlock()
	order, launched := f.launchN["wf-s0b"]
	if !launched {
		t.Fatalf("downstream s0b never launched (starved below cap): partial=%v launches=%v", rep.Partial, f.names)
	}

	if s0, ok := f.launchN["wf-s0"]; !ok || order < s0 {
		t.Fatalf("s0b launched before dependency s0: %+v", f.launchN)
	}
}

// ---- from zz_issue3868_test.go ----

func issue3868Schema() mcp.ElicitationSchema {
	return mcp.ElicitationSchema{
		Type: "object",
		Properties: map[string]mcp.ElicitationFieldSchema{
			"replicas": {Type: "integer", Enum: []any{float64(1), float64(2), float64(3)}},
			"verdict":  {Type: "string", Enum: []any{"go", "no-go"}},
			"count":    {Type: "number"},
			"shards":   {Type: "integer"},
		},
		Required: []string{"replicas", "verdict"},
	}
}

func TestIssue3868_FreeformOffEnumRejected(t *testing.T) {
	schema := issue3868Schema()

	resp := tool.AskUserResponse{Answers: []tool.AskUserAnswer{
		{ID: "replicas", FreeformText: "999"},
		{ID: "verdict", SelectedChoices: []string{"go"}},
	}}
	content := buildElicitationContent(schema, resp)
	if _, ok := content["replicas"]; ok {
		t.Fatal("freeform value outside the enum must not reach the server")
	}
	if content["verdict"] != "go" {
		t.Fatalf("in-enum choice must pass, got %v", content["verdict"])
	}
}

func TestIssue3868_EnumNativeTypeRestored(t *testing.T) {
	schema := issue3868Schema()
	resp := tool.AskUserResponse{Answers: []tool.AskUserAnswer{
		{ID: "replicas", SelectedChoices: []string{"2"}},
	}}
	content := buildElicitationContent(schema, resp)
	v, ok := content["replicas"]
	if !ok {
		t.Fatal("selected enum member missing")
	}
	if f, isF := v.(float64); !isF || f != 2 {
		t.Fatalf("numeric enum must return float64(2), got %#v", v)
	}
}

func TestIssue3868_TrailingGarbageRejected(t *testing.T) {
	schema := issue3868Schema()
	resp := tool.AskUserResponse{Answers: []tool.AskUserAnswer{
		{ID: "count", FreeformText: "12 months"},
	}}
	if _, ok := buildElicitationContent(schema, resp)["count"]; ok {
		t.Fatal(`"12 months" must not parse as the number 12`)
	}
	resp = tool.AskUserResponse{Answers: []tool.AskUserAnswer{{ID: "count", FreeformText: "12.5"}}}
	if v := buildElicitationContent(schema, resp)["count"]; v == nil || v.(float64) != 12.5 {
		t.Fatalf("clean decimal must still parse, got %v", v)
	}
}

func TestIssue3868_IntegerIntegralityEnforced(t *testing.T) {
	schema := issue3868Schema()
	resp := tool.AskUserResponse{Answers: []tool.AskUserAnswer{
		{ID: "shards", FreeformText: "12.7"},
	}}
	if _, ok := buildElicitationContent(schema, resp)["shards"]; ok {
		t.Fatal("non-integral value must not ride through an integer field")
	}
}

func TestIssue3868_EmptyEnumMemberRejectedAtSchema(t *testing.T) {
	s := issue3868Schema()
	s.Properties["bad"] = mcp.ElicitationFieldSchema{Type: "string", Enum: []any{"", "x"}}
	if err := mcp.ValidateElicitationSchema(s); err == nil {
		t.Fatal("empty-string enum member must fail schema validation")
	}
	if err := mcp.ValidateElicitationSchema(issue3868Schema()); err != nil {
		t.Fatalf("clean schema must pass: %v", err)
	}
}

// ---- from zz_issue4037_test.go ----

func TestIssue4037_NoSwallowedKeysEnvFailure(t *testing.T) {
	src, err := os.ReadFile("config_access.go")
	if err != nil {
		t.Skipf("config_access.go not readable: %v", err)
	}
	text := string(src)
	if regexp.MustCompile(`debug\.Log\("config", "failed to persist`).MatchString(text) {
		t.Fatal("swallowed WriteKeysEnv failure pattern is back - a failed keys.env persist must return an error, not log-and-continue (#4037 regression)")
	}
}

func TestIssue4037_SixFatalMigrationSites(t *testing.T) {
	src, err := os.ReadFile("config_access.go")
	if err != nil {
		t.Skipf("config_access.go not readable: %v", err)
	}
	text := string(src)

	want := regexp.MustCompile(`NOT migrated to a \$\{.*\} reference`).FindAllStringIndex(text, -1)
	if len(want) != 6 {
		t.Fatalf("fatal migration sites = %d, want 6 (MCP env/headers, IM extra/field, A2A oauth2/field) - a site regressed or was added without the guard", len(want))
	}
}

// ---- from zz_issue4635_test.go ----

func TestIssue4635_StreamResetsHoldPushMu(t *testing.T) {
	data, err := os.ReadFile("tunnel_host.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, fn := range []string{
		"func (h *TunnelHost) BindSession(",
		"func (h *TunnelHost) ResetStreamState(",
	} {
		i := strings.Index(text, fn)
		if i < 0 {
			t.Fatalf("%s not found", fn)
		}

		j := strings.Index(text[i:], `h.currentMsgID = ""`)
		if j < 0 {
			t.Fatalf("stream reset not found in %s", fn)
		}
		head := text[i : i+j]
		pushIdx := strings.Index(head, "h.pushMu.Lock()")
		muIdx := strings.Index(head, "h.mu.Lock()")
		if pushIdx < 0 {
			t.Fatalf("%s must take pushMu before the stream reset (#4635)", fn)
		}
		if muIdx < 0 || muIdx < pushIdx {
			t.Fatalf("%s lock order must be pushMu then mu (#4635/#4564 order)", fn)
		}
	}
}

// ---- from zz_issue745_mask_test.go ----

func TestMaskPlaintextMultibyte(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"3 CJK runes (previously panicked)", "中中中", "****"},
		{"8 CJK runes (previously unmasked)", "一二三四五六七八", "****"},
		{"9 CJK runes (partial mask)", "一二三四五六七八九", "一二三四*六七八九"},
		{"ASCII exactly 8", "abcdefgh", "****"},
		{"ASCII 12", "abcdefghijkl", "abcd****ijkl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := maskPlaintext(tc.input); got != tc.want {
				t.Errorf("maskPlaintext(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// ---- from zz_modified_files_harness_test.go ----

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Field report 2026-11-26 (GGAiAce): 450 of 473 porcelain lines were tracked
// .ggcode/memory churn (auto memory writes + the curator's prune), so the
// 20-line "Modified files" window showed ONLY harness state and the real
// changes were hidden behind "... (453 more)". Harness state is not the
// user's working-tree change and must not take the window.
func TestModifiedFilesSection_ExcludesHarnessState(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := setupTestGitRepo(t)
	// Tracked harness state, now modified / deleted / joined by untracked files.
	write(t, filepath.Join(dir, ".ggcode", "memory", "keep.md"), "v1\n")
	write(t, filepath.Join(dir, ".ggcode", "memory", "gone.md"), "v1\n")
	write(t, filepath.Join(dir, ".ggcode", "agent-rules.json"), "{}\n")
	gitIn(t, dir, "add", "-f", ".")
	gitIn(t, dir, "commit", "-q", "-m", "harness state tracked")
	write(t, filepath.Join(dir, ".ggcode", "memory", "keep.md"), "v2\n")
	if err := os.Remove(filepath.Join(dir, ".ggcode", "memory", "gone.md")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".ggcode", "memory", "experience", "new.md"), "x\n")
	write(t, filepath.Join(dir, ".ggcode", "state.json"), "{}\n")
	// The user's actual change.
	write(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")

	got := modifiedFilesSection(dir)
	if got == "" {
		t.Fatal("real change must still be listed")
	}
	if strings.Contains(got, ".ggcode") {
		t.Fatalf("harness state leaked into the Modified files section:\n%s", got)
	}
	if !strings.Contains(got, "main.go") {
		t.Fatalf("real change missing from the Modified files section:\n%s", got)
	}
	if strings.Contains(got, "more)") {
		t.Fatalf("no truncation marker expected once harness state is dropped:\n%s", got)
	}
}

func TestModifiedFilesSection_SilentWhenOnlyHarnessStateChanged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := setupTestGitRepo(t)
	write(t, filepath.Join(dir, ".ggcode", "memory", "a.md"), "v1\n")
	gitIn(t, dir, "add", "-f", ".")
	gitIn(t, dir, "commit", "-q", "-m", "harness state tracked")
	write(t, filepath.Join(dir, ".ggcode", "memory", "a.md"), "v2\n")
	write(t, filepath.Join(dir, ".ggcode", "memory", "b.md"), "new\n")
	if got := modifiedFilesSection(dir); got != "" {
		t.Fatalf("harness-only churn must produce no section, got:\n%s", got)
	}
}

// A subdirectory working dir still drops the ROOT .ggcode/ (git prints it
// as "../.ggcode/..." from the subdir; the segment check catches it).
func TestModifiedFilesSection_SubdirDropRootHarnessState(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := setupTestGitRepo(t)
	write(t, filepath.Join(root, ".ggcode", "memory", "a.md"), "v1\n")
	write(t, filepath.Join(root, "app", "main.go"), "package main\n")
	gitIn(t, root, "add", "-f", ".")
	gitIn(t, root, "commit", "-q", "-m", "base")
	write(t, filepath.Join(root, ".ggcode", "memory", "a.md"), "v2\n")
	write(t, filepath.Join(root, "app", "main.go"), "package main\n\nfunc main() {}\n")
	got := modifiedFilesSection(filepath.Join(root, "app"))
	if strings.Contains(got, ".ggcode") || !strings.Contains(got, "main.go") {
		t.Fatalf("subdir section must list only the real change:\n%s", got)
	}
}
