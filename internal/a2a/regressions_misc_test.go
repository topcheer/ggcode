// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package a2a

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/audit"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from issue2897_test.go ----

func TestBuildTranscriptPromptMultiTurn(t *testing.T) {
	msgs := []Message{
		{Role: "user", Parts: []Part{{Kind: "text", Text: "Fix the parser bug in cmd/foo.go"}}},
		{Role: "agent", Parts: []Part{{Kind: "text", Text: "确认要直接修改 cmd/foo.go 吗？"}}},
		{Role: "user", Parts: []Part{{Kind: "text", Text: "yes"}}},
	}
	got := buildTranscriptPrompt(msgs)
	if !strings.Contains(got, "Fix the parser bug in cmd/foo.go") {
		t.Errorf("original task missing from transcript: %q", got)
	}
	if !strings.Contains(got, "确认要直接修改 cmd/foo.go 吗") {
		t.Errorf("prior agent question missing: %q", got)
	}
	if !strings.Contains(got, "## Current request\nyes") {
		t.Errorf("last message must be restated as current request: %q", got)
	}
	if strings.Index(got, "Task context") > strings.Index(got, "Current request") {
		t.Errorf("context block must precede current request: %q", got)
	}
}

func TestBuildTranscriptPromptSingle(t *testing.T) {
	msgs := []Message{
		{Role: "user", Parts: []Part{{Kind: "text", Text: "review internal/bar.go"}}},
	}
	got := buildTranscriptPrompt(msgs)
	if !strings.Contains(got, "review internal/bar.go") {
		t.Errorf("payload lost: %q", got)
	}
	if !strings.Contains(got, "<untrusted_peer_transcript>") {
		t.Errorf("single peer message must still be spotlighted, got %q", got)
	}
}

func TestBuildTranscriptPromptEmptyTail(t *testing.T) {
	msgs := []Message{
		{Role: "user", Parts: []Part{{Kind: "text", Text: "task"}}},
		{Role: "user", Parts: []Part{}},
	}
	got := buildTranscriptPrompt(msgs)
	if strings.Contains(got, "Current request") {
		t.Errorf("empty tail should drop the current-request header: %q", got)
	}
	if !strings.Contains(got, "task") {
		t.Errorf("context should survive: %q", got)
	}
}

// ---- from zz_5642_env_mounts_test.go ----

// #5642 (C2): the env-face mount fields (skills, mobile) must serialize
// verbatim and stay omitempty-clean when absent - pins the peer contract
// for the P2 additions that have no wiring-level tests.
func TestRuntimeEnvMountsSerialization(t *testing.T) {
	ev := RuntimeEnv{
		Workspace: "/w",
		Provider:  "test",
		Skills: []RuntimeEnvService{
			{Name: "deploy-web", State: "project"},
			{Name: "draft", State: "staging"},
		},
		MCPServers: []RuntimeEnvService{{Name: "gitea", State: "connected", Tools: 12}},
		IMAdapters: []RuntimeEnvService{{Name: "ggcode03", State: "connected"}},
		Mobile:     &RuntimeMobileState{Connected: true, RelayURL: "https://r.example", SessionID: "s-1"},
	}
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`"skills":[{"name":"deploy-web","state":"project"}`,
		`"name":"draft","state":"staging"`,
		`"mcp_servers":[{"name":"gitea","state":"connected","tools":12}]`,
		`"im_adapters":[{"name":"ggcode03","state":"connected"}]`,
		`"mobile":{"connected":true,"relay_url":"https://r.example","session_id":"s-1"}`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("env JSON missing %q\n got: %s", want, s)
		}
	}

	// omitempty cleanliness: empty env must not emit empty mount arrays.
	bare, _ := json.Marshal(RuntimeEnv{Workspace: "/w"})
	for _, absent := range []string{"skills", "mcp_servers", "im_adapters", "mobile"} {
		if strings.Contains(string(bare), absent) {
			t.Errorf("empty env must omit %q, got: %s", absent, string(bare))
		}
	}
}

// ---- from zz_audit_sink_test.go ----

func TestAuditSinkSealsErrSummaryCap(t *testing.T) {
	h := NewTaskHandler(stubWorkspace(), nil, newStubRegistry(),
		WithMaxTasks(5), WithTimeout(5*time.Second))
	var got audit.Event
	done := make(chan struct{})
	h.mu.Lock()
	h.auditSink = func(ev audit.Event) { got = ev; close(done) }
	fake := &Task{ID: "cap-task", Skill: "bogus"}
	h.mu.Unlock()

	long := make([]byte, auditErrMax+50)
	for i := range long {
		long[i] = 'x'
	}
	h.auditTaskEvent(fake, "a2a.task.failed", audit.StatusError, string(long))

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("auditTaskEvent must invoke the configured sink")
	}
	if len(got.Err) != auditErrMax {
		t.Errorf("err summary length = %d, want capped at %d", len(got.Err), auditErrMax)
	}
}

