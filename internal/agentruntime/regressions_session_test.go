// session regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/subagent"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// ---- from zz_acp_parity_test.go ----

// The ACP front-end resolves a selection per session (session/set_config_option
// "model"). Resolution must be a pure read: one session's model choice may not
// become the process-wide active selection that the other sessions start from.
func TestResolveSelectionDoesNotChangeTheActiveSelection(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Model:    "m1",
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "s1"},
			}},
			"v2": {Endpoints: map[string]config.EndpointConfig{
				"e2": {APIKey: "k2", BaseURL: "https://two.test", Protocol: "openai", SelectedModel: "s2", Models: []string{"s2", "m-x"}},
			}},
		},
	}

	resolved, prov, err := ResolveSelection(cfg, "v2", "e2", "m-x")
	if err != nil {
		t.Fatalf("ResolveSelection: %v", err)
	}
	if resolved.VendorID != "v2" || resolved.EndpointID != "e2" || resolved.Model != "m-x" {
		t.Fatalf("resolved %s/%s/%s, want v2/e2/m-x", resolved.VendorID, resolved.EndpointID, resolved.Model)
	}
	if prov == nil {
		t.Fatal("no provider for a fully configured selection")
	}
	if cfg.Vendor != "v1" || cfg.Endpoint != "e1" || cfg.Model != "m1" {
		t.Fatalf("active selection moved to %s/%s/%s, want v1/e1/m1", cfg.Vendor, cfg.Endpoint, cfg.Model)
	}
	if sel := cfg.Vendors["v2"].Endpoints["e2"].SelectedModel; sel != "s2" {
		t.Fatalf("endpoint SelectedModel changed to %q, want s2", sel)
	}

	// An endpoint without credentials is refused, as for the active selection.
	if _, _, err := ResolveSelection(cfg, "v2", "missing", "m-x"); err == nil {
		t.Fatal("an unknown endpoint resolved without error")
	}
	if _, _, err := ResolveSelection(cfg, "nobody", "e2", "m-x"); err == nil {
		t.Fatal("an unknown vendor resolved without error")
	}
}

func TestResolveSelectionPutsTheFallbackChainBehindTheModel(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Model:    "m1",
		Fallbacks: []config.FallbackConfig{
			{Enabled: true, Vendor: "v2", Endpoint: "e2", Model: "m2"},
		},
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "m1"},
			}},
			"v2": {Endpoints: map[string]config.EndpointConfig{
				"e2": {APIKey: "k2", BaseURL: "https://two.test", Protocol: "openai", SelectedModel: "m2"},
			}},
		},
	}
	_, prov, err := ResolveSelection(cfg, "v2", "e2", "m2")
	if err != nil {
		t.Fatalf("ResolveSelection: %v", err)
	}
	if _, ok := prov.(*provider.FallbackProvider); !ok {
		t.Fatalf("provider is %T, want the fallback chain the active selection gets", prov)
	}
}

func TestResolveCurrentSelectionIsTheConfiguredSelection(t *testing.T) {
	cfg := &config.Config{
		Vendor:   "v1",
		Endpoint: "e1",
		Vendors: map[string]config.VendorConfig{
			"v1": {Endpoints: map[string]config.EndpointConfig{
				"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "picked"},
			}},
		},
	}
	resolved, _, err := ResolveCurrentSelection(cfg)
	if err != nil {
		t.Fatalf("ResolveCurrentSelection: %v", err)
	}
	// cfg.Model is empty: the endpoint's selected model applies.
	if resolved.Model != "picked" {
		t.Fatalf("resolved model %q, want the endpoint's selected model", resolved.Model)
	}
}

func TestGitStatusSummarySaysNothingOutsideARepository(t *testing.T) {
	// The head takes any non-empty status for "this is a repository": a
	// directory without version control must not produce one.
	if got := GitStatusSummary(t.TempDir()); got != "" {
		t.Fatalf("GitStatusSummary outside a repository = %q, want \"\"", got)
	}
}