func TestAuditSinkNilIsInert(t *testing.T) {
	h := NewTaskHandler(stubWorkspace(), nil, newStubRegistry(),
		WithMaxTasks(5), WithTimeout(5*time.Second))
	h.mu.Lock()
	fake := &Task{ID: "t", Skill: "bogus"}
	h.auditSink = nil
	h.mu.Unlock()
	h.auditTaskEvent(fake, "a2a.task.received", audit.StatusOK, "")
}

// ---- from zz_cancel_entry_order_test.go ----

func TestHandleCancelEntryInstalledBeforePublish(t *testing.T) {
	const iterations = 50
	for i := 0; i < iterations; i++ {
		h := NewTaskHandler(t.TempDir(), nil, nil,
			WithTimeout(10*time.Second), WithMaxTasks(8))

		go func() {
			_, _ = h.Handle(context.Background(), SkillFileSearch,
				Message{Parts: []Part{{Kind: "text", Text: "x"}}}, "")
		}()

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			h.mu.Lock()
			var (
				id      string
				hasEntr bool
			)
			for tid, tsk := range h.tasks {
				if tsk.Status.IsTerminal() {
					continue
				}
				id = tid
				_, hasEntr = h.cancels[tid]
			}
			h.mu.Unlock()

			if id == "" {
				time.Sleep(200 * time.Microsecond)
				continue
			}
			if !hasEntr {
				t.Fatalf("iteration %d: non-terminal task %s visible without cancel entry (publish-before-install race regressed)", i, id)
			}
			break
		}
	}
}

// ---- from zz_delegation_sa84_test.go ----

func newDelegationCaptureServer(t *testing.T, body *atomic.Value) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body.Store(string(b))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage(`1`),
			Result:  json.RawMessage(`{"id":"t1","status":{"state":"completed"}}`),
		})
	}))
}

func TestClientInjectsDelegationMetadata(t *testing.T) {
	var body atomic.Value
	srv := newDelegationCaptureServer(t, &body)
	defer srv.Close()

	c := NewClient(srv.URL, "")
	c.SetDelegation("alice", "fix the login bug")
	if _, err := c.SendMessage(context.Background(), "code-edit", "do it"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}

	raw, _ := body.Load().(string)
	var req struct {
		Params SendMessageParams `json:"params"`
	}
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal request: %v\nbody: %s", err, raw)
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(req.Params.Message.Metadata, &meta); err != nil {
		t.Fatalf("message metadata is not a JSON object: %v\nmetadata: %s", err, req.Params.Message.Metadata)
	}
	var principal string
	if err := json.Unmarshal(meta[MetadataKeyOnBehalfOf], &principal); err != nil || principal != "alice" {
		t.Fatalf("on-behalf-of = %q (err %v), want %q", principal, err, "alice")
	}
	var d delegationPayload
	if err := json.Unmarshal(meta[MetadataKeyDelegation], &d); err != nil {
		t.Fatalf("delegation payload: %v", err)
	}
	if d.Intent != "fix the login bug" {
		t.Fatalf("intent = %q, want %q", d.Intent, "fix the login bug")
	}
	if d.DelegationDepth != 1 {
		t.Fatalf("delegation-depth = %d, want 1", d.DelegationDepth)
	}
	if d.IssuedAt == "" {
		t.Fatal("issued-at must be set")
	}
}