func TestWithoutSessionIndexHostTurnsTheElectionOff(t *testing.T) {
	opts := coreOptions{sessionIndexHost: true}
	WithoutSessionIndexHost()(&opts)
	if opts.sessionIndexHost {
		t.Fatal("WithoutSessionIndexHost left the host election on")
	}

	t.Setenv("HOME", t.TempDir())
	wd := t.TempDir()
	cfg := config.DefaultConfig()
	core, err := BuildInteractiveRuntimeCore(cfg, wd, BuildInteractivePermissionPolicy(cfg, wd, false), WithoutSessionIndexHost())
	if err != nil {
		t.Fatalf("BuildInteractiveRuntimeCore: %v", err)
	}
	if core.Registry == nil || core.CommandManager == nil {
		t.Fatal("the option must not change what the core builds")
	}
	// Not Close(): that is the process-final path (lsp.ShutdownAll is a
	// one-shot) and must not run inside a test binary - a later run of
	// TestReleaseForRebuildStopsCoreServicesAndKeepsLSP in the same process
	// (-count=N) would otherwise find the LSP sessions shut down.
	core.ReleaseForRebuild()
}

// A prompt hint that sends the model to a tool is only written when the
// session's registry has that tool: a front-end without sub-agent tools must
// not advertise them.
func TestPromptHintsNameOnlyRegisteredTools(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	wd := t.TempDir()
	cfg := config.DefaultConfig()
	store := subagent.NewTemplateStore(wd)
	if err := store.Save(subagent.NamedAgentTemplate{Name: "scout", Description: "reads the repo", SystemPrompt: "x"}); err != nil {
		t.Fatalf("save template: %v", err)
	}

	build := func(registry *tool.Registry) string {
		t.Helper()
		return BuildInteractiveSystemPrompt(cfg, wd, permission.SupervisedMode, registry, nil, nil, nil, "", "")
	}

	bare := tool.NewRegistry()
	if got := build(bare); strings.Contains(got, "## Named Subagents") {
		t.Fatal("a registry without use_namedagent still advertises named subagents")
	}
	if got := build(bare); strings.Contains(got, "## Persistent Teams") {
		t.Fatal("a registry without team_restore still advertises persistent teams")
	}

	full := tool.NewRegistry()
	if err := full.Register(hintProbeTool{name: "use_namedagent"}); err != nil {
		t.Fatal(err)
	}
	if got := build(full); !strings.Contains(got, "## Named Subagents") || !strings.Contains(got, "scout") {
		t.Fatal("the named-subagent hint is missing where use_namedagent is registered")
	}

	// Nothing is known about the tools of a caller that passes no registry:
	// its hints stay.
	if got := build(nil); !strings.Contains(got, "## Named Subagents") {
		t.Fatal("the hint was dropped for a caller without a registry")
	}
}

type hintProbeTool struct{ name string }

func (t hintProbeTool) Name() string                { return t.name }
func (t hintProbeTool) Description() string         { return t.name }
func (t hintProbeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t hintProbeTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}