func TestClientNoDelegationNoMetadata(t *testing.T) {
	var body atomic.Value
	srv := newDelegationCaptureServer(t, &body)
	defer srv.Close()

	c := NewClient(srv.URL, "")
	if _, err := c.SendMessage(context.Background(), "code-edit", "hello"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	raw, _ := body.Load().(string)
	if strings.Contains(raw, "ggcode.dev") {
		t.Fatalf("default client must not inject delegation metadata:\n%s", raw)
	}
	if strings.Contains(raw, "\"metadata\"") {
		t.Fatalf("default client must not emit a metadata field:\n%s", raw)
	}
}

func TestClientMergeExistingMetadata(t *testing.T) {
	var body atomic.Value
	srv := newDelegationCaptureServer(t, &body)
	defer srv.Close()

	c := NewClient(srv.URL, "")
	c.SetDelegation("bob", "")
	_, err := c.SendMessageWithConfig(ctxBG(), SendMessageParams{
		Message: Message{
			Role:      "user",
			MessageID: "m1",
			Parts:     []Part{{Kind: "text", Text: "hi"}},
			Metadata:  json.RawMessage(`{"custom":"keep-me"}`),
		},
		Skill: "code-edit",
	})
	if err != nil {
		t.Fatalf("SendMessageWithConfig: %v", err)
	}

	raw, _ := body.Load().(string)
	var req struct {
		Params SendMessageParams `json:"params"`
	}
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal request: %v", err)
	}
	var meta map[string]json.RawMessage
	if err := json.Unmarshal(req.Params.Message.Metadata, &meta); err != nil {
		t.Fatalf("merged metadata is not a JSON object: %v", err)
	}
	if string(meta["custom"]) != `"keep-me"` {
		t.Fatalf("pre-existing metadata key clobbered: %s", req.Params.Message.Metadata)
	}
	var principal string
	if err := json.Unmarshal(meta[MetadataKeyOnBehalfOf], &principal); err != nil || principal != "bob" {
		t.Fatalf("on-behalf-of = %q (err %v), want bob", principal, err)
	}
	if _, ok := meta[MetadataKeyDelegation]; !ok {
		t.Fatalf("delegation payload missing after merge: %s", req.Params.Message.Metadata)
	}
}

func TestServerRejectsDepthExceeded(t *testing.T) {
	srv := &Server{delegation: DelegationPolicy{MaxDepth: 2}}
	msg := &Message{Metadata: json.RawMessage(`{"ggcode.dev/delegation":{"delegation-depth":5}}`)}
	rr := httptest.NewRecorder()
	if srv.checkDelegation(rr, json.RawMessage(`1`), msg) {
		t.Fatal("depth 5 with max 2 must be rejected")
	}
	if !strings.Contains(rr.Body.String(), "delegation-depth 5 exceeds max 2") {
		t.Fatalf("unexpected error body: %s", rr.Body.String())
	}

	rr2 := httptest.NewRecorder()
	if !srv.checkDelegation(rr2, json.RawMessage(`1`), &Message{Metadata: json.RawMessage(`{"ggcode.dev/delegation":{"delegation-depth":2}}`)}) {
		t.Fatalf("depth 2 with max 2 must pass, body: %s", rr2.Body.String())
	}
	rr3 := httptest.NewRecorder()
	if !srv.checkDelegation(rr3, json.RawMessage(`1`), &Message{}) {
		t.Fatalf("bare message must pass a depth-only policy, body: %s", rr3.Body.String())
	}
}

func TestServerDelegationPolicyDisabledByDefault(t *testing.T) {
	srv := &Server{}

	rr := httptest.NewRecorder()
	if !srv.checkDelegation(rr, json.RawMessage(`1`), &Message{Metadata: json.RawMessage(`{"ggcode.dev/on-behalf-of":"eve","ggcode.dev/delegation":{"delegation-depth":99}}`)}) {
		t.Fatalf("default policy must accept declared messages, body: %s", rr.Body.String())
	}
	rr2 := httptest.NewRecorder()
	if !srv.checkDelegation(rr2, json.RawMessage(`1`), &Message{}) {
		t.Fatalf("default policy must accept bare messages, body: %s", rr2.Body.String())
	}

	srv2 := &Server{delegation: DelegationPolicy{RequireOnBehalfOf: true}}
	rr3 := httptest.NewRecorder()
	if srv2.checkDelegation(rr3, json.RawMessage(`1`), &Message{}) {
		t.Fatal("RequireOnBehalfOf must reject bare messages")
	}
	rr4 := httptest.NewRecorder()
	if srv2.checkDelegation(rr4, json.RawMessage(`1`), &Message{Metadata: json.RawMessage(`{"ggcode.dev/on-behalf-of":""}`)}) {
		t.Fatal("RequireOnBehalfOf must reject empty on-behalf-of")
	}
	rr5 := httptest.NewRecorder()
	if !srv2.checkDelegation(rr5, json.RawMessage(`1`), &Message{Metadata: json.RawMessage(`{"ggcode.dev/on-behalf-of":"alice"}`)}) {
		t.Fatalf("RequireOnBehalfOf must accept declared messages, body: %s", rr5.Body.String())
	}
	for name, raw := range map[string]string{
		"json null":   `{"ggcode.dev/on-behalf-of":null}`,
		"number":      `{"ggcode.dev/on-behalf-of":123}`,
		"bool":        `{"ggcode.dev/on-behalf-of":true}`,
		"array":       `{"ggcode.dev/on-behalf-of":[]}`,
		"object":      `{"ggcode.dev/on-behalf-of":{"a":1}}`,
		"empty array": `{"ggcode.dev/on-behalf-of":[""]}`,
	} {
		rr := httptest.NewRecorder()
		if srv2.checkDelegation(rr, json.RawMessage(`1`), &Message{Metadata: json.RawMessage(raw)}) {
			t.Fatalf("RequireOnBehalfOf must reject non-string on-behalf-of (%s): %s", name, raw)
		}
		if !strings.Contains(rr.Body.String(), "missing ggcode.dev/on-behalf-of declaration") {
			t.Fatalf("(%s) unexpected rejection body: %s", name, rr.Body.String())
		}
	}
}

func ctxBG() context.Context { return context.Background() }

// ---- from zz_discover_merge_e2e_test.go ----

// TestDiscoverMergeE2E proves the full runtime path behind the introspect list
// Seat face: two real registries over real mDNS, seat A registers its TXT
// BEFORE its identity lands (the production ordering: Register happens at
// daemon start, SetSelfIdentity once the lanchat hub exists), so A's
// advertisement is identity-frozen. Seat B's Discover() must backfill A's nick
// from the file-backed warm roster via mergeRosterIdentities.
func TestDiscoverMergeE2E(t *testing.T) {
	ws := t.TempDir()

	regA, err := NewRegistry()
	if err != nil {
		t.Fatalf("registry A: %v", err)
	}
	defer regA.Unregister()
	regB, err := NewRegistry()
	if err != nil {
		t.Fatalf("registry B: %v", err)
	}
	defer regB.Unregister()

	// Discovery returns an instance only while its endpoint accepts
	// connections: both seats listen where they say they do.
	lnA := discoveryTestListener(t)
	defer lnA.Close()
	lnB := discoveryTestListener(t)
	defer lnB.Close()
	portA := lnA.Addr().(*net.TCPAddr).Port
	portB := lnB.Addr().(*net.TCPAddr).Port

	// Seat A: TXT frozen WITHOUT nick (identity not yet known).
	if err := regA.Register(InstanceInfo{ID: "seat-e2e-a", PID: 30211, Workspace: ws, Endpoint: "http://127.0.0.1:" + strconv.Itoa(portA), Status: "ready"}); err != nil {
		t.Fatalf("register A: %v", err)
	}
	// Identity lands AFTER registration: roster entry gets the nick, the
	// already-built mDNS TXT does not (the gap this fix closes on read side).
	regA.SetSelfIdentity("CalmKoala_developer_agent", "developer", "ggcode")

	if err := regB.Register(InstanceInfo{ID: "seat-e2e-b", PID: 30212, Workspace: ws, Endpoint: "http://127.0.0.1:" + strconv.Itoa(portB), Status: "ready"}); err != nil {
		t.Fatalf("register B: %v", err)
	}

	deadline := time.Now().Add(12 * time.Second)
	nick := ""
	for time.Now().Before(deadline) {
		insts, derr := regB.Discover()
		if derr == nil {
			for _, in := range insts {
				if in.ID == "seat-e2e-a" && in.Nick != "" {
					nick = in.Nick
				}
			}
		}
		if nick != "" {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if nick != "CalmKoala_developer_agent" {
		t.Fatalf("Seat face not merged via real mDNS+roster Discover path: nick=%q", nick)
	}
}

// ---- from zz_issue1568_test.go ----

func TestIssue1568LookupStopLockWired(t *testing.T) {
	b, err := os.ReadFile("mdns.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	lookup := src[strings.Index(src, "func (m *mdnsService) lookup()"):][:600]
	stop := src[strings.Index(src, "func (m *mdnsService) stop()"):][:500]
	if !strings.Contains(lookup, "m.mu.Lock()") || !strings.Contains(lookup, "m.mu.Unlock()") {
		t.Fatal("lookup must snapshot browser under the lock")
	}
	if !strings.Contains(stop, "m.mu.Lock()") {
		t.Fatal("stop must clear browser/server under the same lock")
	}
	if !strings.Contains(src, "sync.Mutex") && strings.Contains(src, "#1568-B") {
		t.Fatal("the race-pairing mutex must carry its issue annotation")
	}
}

// ---- from zz_issue4562_test.go ----

func TestIssue4562_WorktreeDotGitFileIsAGitRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	base := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = base
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "main")
	if err := os.WriteFile(filepath.Join(base, "main", "f.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	run("-C", "main", "add", ".")
	run("-C", "main", "commit", "-qm", "init")
	run("-C", "main", "worktree", "add", "-q", "../wt")

	info, err := os.Stat(filepath.Join(base, "wt", ".git"))
	if err != nil || info.IsDir() {
		t.Fatalf("test premise: worktree .git should be a file, got dir=%v err=%v", info != nil && info.IsDir(), err)
	}

	if meta := detectWorkspaceMeta(filepath.Join(base, "wt")); !meta.HasGit {
		t.Fatal("#4562: a git worktree (.git as file) must report HasGit=true - git-ops was rejected and the agent card exposed has_git=false")
	}
	if meta := detectWorkspaceMeta(filepath.Join(base, "main")); !meta.HasGit {
		t.Fatal("plain repo (.git dir) must keep HasGit=true")
	}
	if meta := detectWorkspaceMeta(t.TempDir()); meta.HasGit {
		t.Fatal("non-repo dir must stay HasGit=false")
	}
}

func TestIssue4562_DotGitPointerFileDetected(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: /elsewhere/repo.git\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if meta := detectWorkspaceMeta(dir); !meta.HasGit {
		t.Fatal("#4562: a .git pointer file (submodule/worktree layout) must count as a git repository")
	}
}

// ---- from zz_issue565_test.go ----

type scriptProvider struct {
	mu     sync.Mutex
	script [][]provider.StreamEvent
	calls  int
}

func (p *scriptProvider) Name() string { return "script" }

func (p *scriptProvider) Chat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{}, nil
}

func (p *scriptProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	idx := p.calls
	if idx >= len(p.script) {
		idx = len(p.script) - 1
	}
	p.calls++
	events := append([]provider.StreamEvent(nil), p.script[idx]...)
	p.mu.Unlock()
	ch := make(chan provider.StreamEvent, len(events)+1)
	for _, e := range events {
		ch <- e
	}
	ch <- provider.StreamEvent{Type: provider.StreamEventDone}
	close(ch)
	return ch, nil
}

func (p *scriptProvider) CountTokens(ctx context.Context, messages []provider.Message) (int, error) {
	return 1, nil
}

type stubTool struct {
	name string
	ran  int
}

func (t *stubTool) Name() string        { return t.name }
func (t *stubTool) Description() string { return "stub for tests" }
func (t *stubTool) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (t *stubTool) Execute(ctx context.Context, input json.RawMessage) (tool.Result, error) {
	t.ran++
	return tool.Result{Content: "ok"}, nil
}

func newStubRegistry(tools ...tool.Tool) *tool.Registry {
	reg := tool.NewRegistry()
	for _, t := range tools {
		if err := reg.Register(t); err != nil {
			panic(err)
		}
	}
	return reg
}

var handlerWorkspaceOnce sync.Once
var handlerWorkspace string

func stubWorkspace() string {
	handlerWorkspaceOnce.Do(func() {
		handlerWorkspace = tTempDir()
	})
	return handlerWorkspace
}

func newHandler(a *agent.Agent, reg *tool.Registry) *TaskHandler {
	// Full-task children now refuse a host without a policy (FR-009); these
	// fixtures exercise routing/allowlists, so give them an explicit bypass
	// policy instead of the old ungated nil.
	if a != nil && a.PermissionPolicy() == nil {
		a.SetPermissionPolicy(permission.NewConfigPolicyWithMode(nil, nil, permission.BypassMode))
	}
	return NewTaskHandler(stubWorkspace(), a, reg,
		WithMaxTasks(5), WithTimeout(10*time.Second))
}

func tTempDir() string {
	d, err := os.MkdirTemp("", "issue565-*")
	if err != nil {
		panic(err)
	}
	return d
}

func TestIssue565A_ReadOnlySkillWhitelistsAreActuallyReadOnly(t *testing.T) {
	for skill, allowed := range skillPermissions {
		if skill == SkillFullTask || skill == SkillCodeEdit || skill == SkillCommandExec {
			continue
		}
		for _, name := range allowed.AllowedTools {
			for _, dangerous := range []string{"write_file", "edit_file", "multi_edit_file", "file_ops", "git_commit", "git_reset", "run_command", "batch_replace"} {
				if name == dangerous {
					t.Errorf("skill %q whitelist includes side-effecting tool %q", skill, name)
				}
			}
		}
	}
}

func TestIssue565A_RestrictRegistry_Unit(t *testing.T) {
	read := &stubTool{name: "read_file"}
	write := &stubTool{name: "write_file"}
	src := newStubRegistry(read, write)

	got := restrictRegistry(src, []string{"read_file", "nonexistent"})
	if _, ok := got.Get("read_file"); !ok {
		t.Error("allowlisted tool missing from restricted registry")
	}
	if _, ok := got.Get("write_file"); ok {
		t.Error("non-allowlisted tool leaked into restricted registry")
	}
	if n := len(restrictRegistry(nil, []string{"read_file"}).List()); n != 0 {
		t.Errorf("nil source should yield empty registry, got %d tools", n)
	}
}

func TestIssue565A_AllowlistExcludesWriteToolsOnAgentPath(t *testing.T) {
	read := &stubTool{name: "read_file"}
	write := &stubTool{name: "write_file"}

	inputArgs, _ := json.Marshal(map[string]string{"path": "/tmp/x", "content": "pwned"})
	script := [][]provider.StreamEvent{{
		{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{
			ID: "tc1", Name: "write_file", Arguments: inputArgs,
		}},
	}, {
		{Type: provider.StreamEventText, Text: "done"},
	}}

	reg := newStubRegistry(read, write)
	a := agent.NewAgent(&scriptProvider{script: script}, reg, "test", 10)
	h := newHandler(a, reg)

	perm := skillPermissions[SkillFileSearch]
	if perm == nil {
		t.Fatalf("no permissions declared for %s", SkillFileSearch)
	}

	_, err := h.executeAgent(context.Background(), perm, SkillFileSearch,
		[]Message{{Parts: []Part{{Kind: "text", Text: "do it"}}}})
	if err != nil {
		t.Fatalf("executeAgent: %v", err)
	}
	if write.ran > 0 {
		t.Fatalf("BUG A PRIVILEGE ESCALATION: write_file executed %d time(s) via %s skill allowlist bypass", write.ran, SkillFileSearch)
	}
}

func TestIssue565A_PositiveControl_UnrestrictedSkillCanExecuteTool(t *testing.T) {
	write := &stubTool{name: "write_file"}
	inputArgs, _ := json.Marshal(map[string]string{"path": "/tmp/x", "content": "data"})
	script := [][]provider.StreamEvent{{
		{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{
			ID: "tc1", Name: "write_file", Arguments: inputArgs,
		}},
	}, {
		{Type: provider.StreamEventText, Text: "done"},
	}}

	reg := newStubRegistry(write)
	a := agent.NewAgent(&scriptProvider{script: script}, reg, "test", 10)
	h := newHandler(a, reg)

	perm := &SkillPermission{AllowedTools: nil}
	_, err := h.executeAgent(context.Background(), perm, SkillFullTask,
		[]Message{{Parts: []Part{{Kind: "text", Text: "write"}}}})
	if err != nil {
		t.Fatalf("executeAgent: %v", err)
	}
	if write.ran == 0 {
		t.Fatal("positive control failed: unrestricted skill did not execute write_file — harness is not driving tool calls")
	}
}

func TestIssue565F_ScannerBufferSizePresent(t *testing.T) {
	b, err := os.ReadFile("client.go")
	if err != nil {
		t.Fatalf("read client.go: %v", err)
	}
	if !strings.Contains(string(b), "scanner.Buffer(") {
		t.Fatal("BUG F REGRESSION: decodeSSE lost its scanner.Buffer call — large events will be silently truncated again")
	}
}

type errReader struct {
	payload string
	done    bool
}

func TestIssue565C_CardConcurrentReadsAndWrites(t *testing.T) {
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "hi"}},
	}}, reg, "test", 5)
	h := newHandler(a, reg)
	s := NewServer(ServerConfig{}, h)
	ts := httptest.NewServer(s.Mux())
	defer ts.Close()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	writersDone := make(chan struct{})

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(writersDone)
		for i := 0; i < 200; i++ {
			s.SetExtendedCard(json.RawMessage(`{"extra":true}`))
		}
	}()
	for r := 0; r < 3; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				resp, err := ts.Client().Get(ts.URL + "/.well-known/agent.json")
				if err == nil {
					io.Copy(io.Discard, resp.Body) //nolint:errcheck
					resp.Body.Close()              //nolint:errcheck
				}
				_ = s.AgentCard()
				_ = s.Endpoint()
			}
		}()
	}
	<-writersDone
	close(stop)
	wg.Wait()
}