// The persistent-teams hint names the owner session's own teams: the
// process-level owner for the home shell (BuildInteractiveSystemPrompt), the
// session stated explicitly for a Room seat (BuildInteractiveSystemPromptForSession)
// whose activations must not move the process owner (seat lifecycle audit G12).
func TestPersistentTeamsHintFollowsTheExplicitOwnerSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GGCODE_CONFIG", "")
	t.Cleanup(func() { swarm.SetProcessOwnerSession("") })
	write := func(sessionID, teamID, name string) {
		t.Helper()
		dir := filepath.Join(home, ".ggcode", "swarm", "teams", sessionID, teamID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		data, _ := json.Marshal(map[string]any{
			"teamID": teamID, "name": name, "leaderID": "leader-1",
			"createdAt": time.Now().UTC().Format(time.RFC3339), "updatedAt": time.Now().UTC().Format(time.RFC3339),
			"teammates": []map[string]any{{"id": "tm-1", "name": "alice", "role": "reviewer"}},
		})
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("home-sess", "team-home", "Home team")
	write("seat-sess", "team-seat", "Seat team")
	swarm.SetProcessOwnerSession("home-sess")

	registry := tool.NewRegistry()
	if err := registry.Register(hintProbeTool{name: "team_restore"}); err != nil {
		t.Fatal(err)
	}
	build := func(owner string) string {
		t.Helper()
		return BuildInteractiveSystemPromptForSession(&config.Config{}, t.TempDir(), permission.SupervisedMode, registry, nil, nil, nil, "", "", owner)
	}
	// No explicit owner: the process-level one, exactly as before.
	if got := build(""); !strings.Contains(got, "Home team") || strings.Contains(got, "Seat team") {
		t.Fatalf("the process owner's team must be listed, got %q", teamsSection(got))
	}
	// The seat's own session: its teams, and the process owner is untouched.
	if got := build("seat-sess"); !strings.Contains(got, "Seat team") || strings.Contains(got, "Home team") {
		t.Fatalf("the explicit owner's team must be listed, got %q", teamsSection(got))
	}
	if got := build(""); !strings.Contains(got, "Home team") {
		t.Fatal("an explicit build must not move the process owner session")
	}
	if teams := swarm.SummarizePersistedTeams(); len(teams) != 1 || teams[0].Name != "Home team" {
		t.Fatalf("process owner surface = %+v, want Home team", teams)
	}
}

func teamsSection(prompt string) string {
	i := strings.Index(prompt, "## Persistent Teams")
	if i < 0 {
		return ""
	}
	return prompt[i:]
}

func TestUsageCostUSDNeedsAMeteredRate(t *testing.T) {
	usage := provider.TokenUsage{InputTokens: 1_000_000, OutputTokens: 200_000, CacheRead: 500_000}

	// Unknown model on a plain endpoint: nothing to add up.
	if usd, ok := UsageCostUSD("nobody", "relay", "model-x", usage); ok || usd != 0 {
		t.Fatalf("unknown model priced at %v (known=%v)", usd, ok)
	}
	// A coding plan is a subscription: per-token cost is not a thing there.
	if usd, ok := UsageCostUSD("zhipu", "glm-coding-plan", "glm-5", usage); ok || usd != 0 {
		t.Fatalf("subscription priced at %v (known=%v)", usd, ok)
	}
}

func TestModelRateCostUSDMeteredFormula(t *testing.T) {
	rate := cost.ModelRate{
		Type:           cost.PricingPerToken,
		InputPerM:      2,
		OutputPerM:     8,
		CacheReadPerM:  0.2,
		CacheWritePerM: 1,
	}
	// 1M input, 0.2M output, 0.5M cache read, 0.1M cache write.
	usd, ok := rate.CostUSD(1_000_000, 200_000, 500_000, 100_000)
	if !ok {
		t.Fatal("a metered rate was not priced")
	}
	if want := 2.0 + 1.6 + 0.1 + 0.1; usd != want {
		t.Fatalf("cost %v, want %v", usd, want)
	}
	if _, ok := (cost.ModelRate{Type: cost.PricingSubscription}).CostUSD(1, 1, 0, 0); ok {
		t.Fatal("a subscription has a per-token price")
	}
}

// ---- from zz_session_cost_limit_test.go ----

func TestApplySessionCostLimitSubscriptionAndReset(t *testing.T) {
	cfg := &config.Config{Vendor: "kimi", Endpoint: "kimi", Model: "kimi-k2"}
	a := agent.NewAgent(nil, tool.NewRegistry(), "", 10)
	defer a.Close()

	ApplySessionCostLimit(a, cfg)
	if got := a.SessionCostLimit(); got != 0 {
		t.Fatalf("limit with cfg.SessionCostLimitUSD=0 should stay disabled, got %v", got)
	}

	cfg.SessionCostLimitUSD = 5.0
	ApplySessionCostLimit(a, cfg)
	if got := a.SessionCostLimit(); got != 5.0 {
		t.Fatalf("SessionCostLimit = %v, want 5.0", got)
	}

	if msg, stop := a.RecordSessionCostUsage(10_000_000, 10_000_000, 0, 0); msg != "" || stop {
		t.Fatalf("subscription model must accumulate $0, got msg=%q stop=%v", msg, stop)
	}
	if got := a.SessionCostSpent(); got != 0 {
		t.Fatalf("subscription spend = %v, want 0", got)
	}

	cfg.SessionCostLimitUSD = 0
	ApplySessionCostLimit(a, cfg)
	if got := a.SessionCostLimit(); got != 0 {
		t.Fatalf("reset semantics broken: SessionCostLimit = %v, want 0", got)
	}
}

// ---- from zz_session_index_handoff_test.go ----

// TestReleaseForRebuildWaitsForSessionIndexStartBeforeStop pins the
// session-index hand-off structurally. The -race it fixes is timing dependent
// (a core released before the sessionidxStart goroutine reached its
// WaitGroup Add-s), so the behavioural proof is the -race gate on
// TestWithoutSessionIndexHostTurnsTheElectionOff /
// TestReleaseForRebuildStopsCoreServicesAndKeepsLSP; this pin keeps the
// shape from regressing quietly:
//
//   - ReleaseForRebuild waits on c.sessionIndexStarted (through
//     waitForSessionIndexStart, bounded - see TestWaitForSessionIndexStartIsBounded)
//     before it calls c.sessionIndex.Stop();
//   - the goroutine BuildInteractiveRuntimeCore starts for the index runs
//     idxMgr.Start() and closes that channel in a defer of the same goroutine,
//     so the close happens after Start spawned the loop and janitor that
//     Stop's Wait covers - never before.
func TestReleaseForRebuildWaitsForSessionIndexStartBeforeStop(t *testing.T) {
	const path = "interactive_core.go"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	render := func(n ast.Node) string {
		var b strings.Builder
		if err := printer.Fprint(&b, fset, n); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	var release, build *ast.FuncDecl
	for _, d := range file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		switch fd.Name.Name {
		case "ReleaseForRebuild":
			if fd.Recv != nil && len(fd.Recv.List) == 1 && strings.Contains(render(fd.Recv.List[0].Type), "InteractiveRuntimeCore") {
				release = fd
			}
		case "BuildInteractiveRuntimeCore":
			build = fd
		}
	}
	if release == nil || build == nil {
		t.Fatal("ReleaseForRebuild / BuildInteractiveRuntimeCore not found in " + path)
	}

	body := render(release.Body)
	wait := strings.Index(body, "waitForSessionIndexStart(c.sessionIndexStarted")
	stop := strings.Index(body, "c.sessionIndex.Stop()")
	if wait < 0 || stop < 0 || wait > stop {
		t.Fatalf("ReleaseForRebuild must wait on c.sessionIndexStarted (waitForSessionIndexStart) before c.sessionIndex.Stop():\n%s", body)
	}
	// The expiry branch must log (#6251 review item 2): that line is the only
	// trace a Start() stuck on disk work leaves in a release. The branch is the
	// negated wait, so the log must sit right behind it, before the Stop.
	expiry := strings.Index(body, "!waitForSessionIndexStart(c.sessionIndexStarted")
	if expiry < 0 || expiry > stop {
		t.Fatalf("the bounded wait's expiry branch was not found before Stop():\n%s", body)
	}
	if logAt := strings.Index(body[expiry:], `debug.Log("sessionidx", "index Start did not return within`); logAt < 0 || expiry+logAt > stop {
		t.Fatalf("the expiry branch must debug.Log(\"sessionidx\", \"index Start did not return within ...\") before Stop():\n%s", body)
	}

	// The start is a safego.Go("agentruntime.sessionidxStart", func...) call
	// expression, not a go statement.
	var startCall *ast.CallExpr
	ast.Inspect(build.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Go" {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Value == `"agentruntime.sessionidxStart"` {
				startCall = call
			}
		}
		return true
	})
	if startCall == nil || len(startCall.Args) < 2 {
		t.Fatal("the safego.Go(\"agentruntime.sessionidxStart\", ...) call was not found in BuildInteractiveRuntimeCore")
	}
	fn, ok := startCall.Args[1].(*ast.FuncLit)
	if !ok {
		t.Fatalf("safego.Go(\"agentruntime.sessionidxStart\", ...) must take the function literal that runs idxMgr.Start(): %s", render(startCall))
	}
	var deferredClose, callsStart bool
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		switch s := n.(type) {
		case *ast.DeferStmt:
			if strings.Contains(render(s), "close(") {
				deferredClose = true
			}
		case *ast.ExprStmt:
			if strings.Contains(render(s), "idxMgr.Start()") {
				callsStart = true
			}
		}
		return true
	})
	if !deferredClose || !callsStart {
		t.Fatalf("the sessionidxStart goroutine must defer close(<started>) around idxMgr.Start():\n%s", render(fn))
	}
}