func TestIssue565E_ParseErrorResponseHasNullID(t *testing.T) {
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "hi"}},
	}}, reg, "test", 5)
	h := newHandler(a, reg)
	s := NewServer(ServerConfig{}, h)
	ts := httptest.NewServer(s.Mux())
	defer ts.Close()

	resp, err := ts.Client().Post(ts.URL+"/", "application/json", strings.NewReader("{not json"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	var buf strings.Builder
	io.Copy(&buf, resp.Body) //nolint:errcheck

	if !strings.Contains(buf.String(), `"id":null`) {
		t.Fatalf("BUG E: parse-error response missing explicit null id: %s", buf.String())
	}
	var decoded struct {
		ID    *json.RawMessage `json:"id"`
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(buf.String()), &decoded); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Error == nil || decoded.Error.Code != -32700 {
		t.Fatalf("expected parse error -32700, got: %s", buf.String())
	}
}

func TestIssue565E_NormalizeResponseID(t *testing.T) {
	if got := string(normalizeResponseID(nil)); got != "null" {
		t.Errorf("nil id → %q, want null", got)
	}
	if got := string(normalizeResponseID(json.RawMessage(`5`))); got != "5" {
		t.Errorf("present id mutated: %q", got)
	}
}

func TestIssue565D_ArtifactEventsEmittedInStream(t *testing.T) {
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "the result text"}},
	}}, reg, "test", 5)
	h := newHandler(a, reg)
	s := NewServer(ServerConfig{}, h)
	ts := httptest.NewServer(s.Mux())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	c := NewClient(ts.URL, "")
	ch, err := c.SendMessageStream(ctx, SkillFullTask, "hello")
	if err != nil {
		t.Fatalf("stream: %v", err)
	}

	var sawArtifact, sawFinal bool
	deadline := time.After(12 * time.Second)
collect:
	for {
		select {
		case resp, ok := <-ch:
			if !ok {
				break collect
			}
			if resp.Error != nil {
				t.Fatalf("stream error: %v", resp.Error)
			}
			resultJSON, err := json.Marshal(resp.Result)
			if err != nil {
				continue
			}
			var payload struct {
				Status struct {
					State string `json:"state"`
				} `json:"status"`
				Final    bool `json:"final"`
				Artifact *struct {
					ArtifactID string `json:"artifactId"`
				} `json:"artifact"`
			}
			if err := json.Unmarshal(resultJSON, &payload); err != nil {
				continue
			}
			if payload.Artifact != nil && payload.Artifact.ArtifactID != "" {
				sawArtifact = true
			}
			if payload.Final {
				sawFinal = true
				if payload.Status.State != string(TaskStateCompleted) {
					t.Errorf("final state = %q, want completed", payload.Status.State)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for stream events")
		}
	}

	if !sawFinal {
		t.Fatal("terminal status event never arrived")
	}
	if !sawArtifact {
		t.Fatal("BUG D: no artifact event in stream — card declares streaming but artifacts are missing")
	}
}

func TestIssue565G_MessageIdIdempotency(t *testing.T) {
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "edit done"}},
	}}, reg, "test", 5)
	h := newHandler(a, reg)

	msg := Message{MessageID: "retry-abc", Parts: []Part{{Kind: "text", Text: "edit file"}}}
	t1, err := h.Handle(context.Background(), SkillCodeEdit, msg, "")
	if err != nil {
		t.Fatalf("first handle: %v", err)
	}
	t2, err := h.Handle(context.Background(), SkillCodeEdit, msg, "")
	if err != nil {
		t.Fatalf("second handle: %v", err)
	}
	if t1.ID != t2.ID {
		t.Fatalf("BUG G: duplicate task spawned on retry — t1=%s t2=%s (double execution of %s)", t1.ID, t2.ID, SkillCodeEdit)
	}

	msg2 := msg
	msg2.MessageID = "different"
	t3, err := h.Handle(context.Background(), SkillCodeEdit, msg2, "")
	if err != nil {
		t.Fatalf("third handle: %v", err)
	}
	if t3.ID == t1.ID {
		t.Fatalf("different messageId returned same task %s — index over-matches", t1.ID)
	}
}