// ---- from zz_session_index_wait_test.go ----

// TestWaitForSessionIndexStartIsBounded pins the bound on the session-index
// hand-off wait (#6248 review item 1): a Start() that never returns must not
// block ReleaseForRebuild - the wait gives up after its timeout and the
// rebuild path goes on (the core is released, the manager stopped). The
// production bound is sessionIndexStartWait (2 s); the test passes its own
// short timeout so it runs in milliseconds.
func TestWaitForSessionIndexStartIsBounded(t *testing.T) {
	started := make(chan struct{}) // never closed: Start() hung on disk work
	const timeout = 20 * time.Millisecond
	t0 := time.Now()
	if waitForSessionIndexStart(started, timeout) {
		t.Fatalf("a hand-off that never comes must report false after %s", timeout)
	}
	if elapsed := time.Since(t0); elapsed > 2*time.Second {
		t.Fatalf("the bounded wait took %s, the rebuild path would be blocked", elapsed)
	}

	closed := make(chan struct{})
	close(closed)
	if !waitForSessionIndexStart(closed, timeout) {
		t.Fatal("a closed hand-off must report true")
	}
}

// TestSessionIndexStartWaitBoundIsTwoSeconds pins the production bound
// (#6251 review item 8): the structural pin in zz_session_index_handoff_test.go
// proves the wait sits before Stop, not the value passed to it. The TRIAGE
// row and the code comment both state 2 s; a silent change would move the
// worst-case ReleaseForRebuild latency without a word.
func TestSessionIndexStartWaitBoundIsTwoSeconds(t *testing.T) {
	if sessionIndexStartWait != 2*time.Second {
		t.Fatalf("sessionIndexStartWait = %s, want 2s", sessionIndexStartWait)
	}
}

// ---- from zz_share_snapshot_test.go ----

// 回归:daemon 模式此前未注入 SetTunnelStatusFn,/api/tunnel/status 恒全 false,
// webui 共享弹窗卡"等待二维码"。ShareStatusSnapshot 是 daemon 侧 share 面数据源。
func TestShareStatusSnapshotNoShare(t *testing.T) {
	h := &TunnelHost{}
	out := h.ShareStatusSnapshot()
	if out["active"] != false || out["starting"] != false || out["connected"] != false {
		t.Fatalf("expected all-false defaults, got %v", out)
	}
	if _, ok := out["qrcode_png_b64"]; ok {
		t.Fatalf("no active share: qrcode_png_b64 must be absent")
	}
}

func TestShareStatusSnapshotActiveSessionNoInfo(t *testing.T) {
	// 未 Start 的 session:Info()==nil → active=true 但无 url/qr/connected。
	h := &TunnelHost{}
	h.mu.Lock()
	h.activeShare = &tunnelSessionRef{session: tunnel.NewSession("wss://invalid.example", tunnel.WithClientMetadata("t", "v"))}
	h.mu.Unlock()
	out := h.ShareStatusSnapshot()
	if out["active"] != true {
		t.Fatalf("expected active=true, got %v", out)
	}
	if _, ok := out["connect_url"]; ok {
		t.Fatalf("info==nil: connect_url must be absent")
	}
	if out["connected"] == true {
		t.Fatalf("info==nil: connected must stay false, got %v", out)
	}
}

// 回归:TUI 关闭分享(closeTunnelGracefully → detachTunnelLifecycle)只清
// Model 侧 tunnelSession 并 DetachOnlineBroker,从不清理 TunnelHost.activeShare,
// 于是 ShareActive() 恒为 true,start_share 整个会话都被拒绝"already active"。
// ReleaseShare 由 detachTunnelLifecycle 调用:标记分享结束(不停 session/broker,
// 它们由调用方优雅关闭),并释放 P2P upgrade manager。
func TestReleaseShareClearsActiveRefWithoutStoppingSession(t *testing.T) {
	h := NewTunnelHost()
	sess := tunnel.NewSession("wss://invalid.example", tunnel.WithClientMetadata("t", "v"))
	broker := tunnel.NewBroker(sess)
	h.mu.Lock()
	h.activeShare = &tunnelSessionRef{session: sess, broker: broker}
	h.onlineBroker = broker
	h.mu.Unlock()
	h.AttachOnlineBroker(broker)
	if h.ShareStatusSnapshot()["active"] != true {
		t.Fatal("precondition: share must be active")
	}

	h.ReleaseShare()

	h.mu.Lock()
	activeRef, mgr, online := h.activeShare, h.upgradeMgr, h.onlineBroker
	h.mu.Unlock()
	if activeRef != nil || mgr != nil || online != nil {
		t.Fatalf("ReleaseShare must clear activeShare/upgradeMgr/onlineBroker, got ref=%v mgr=%v online=%v", activeRef != nil, mgr != nil, online != nil)
	}
	if out := h.ShareStatusSnapshot(); out["active"] != false {
		t.Fatalf("after ReleaseShare the share must be inactive, got %v", out)
	}
	// The session was NOT touched by ReleaseShare (the caller drains it).
	if sess.Info() != nil {
		t.Fatal("ReleaseShare must not mutate the session")
	}
	// Idempotent.
	h.ReleaseShare()
	if h.ShareStatusSnapshot()["active"] != false {
		t.Fatal("second ReleaseShare must be a no-op")
	}
}