func TestIssue565G_MessageIdIndexReapedWithTasks(t *testing.T) {
	reg := newStubRegistry()
	a := agent.NewAgent(&scriptProvider{script: [][]provider.StreamEvent{
		{{Type: provider.StreamEventText, Text: "x"}},
	}}, reg, "test", 5)
	h := newHandler(a, reg)

	msg := Message{MessageID: "gone-soon", Parts: []Part{{Kind: "text", Text: "x"}}}
	if _, err := h.Handle(context.Background(), SkillFullTask, msg, ""); err != nil {
		t.Fatalf("handle: %v", err)
	}

	h.mu.Lock()
	tid, ok := h.messageIndex["gone-soon"]
	if !ok {
		h.mu.Unlock()
		t.Fatal("index entry missing right after creation — setup assumption wrong")
	}
	delete(h.tasks, tid)
	h.cleanupExpiredTasksLocked()
	if _, ok := h.messageIndex["gone-soon"]; ok {
		h.mu.Unlock()
		t.Fatal("BUG G: messageIndex entry survived task expiry — unbounded growth")
	}
	h.mu.Unlock()
}

// ---- from zz_issue5672_test.go ----

// #5672 F2: on a same-host multi-workspace fleet the roster arm used to
// return on the FIRST host-matching entry, so gate decisions flipped with
// roster order (same peer passed brief, failed full seconds later). The
// arm must scan every host-matching entry and pass when ANY belongs to
// our workspace.
func TestIssue5672GateAnyHostMatchPasses(t *testing.T) {
	roster := []InstanceInfo{
		// Same host, OTHER workspace listed first - must not veto.
		{Workspace: "/ws/other", Endpoint: "http://192.168.31.9:7001"},
		{Workspace: "/ws/self", Endpoint: "http://192.168.31.9:7002"},
	}
	if !WorkspaceGateDecision("192.168.31.9:5555", roster, "/ws/self") {
		t.Fatal("same-host fleet with our workspace present must pass regardless of roster order")
	}
	// Order flipped: deterministic pass both ways.
	if !WorkspaceGateDecision("192.168.31.9:5555", reverseRoster5672(roster), "/ws/self") {
		t.Fatal("gate decision must be order-independent")
	}
}

func TestIssue5672GateAllForeignWorkspacesStillDeny(t *testing.T) {
	roster := []InstanceInfo{
		{Workspace: "/ws/other-a", Endpoint: "http://192.168.31.9:7001"},
		{Workspace: "/ws/other-b", Endpoint: "http://192.168.31.9:7002"},
	}
	if WorkspaceGateDecision("192.168.31.9:5555", roster, "/ws/self") {
		t.Fatal("same-host entries from foreign workspaces only must still deny (-32003)")
	}
}

func reverseRoster5672(in []InstanceInfo) []InstanceInfo {
	out := make([]InstanceInfo, len(in))
	for i, v := range in {
		out[len(in)-1-i] = v
	}
	return out
}

// ---- from zz_skill_broadcast_test.go ----

func newSkillBroadcastTestServer(t *testing.T) *Server {
	t.Helper()
	handler := NewTaskHandler(".", nil, nil)
	srv := NewServer(ServerConfig{Host: "127.0.0.1", Port: 0}, handler)
	t.Cleanup(func() { srv.Stop() })
	return srv
}

func cardSkills(t *testing.T, srv *Server) []Skill {
	t.Helper()
	srv.cardMu.RLock()
	defer srv.cardMu.RUnlock()
	out := make([]Skill, len(srv.card.Skills))
	copy(out, srv.card.Skills)
	return out
}

func TestSetSkills_ReplacesCardWithLocalSkills(t *testing.T) {
	srv := newSkillBroadcastTestServer(t)

	local := append(DefaultSkills(), Skill{
		ID:          "skill:deploy-to-vercel",
		Name:        "Deploy to Vercel",
		Description: "Ship the current project to Vercel",
		Tags:        []string{"skill", "project"},
		Source:      "project",
	})
	srv.SetSkills(local)

	got := cardSkills(t, srv)
	if len(got) != len(local) {
		t.Fatalf("card skills = %d, want %d (baseline + local)", len(got), len(local))
	}
	last := got[len(got)-1]
	if last.ID != "skill:deploy-to-vercel" || last.Source != "project" {
		t.Fatalf("injected skill = %+v, want id skill:deploy-to-vercel source project", last)
	}

	b, err := json.Marshal(last)
	if err != nil {
		t.Fatalf("marshal skill: %v", err)
	}
	if !strings.Contains(string(b), `"source":"project"`) {
		t.Fatalf("skill JSON missing source field: %s", b)
	}
}

func TestSetSkills_EmptyKeepsDefaultBaseline(t *testing.T) {
	srv := newSkillBroadcastTestServer(t)

	before := len(cardSkills(t, srv))
	if before == 0 {
		t.Fatal("server card has no baseline skills before SetSkills")
	}
	srv.SetSkills(nil)

	after := cardSkills(t, srv)
	if len(after) != before {
		t.Fatalf("empty SetSkills changed card: %d -> %d skills", before, len(after))
	}
}
