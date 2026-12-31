// runtime_parity regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_runtime_parity_test.go ----

// parityProvider is a scripted streaming provider that also reports what a
// turn was given (system prompt, tools) and what it used (usage).
type parityProvider struct {
	calls  atomic.Int32
	events func(call int32) []provider.StreamEvent

	mu        sync.Mutex
	prompts   []string
	toolNames []string
}

func (p *parityProvider) Name() string { return "parity" }

func (p *parityProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return &provider.ChatResponse{Message: provider.Message{Role: "assistant", Content: []provider.ContentBlock{provider.TextBlock("unused")}}}, nil
}

func (p *parityProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 10, nil
}

func (p *parityProvider) ChatStream(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	call := p.calls.Add(1)
	p.mu.Lock()
	for _, m := range messages {
		if m.Role != "system" {
			continue
		}
		for _, b := range m.Content {
			if b.Text != "" {
				p.prompts = append(p.prompts, b.Text)
			}
		}
	}
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Name)
	}
	p.toolNames = names
	p.mu.Unlock()

	events := []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: "Done"},
		{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 1000, OutputTokens: 100}},
	}
	if p.events != nil {
		events = p.events(call)
	}
	ch := make(chan provider.StreamEvent, len(events)+1)
	go func() {
		defer close(ch)
		for _, e := range events {
			select {
			case <-ctx.Done():
				return
			case ch <- e:
			}
		}
	}()
	return ch, nil
}

func (p *parityProvider) systemPrompt() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.prompts) == 0 {
		return ""
	}
	return p.prompts[len(p.prompts)-1]
}

func (p *parityProvider) tools() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.toolNames...)
}

// parityEffortProvider is a parityProvider whose reasoning level can be set.
type parityEffortProvider struct {
	parityProvider
	effort string
}

func (p *parityEffortProvider) SetReasoningEffort(effort string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.effort = effort
}

func (p *parityEffortProvider) ReasoningEffort() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.effort
}

// parityTestEndpoint is what a test session's provider runs against.
var parityTestEndpoint = &config.ResolvedEndpoint{VendorID: "v", EndpointID: "e", Model: "m", ContextWindow: 200000, MaxTokens: 1000}

// parityWire drives a handler that runs on the application's runtime core,
// the way ggcode acp does, over the real request dispatch. Its first session
// lives in cwd.
type parityWire struct {
	*issue6009Wire
	core      *agentruntime.InteractiveRuntimeCore
	cfg       *config.Config
	cwd       string
	newResult map[string]interface{}
}

// parityConfig is the application's default configuration without a single
// endpoint: no vendor, no fallback. A test must never reach a real model,
// whatever key the environment or a shell profile holds.
func parityConfig() *config.Config {
	cfg := config.DefaultConfig()
	cfg.Vendor, cfg.Endpoint, cfg.Model = "", "", ""
	cfg.Vendors = map[string]config.VendorConfig{}
	cfg.Fallback = config.FallbackConfig{}
	cfg.Fallbacks = nil
	return cfg
}

func newParityWire(t *testing.T, cfg *config.Config, prov provider.Provider) *parityWire {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	// No credential from the invoking shell reaches the agent under test.
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.Contains(name, "API_KEY") || strings.Contains(name, "TOKEN") {
			t.Setenv(name, "")
		}
	}
	cwd := t.TempDir()

	policy := agentruntime.BuildInteractivePermissionPolicy(cfg, cwd, false)
	core, err := agentruntime.BuildInteractiveRuntimeCore(cfg, cwd, policy, agentruntime.WithoutSessionIndexHost())
	if err != nil {
		t.Fatalf("building runtime core: %v", err)
	}
	t.Cleanup(core.Close)

	buf := &zzSyncBuffer{}
	h := NewHandler(cfg, core.Registry, NewTransport(strings.NewReader(""), buf), prov)
	h.SetRuntime(core, cwd)
	h.sessionsDir = t.TempDir()
	h.initialized = true

	w := &parityWire{issue6009Wire: &issue6009Wire{t: t, buf: buf, h: h, answered: map[int64]bool{}}, core: core, cfg: cfg, cwd: cwd}
	w.newResult = w.openSession(cwd)
	return w
}

// openSession creates a session in dir and makes it the wire's session.
func (w *parityWire) openSession(dir string) map[string]interface{} {
	w.t.Helper()
	resp, _ := w.call("session/new", map[string]interface{}{"cwd": dir})
	mustSucceed(w.t, resp)
	result, _ := resp["result"].(map[string]interface{})
	w.sessionID, _ = result["sessionId"].(string)
	if w.sessionID == "" {
		w.t.Fatalf("session/new returned no sessionId: %v", resp)
	}
	return result
}

// useProvider makes the wire's session run on prov: the process
// configuration's endpoints are not real, so a turn needs the scripted one.
func (w *parityWire) useProvider(prov provider.Provider) {
	w.t.Helper()
	w.session().Runtime().SetProvider(prov, parityTestEndpoint)
}

func (w *parityWire) session() *Session {
	w.t.Helper()
	w.h.sessionsMu.RLock()
	defer w.h.sessionsMu.RUnlock()
	return w.h.sessions[w.sessionID]
}

// prompt sends text as the session's next prompt and returns what reached
// the wire before the response.
func (w *parityWire) prompt(text string) []map[string]interface{} {
	w.t.Helper()
	resp, before := w.call("session/prompt", map[string]interface{}{
		"sessionId": w.sessionID,
		"prompt":    []map[string]string{{"type": "text", "text": text}},
	})
	mustSucceed(w.t, resp)
	return before
}

func mustSucceed(t *testing.T, resp map[string]interface{}) {
	t.Helper()
	if err, ok := resp["error"]; ok {
		t.Fatalf("request failed: %v", err)
	}
}

func errorCode(t *testing.T, resp map[string]interface{}) float64 {
	t.Helper()
	err, ok := resp["error"].(map[string]interface{})
	if !ok {
		t.Fatalf("request succeeded where an error was expected: %v", resp)
	}
	code, _ := err["code"].(float64)
	return code
}

// updatesOfType lists the `update` objects of the session/update
// notifications of one kind in msgs.
func updatesOfType(msgs []map[string]interface{}, kind string) []map[string]interface{} {
	var out []map[string]interface{}
	for _, msg := range msgs {
		if msg["method"] != "session/update" {
			continue
		}
		params, _ := msg["params"].(map[string]interface{})
		update, _ := params["update"].(map[string]interface{})
		if update["sessionUpdate"] == kind {
			out = append(out, update)
		}
	}
	return out
}

// awaitUpdates waits for n session/update notifications of one kind to
// reach the wire after the last response and returns them.
func (w *parityWire) awaitUpdates(kind string, n int) []map[string]interface{} {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		updates := updatesOfType(w.messages(), kind)
		if len(updates) >= n {
			return updates
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("only %d of %d %s updates reached the wire; wire tail:\n%s", len(updates), n, kind, tailOf(w.buf.String(), 1500))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// updatesAround lists n updates of one kind a request caused: those that
// reached the wire before its response, then those that follow it.
func (w *parityWire) updatesAround(before []map[string]interface{}, kind string, n int) []map[string]interface{} {
	w.t.Helper()
	found := updatesOfType(before, kind)
	if len(found) >= n {
		return found
	}
	return append(found, w.awaitUpdates(kind, n-len(found))...)
}

func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// divergence describes where got stops carrying want, for a test message: it
// lines the two up on want's opening before comparing.
func divergence(got, want string) string {
	start := strings.Index(got, want[:min(40, len(want))])
	if start < 0 {
		return fmt.Sprintf("\n--- got does not contain want's opening ---\ngot: %.300q\nwant: %.300q", got, want)
	}
	got = got[start:]
	for i := 0; i < len(got) && i < len(want); i++ {
		if got[i] != want[i] {
			return fmt.Sprintf("\n--- first difference at byte %d of want ---\ngot: %.400q\nwant: %.400q", i, got[max(0, i-120):min(len(got), i+280)], want[max(0, i-120):min(len(want), i+280)])
		}
	}
	return fmt.Sprintf("\n--- one is a prefix of the other ---\ngot %d bytes, want %d bytes\ngot tail: %.300q", len(got), len(want), tailOf(got, 300))
}

func configOptionsOf(t *testing.T, v interface{}) []map[string]interface{} {
	t.Helper()
	// Through JSON, so that a decoded response and a handler's own value read alike.
	raws, _ := json.Marshal(v)
	var options []map[string]interface{}
	if err := json.Unmarshal(raws, &options); err != nil || options == nil {
		t.Fatalf("no config options in %s", raws)
	}
	return options
}

func optionByID(t *testing.T, options []map[string]interface{}, id string) map[string]interface{} {
	t.Helper()
	for _, option := range options {
		if option["id"] == id {
			return option
		}
	}
	t.Fatalf("no config option %q in %v", id, options)
	return nil
}

func optionValues(t *testing.T, option map[string]interface{}) []string {
	t.Helper()
	raw, ok := option["options"].([]interface{})
	if !ok {
		t.Fatalf("option %v has no options list", option)
	}
	out := make([]string, 0, len(raw))
	for _, o := range raw {
		choice, _ := o.(map[string]interface{})
		out = append(out, choice["value"].(string))
	}
	return out
}

func hasTool(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// An ACP session runs on what the interactive app runs on: the same tools -
// memory, recall, skills, sub-agents - not just the bare built-ins.
func TestSessionRuntimeGivesTheSessionTheAppsTools(t *testing.T) {
	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)

	names := w.session().Runtime().registry.ToolNames()
	for _, want := range []string{"save_memory", "delete_memory", "list_memory", "memory_recall", "recall_experience", "symbols", "recall_toolflow", "config", "skill", "create_skill", "spawn_agent", "use_namedagent", "wait_agent", "llm_call", "cancel_agent"} {
		if !hasTool(names, want) {
			t.Errorf("the session's tool scope lacks %q", want)
		}
	}

	// The session-only tools are the session's: the process registry that
	// every other session shares does not have them.
	shared := w.core.Registry.ToolNames()
	for _, own := range []string{"skill", "create_skill", "spawn_agent", "use_namedagent"} {
		if hasTool(shared, own) {
			t.Errorf("session-only tool %q leaked into the process registry", own)
		}
	}
}

func TestSessionToolsDoNotLeakBetweenSessions(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	firstScope := w.session().Runtime().registry

	w.openSession(t.TempDir())
	secondScope := w.session().Runtime().registry

	if err := firstScope.Register(parityProbeTool{name: "session_only"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := firstScope.Get("session_only"); !ok {
		t.Fatal("the session does not see its own tool")
	}
	if _, ok := secondScope.Get("session_only"); ok {
		t.Fatal("another session sees a tool that is not its own")
	}
	if _, ok := w.core.Registry.Get("session_only"); ok {
		t.Fatal("a session tool leaked into the process registry")
	}
}

// The turn's prompt is the interactive app's own, built by the builder the
// TUI builds it with, and the model is offered the session's tools.
func TestSessionPromptIsTheInteractiveAppsPrompt(t *testing.T) {
	cfg := parityConfig()
	cfg.ExtraPrompt = "Answer in haiku."
	prov := &parityProvider{}
	w := newParityWire(t, cfg, prov)
	w.useProvider(prov)

	w.prompt("fix the failing test")

	rt := w.session().Runtime()
	mode := permission.ParsePermissionMode(w.h.sessionMode(w.session()))
	// During the turn the scope also held the tools bound to the turn's
	// agent; the prompt lists them.
	duringTurn := rt.registry.NewScope()
	_ = duringTurn.Register(parityProbeTool{name: "compact_context"})
	_ = duringTurn.Register(parityProbeTool{name: "recall_compacted"})
	_ = duringTurn.Register(parityProbeTool{name: "set_goal"})
	_ = duringTurn.Register(parityProbeTool{name: "complete_goal"})
	_ = duringTurn.Register(parityProbeTool{name: "wait_for_external"})
	want := agentruntime.BuildInteractiveSystemPrompt(cfg, w.cwd, mode, duringTurn, rt.commands, rt.globalMemory, rt.projectMemory, "", "")
	if got := prov.systemPrompt(); !strings.Contains(got, want) {
		t.Fatalf("the session's system prompt does not carry the interactive app's.%s", divergence(got, want))
	}
	for _, want := range []string{"Answer in haiku.", "Available tools:", "## Skills", "## Memory", "## Phase loop"} {
		if !strings.Contains(prov.systemPrompt(), want) {
			t.Errorf("the system prompt lacks %q", want)
		}
	}
	if strings.Contains(prov.systemPrompt(), "Available tools: none") {
		t.Error("the system prompt still claims there are no tools")
	}
	// Tools the turn added for its agent go with it when the turn is over.
	offered := prov.tools()
	for _, want := range []string{"save_memory", "skill", "compact_context", "recall_compacted"} {
		if !hasTool(offered, want) {
			t.Errorf("the model was not offered %q", want)
		}
	}
	for _, gone := range []string{"compact_context", "recall_compacted"} {
		if _, ok := rt.registry.Get(gone); ok {
			t.Errorf("tool %q of the finished turn is still registered", gone)
		}
	}
}

// A session that lives in another directory than the process has that
// directory's skills, and is told its own slash commands.
func TestSessionInAnotherDirectoryHasItsOwnSkills(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})

	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, ".ggcode", "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".ggcode", "commands", "deploy.md"), []byte("---\ndescription: Ships it\n---\nDeploy $ARGS."), 0o644); err != nil {
		t.Fatal(err)
	}

	result := w.openSession(other)
	if _, ok := result["sessionId"]; !ok {
		t.Fatalf("session/new: %v", result)
	}
	rt := w.session().Runtime()
	if rt.commands == w.core.CommandManager {
		t.Fatal("a session of another directory shares the process directory's skills")
	}
	if _, ok := rt.commands.UserSlashCommands()["deploy"]; !ok {
		t.Fatal("the session does not see its directory's command")
	}
	if _, ok := w.core.CommandManager.UserSlashCommands()["deploy"]; ok {
		t.Fatal("the process directory's skills picked up another directory's command")
	}
	announced := w.awaitUpdates(UpdateAvailableCommands, 1)
	commands := announced[0]["availableCommands"].([]interface{})
	if len(commands) != 1 || commands[0].(map[string]interface{})["name"] != "deploy" {
		t.Fatalf("commands announced: %v", commands)
	}
	// It has the memory tools too, on its own project memory.
	if rt.projectMemory == w.core.ProjectAutoMem {
		t.Fatal("a session of another directory writes the process directory's project memory")
	}
	for _, want := range []string{"save_memory", "memory_recall"} {
		if !hasTool(rt.registry.ToolNames(), want) {
			t.Errorf("the session lacks %q", want)
		}
	}
}

// A slash command the user picked arrives as "/name args" and runs as the
// command's template, as it does when typed into the interactive app.
func TestSlashCommandRunsAsItsTemplate(t *testing.T) {
	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)

	cmdDir := filepath.Join(w.cwd, ".ggcode", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	command := "---\ndescription: Greets someone\nargument-hint: who to greet\n---\nSay hello to $ARGS, working in $DIR."
	if err := os.WriteFile(filepath.Join(cmdDir, "greet.md"), []byte(command), 0o644); err != nil {
		t.Fatal(err)
	}

	// A command file that appears while the session is open is announced.
	if got := updatesOfType(w.messages(), UpdateAvailableCommands); len(got) != 0 {
		t.Fatalf("a session without commands was told it has some: %v", got)
	}
	w.h.refreshSkills()
	announced := w.awaitUpdates(UpdateAvailableCommands, 1)
	commands := announced[0]["availableCommands"].([]interface{})
	if len(commands) != 1 {
		t.Fatalf("after adding the command file the list is %v", commands)
	}
	greet := commands[0].(map[string]interface{})
	if greet["name"] != "greet" || greet["description"] != "Greets someone" {
		t.Errorf("command announced as %v", greet)
	}
	if input, _ := greet["input"].(map[string]interface{}); input["hint"] != "who to greet" {
		t.Errorf("command input = %v, want the argument hint", greet["input"])
	}

	w.prompt("/greet world")
	want := "Say hello to world, working in " + w.cwd + "."
	if got := firstUserText(w.session().Messages()); got != want {
		t.Fatalf("the session recorded %q, want the expanded command %q", got, want)
	}

	// A slash that is not one of the session's commands is an ordinary prompt.
	w.prompt("/not-a-command stays")
	if got := lastUserText(w.session().Messages()); got != "/not-a-command stays" {
		t.Fatalf("an unknown command was rewritten to %q", got)
	}
}

// lastUserText is the text of the last user message that has any.
func lastUserText(msgs []Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != "user" {
			continue
		}
		for _, b := range msgs[i].Content {
			if (b.Type == "" || b.Type == "text") && strings.TrimSpace(b.Text) != "" {
				return b.Text
			}
		}
	}
	return ""
}

// The MCP servers a client sends with a session are connected into that
// session's tool scope, whichever request carried them - not into the
// registry every session of the process shares.
func TestSessionMCPServersGoToTheSessionsOwnScope(t *testing.T) {
	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)
	dead := []map[string]interface{}{{"name": "dead", "command": filepath.Join(t.TempDir(), "no-such-server")}}

	resp, _ := w.call("session/new", map[string]interface{}{"cwd": t.TempDir(), "mcpServers": dead})
	mustSucceed(t, resp)
	w.sessionID = resp["result"].(map[string]interface{})["sessionId"].(string)
	boundToScope := func(step string) {
		t.Helper()
		mgr := w.session().mcpManager
		if mgr == nil || mgr.registry != w.session().Runtime().registry {
			t.Fatalf("%s connected the servers into %v, want the session's own scope", step, mgr)
		}
	}
	boundToScope("session/new")

	// A stored session, loaded and then resumed with servers.
	w.prompt("leave a message")
	stored := w.sessionID
	cwd := w.session().CWD
	resp, _ = w.call("session/close", map[string]interface{}{"sessionId": stored})
	mustSucceed(t, resp)

	resp, _ = w.call("session/load", map[string]interface{}{"sessionId": stored, "cwd": cwd, "mcpServers": dead})
	mustSucceed(t, resp)
	boundToScope("session/load")
	resp, _ = w.call("session/close", map[string]interface{}{"sessionId": stored})
	mustSucceed(t, resp)

	resp, _ = w.call("session/resume", map[string]interface{}{"sessionId": stored, "cwd": cwd, "mcpServers": dead})
	mustSucceed(t, resp)
	boundToScope("session/resume")
	if _, ok := w.core.Registry.Get("mcp__dead__anything"); ok {
		t.Fatal("a session's server reached the process registry")
	}
}

// usage_update reports the context a turn has in use and what the session has
// cost so far; the figures carry over from turn to turn and from the file.
func TestUsageUpdateReportsContextAndCost(t *testing.T) {
	origCost := usageCostUSD
	usageCostUSD = func(vendor, endpoint, model string, usage provider.TokenUsage) (float64, bool) {
		return float64(usage.InputTokens) / 1000, true
	}
	t.Cleanup(func() { usageCostUSD = origCost })

	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)

	before := w.prompt("first")
	updates := updatesOfType(before, UpdateUsage)
	if len(updates) == 0 {
		t.Fatal("a turn sent no usage_update")
	}
	last := updates[len(updates)-1]
	if size, _ := last["size"].(float64); int(size) != parityTestEndpoint.ContextWindow {
		t.Errorf("size = %v, want the context window of the session's model", size)
	}
	if used, _ := last["used"].(float64); used <= 0 {
		t.Errorf("used = %v after a turn, want the context in use", used)
	}
	cost, _ := last["cost"].(map[string]interface{})
	if cost == nil || cost["currency"] != "USD" || cost["amount"].(float64) <= 0 {
		t.Errorf("cost = %v, want the metered cost of the turn in USD", last["cost"])
	}

	// The next turn adds to it: usage is the session's, not the turn's.
	second := w.prompt("second")
	secondUpdates := updatesOfType(second, UpdateUsage)
	firstCost := cost["amount"].(float64)
	secondCost := secondUpdates[len(secondUpdates)-1]["cost"].(map[string]interface{})["amount"].(float64)
	if secondCost <= firstCost {
		t.Errorf("cost did not accumulate over turns: %v then %v", firstCost, secondCost)
	}
	snap := w.session().UsageSnapshot()
	if snap.Total.InputTokens != 2000 {
		t.Errorf("session usage = %+v, want both turns' input", snap.Total)
	}

	// What a session used is stored with it: loaded again, it reports the
	// context its last turn left and what it has cost.
	if err := w.session().Save(w.session().SaveDir()); err != nil {
		t.Fatal(err)
	}
	w.h.sessionsMu.Lock()
	delete(w.h.sessions, w.sessionID)
	w.h.sessionsMu.Unlock()
	resp, _ := w.call("session/load", map[string]interface{}{"sessionId": w.sessionID, "cwd": w.cwd, "mcpServers": []interface{}{}})
	mustSucceed(t, resp)
	loaded := w.awaitUpdates(UpdateUsage, 1)
	if used, _ := loaded[0]["used"].(float64); int(used) != snap.ContextUsed {
		t.Errorf("used after load = %v, want the stored %d", used, snap.ContextUsed)
	}
	if got := loaded[0]["cost"].(map[string]interface{})["amount"].(float64); got != secondCost {
		t.Errorf("cost after load = %v, want the stored %v", got, secondCost)
	}
	if restored := w.session().UsageSnapshot(); restored.Total.InputTokens != 2000 {
		t.Errorf("usage was not restored with the session: %+v", restored.Total)
	}
}

// A usage update carries a size and the context in use, never a negative one,
// and no cost while nothing was metered.
func TestUsageUpdateShape(t *testing.T) {
	if got := usageUpdate(10, 0, UsageSnapshot{}); got != nil {
		t.Fatalf("a usage update went out without a context window: %v", got)
	}
	cost := 0.5
	got := usageUpdate(-3, 2000, UsageSnapshot{Cost: &cost})
	raw, _ := json.Marshal(got)
	if want := `{"sessionUpdate":"usage_update","used":0,"size":2000,"cost":{"amount":0.5,"currency":"USD"}}`; string(raw) != want {
		t.Fatalf("usage update = %s, want %s", raw, want)
	}
	got = usageUpdate(7, 2000, UsageSnapshot{})
	raw, _ = json.Marshal(got)
	if strings.Contains(string(raw), "cost") {
		t.Fatalf("a session without metered usage reports a cost: %s", raw)
	}
}

// A set-up session is announced once the client has its id: the response
// comes first, then the context the session starts with.
func TestSessionIsAnnouncedAfterTheResponse(t *testing.T) {
	w := newParityWire(t, parityModelConfig(), nil)

	msgs := w.awaitUpdates(UpdateUsage, 1)
	all := w.messages()
	if len(all) != 1 {
		t.Fatalf("%d messages followed the session/new response, want the one announcement: %v", len(all), all)
	}
	if all[0]["method"] != "session/update" {
		t.Fatalf("the message after the response is %v", all[0])
	}
	update := msgs[0]
	if update["sessionUpdate"] != UpdateUsage {
		t.Fatalf("announcement = %v, want usage_update", update)
	}
	if used, _ := update["used"].(float64); used != 0 {
		t.Errorf("a new session reports %v tokens in use, want 0", used)
	}
	if size, _ := update["size"].(float64); int(size) != 222000 {
		t.Errorf("a new session reports a window of %v, want its endpoint's 222000", size)
	}
	if _, hasCost := update["cost"]; hasCost {
		t.Error("a session that used nothing reports a cost")
	}
}

func parityModelConfig() *config.Config {
	cfg := parityConfig()
	cfg.Vendor, cfg.Endpoint, cfg.Model = "v1", "e1", "a"
	cfg.Vendors = map[string]config.VendorConfig{
		"v1": {Endpoints: map[string]config.EndpointConfig{
			"e1": {APIKey: "k1", BaseURL: "https://one.test", Protocol: "openai", SelectedModel: "a", Models: []string{"a", "b", "shared"}, ContextWindow: 222000, MaxTokens: 1000},
		}},
		"v2": {Endpoints: map[string]config.EndpointConfig{
			"e2": {APIKey: "k2", BaseURL: "https://two.test", Protocol: "openai", SelectedModel: "c", Models: []string{"c", "shared"}, ContextWindow: 111000, MaxTokens: 1000},
			// No key: listed nowhere, it cannot run.
			"e3": {BaseURL: "https://three.test", Protocol: "openai", SelectedModel: "d", Models: []string{"d"}},
		}},
	}
	return cfg
}

// The model selector lists the configured models, and choosing one switches
// the session - and only that session - without touching the configuration.
func TestModelOptionListsConfiguredModelsAndSwitches(t *testing.T) {
	cfg := parityModelConfig()
	w := newParityWire(t, cfg, nil)

	model := optionByID(t, configOptionsOf(t, w.newResult["configOptions"]), "model")
	if model["category"] != ConfigCategoryModel || model["type"] != "select" {
		t.Errorf("model option = %v, want a select of category %q", model, ConfigCategoryModel)
	}
	if model["currentValue"] != "v1/e1/a" {
		t.Errorf("currentValue = %v, want the configured selection", model["currentValue"])
	}
	// The session's endpoint comes first and is named by the model alone.
	want := []string{"v1/e1/a", "v1/e1/b", "v1/e1/shared", "v2/e2/c", "v2/e2/shared"}
	if got := optionValues(t, model); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("model choices = %v, want %v", got, want)
	}

	resp, _ := w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": "model", "value": "v2/e2/c"})
	mustSucceed(t, resp)
	result, _ := resp["result"].(map[string]interface{})
	model = optionByID(t, configOptionsOf(t, result["configOptions"]), "model")
	if model["currentValue"] != "v2/e2/c" {
		t.Errorf("currentValue after the switch = %v", model["currentValue"])
	}
	if sel := w.session().Selection(); sel == nil || *sel != (ModelSelection{Vendor: "v2", Endpoint: "e2", Model: "c"}) {
		t.Errorf("session selection = %v", sel)
	}
	// The choice is the session's: the configuration every other session
	// starts from is not changed.
	if cfg.Vendor != "v1" || cfg.Endpoint != "e1" || cfg.Model != "a" {
		t.Fatalf("the process configuration moved to %s/%s/%s", cfg.Vendor, cfg.Endpoint, cfg.Model)
	}

	// The next turn's agent runs on the new model, with its limits.
	loop := w.h.agentLoopForSession(w.session())
	if resolved := w.session().Runtime().Resolved(); resolved == nil || resolved.Model != "c" {
		t.Fatalf("the session's provider was not switched: %+v", resolved)
	}
	if got := loop.agent.ContextManager().ContextWindow(); got != 111000 {
		t.Errorf("the next turn's context window = %d, want the new endpoint's 111000", got)
	}
	loop.Dispose()
}

func TestModelValueForms(t *testing.T) {
	cfg := parityModelConfig()
	w := newParityWire(t, cfg, nil)

	set := func(value string) map[string]interface{} {
		resp, _ := w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": "model", "value": value})
		return resp
	}
	current := func() string {
		w.h.sessionsMu.RLock()
		defer w.h.sessionsMu.RUnlock()
		return w.h.sessions[w.sessionID].Selection().Model
	}

	// A name exactly one endpoint has is enough.
	resp := set("b")
	mustSucceed(t, resp)
	if current() != "b" {
		t.Fatalf("bare model name left the session on %q", current())
	}
	// A name two endpoints have is ambiguous.
	if resp := set("shared"); errorCode(t, resp) != ErrCodeInvalidParams || !strings.Contains(errMessage(resp), "several endpoints") {
		t.Fatalf("ambiguous model name: %v", resp)
	}
	// An id that names an endpoint without credentials does not run.
	if resp := set("v2/e3/d"); errorCode(t, resp) != ErrCodeInvalidParams || !strings.Contains(errMessage(resp), "cannot run") {
		t.Fatalf("keyless endpoint: %v", resp)
	}
	if current() != "b" {
		t.Fatalf("a refused switch moved the session to %q", current())
	}
	// An unknown model is invalid params, as is an unknown option.
	if resp := set("nobody/nothing/nowhere"); errorCode(t, resp) != ErrCodeInvalidParams || !strings.Contains(errMessage(resp), "unknown model") {
		t.Fatalf("unknown model: %v", resp)
	}
	if resp := set("no-such-model"); errorCode(t, resp) != ErrCodeInvalidParams {
		t.Fatalf("unknown bare name: %v", resp)
	}
	resp, _ = w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": "temperature", "value": "1"})
	if errorCode(t, resp) != ErrCodeInvalidParams {
		t.Fatalf("unknown option: %v", resp)
	}
}

func errMessage(resp map[string]interface{}) string {
	err, _ := resp["error"].(map[string]interface{})
	message, _ := err["message"].(string)
	return message
}

func TestSessionsKeepTheirOwnModel(t *testing.T) {
	cfg := parityModelConfig()
	w := newParityWire(t, cfg, nil)
	first := w.sessionID

	w.openSession(t.TempDir())
	second := w.sessionID

	resp, _ := w.call("session/set_config_option", map[string]interface{}{"sessionId": first, "configId": "model", "value": "v2/e2/c"})
	mustSucceed(t, resp)

	w.h.sessionsMu.RLock()
	_, secondSession := w.h.sessions[first], w.h.sessions[second]
	w.h.sessionsMu.RUnlock()
	if sel := secondSession.Selection(); sel != nil {
		t.Fatalf("the other session was switched too: %+v", sel)
	}
	if resolved := secondSession.Runtime().Resolved(); resolved == nil || resolved.Model != "a" {
		t.Fatalf("the other session now runs %v, want the configured model", resolved)
	}
	// Its selector still shows its own current model.
	model := optionByID(t, configOptionsOf(t, w.h.configOptionsFor(secondSession)), "model")
	if model["currentValue"] != "v1/e1/a" {
		t.Errorf("the other session's selector shows %v", model["currentValue"])
	}
}

// The thought level is offered where the model can be told how hard to
// reason, and a choice holds for the turn in flight and the turns after it.
func TestThoughtLevelOptionFollowsTheProvider(t *testing.T) {
	prov := &parityEffortProvider{}
	w := newParityWire(t, parityModelConfig(), prov)
	w.useProvider(prov)

	option := optionByID(t, configOptionsOf(t, w.h.configOptionsFor(w.session())), sessionConfigThoughtLevel)
	if option["category"] != ConfigCategoryThoughtLevel || option["currentValue"] != thoughtLevelAuto {
		t.Fatalf("thought level option = %v", option)
	}
	if got := optionValues(t, option); strings.Join(got, ",") != "auto,low,medium,high" {
		t.Errorf("thought levels = %v", got)
	}

	loop := w.h.agentLoopForSession(w.session())
	resp, _ := w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": sessionConfigThoughtLevel, "value": "high"})
	mustSucceed(t, resp)
	if got := loop.agent.ReasoningEffort(); got != "high" {
		t.Errorf("the turn in flight reasons at %q, want high", got)
	}
	loop.Dispose()
	// The turn is over and the loop gone: the next turn builds its own agent.
	w.h.sessionsMu.Lock()
	delete(w.h.agentLoops, w.sessionID)
	w.h.sessionsMu.Unlock()

	// The next turn starts at the chosen level, and the selector shows it.
	next := w.h.agentLoopForSession(w.session())
	if got := next.agent.ReasoningEffort(); got != "high" {
		t.Errorf("the next turn reasons at %q, want the chosen level", got)
	}
	next.Dispose()
	option = optionByID(t, configOptionsOf(t, w.h.configOptionsFor(w.session())), sessionConfigThoughtLevel)
	if option["currentValue"] != "high" {
		t.Errorf("selector shows %v after the choice", option["currentValue"])
	}
	// "auto" hands the level back to the model.
	resp, _ = w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": sessionConfigThoughtLevel, "value": "auto"})
	mustSucceed(t, resp)
	if effort := w.session().ReasoningEffort(); effort == nil || *effort != "" {
		t.Errorf("session effort = %v, want the model's own level", effort)
	}
	// A level that does not exist is refused.
	resp, _ = w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": sessionConfigThoughtLevel, "value": "max"})
	if errorCode(t, resp) != ErrCodeInvalidParams {
		t.Fatalf("unknown thought level: %v", resp)
	}
}

func TestNoThoughtLevelWhereTheModelHasNone(t *testing.T) {
	// No endpoints: the session's provider is the plain scripted one, which
	// takes no reasoning level.
	w := newParityWire(t, &config.Config{}, &parityProvider{})
	for _, option := range configOptionsOf(t, w.h.configOptionsFor(w.session())) {
		if option["id"] == sessionConfigThoughtLevel {
			t.Fatal("a thought level is offered for a model that cannot be told one")
		}
	}
	resp, _ := w.call("session/set_config_option", map[string]interface{}{"sessionId": w.sessionID, "configId": sessionConfigThoughtLevel, "value": "high"})
	if errorCode(t, resp) != ErrCodeInvalidParams {
		t.Fatalf("setting an unoffered thought level: %v", resp)
	}
}

// session/set_title names a session; from then on the agent leaves the title
// alone.
func TestSessionSetTitleStoresAndOutranksGeneratedTitles(t *testing.T) {
	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)

	resp, before := w.call("session/set_title", map[string]interface{}{"sessionId": w.sessionID, "title": "  Investigate\n   the   timeout  "})
	mustSucceed(t, resp)
	result, _ := resp["result"].(map[string]interface{})
	if result["title"] != "Investigate the timeout" {
		t.Errorf("stored title = %q, want the normalized one", result["title"])
	}
	info := w.updatesAround(before, UpdateSessionInfo, 1)
	if info[0]["title"] != "Investigate the timeout" {
		t.Fatalf("session_info_update after set_title = %v", info)
	}
	if _, err := time.Parse(time.RFC3339, info[0]["updatedAt"].(string)); err != nil {
		t.Errorf("updatedAt = %q, not an ISO 8601 timestamp: %v", info[0]["updatedAt"], err)
	}

	// A generated title never replaces the client's.
	w.prompt("fix the flaky integration test once and for all")
	if got := w.session().Title(); got != "Investigate the timeout" {
		t.Fatalf("the client's title was replaced by %q", got)
	}
	time.Sleep(50 * time.Millisecond)
	if got := updatesOfType(w.messages(), UpdateSessionInfo); len(got) != 0 {
		t.Fatalf("the agent announced a title of its own over the client's: %v", got)
	}

	// A title without text is not a title.
	resp, _ = w.call("session/set_title", map[string]interface{}{"sessionId": w.sessionID, "title": " \n\t "})
	if errorCode(t, resp) != ErrCodeInvalidParams {
		t.Fatalf("blank title accepted: %v", resp)
	}
	// A session that does not exist is -32002, and names the session.
	resp, _ = w.call("session/set_title", map[string]interface{}{"sessionId": "0123456789abcdef0123456789abcdef", "title": "x"})
	if code := errorCode(t, resp); code != ErrCodeResourceNotFound {
		t.Fatalf("unknown session got code %v, want %v", code, ErrCodeResourceNotFound)
	}
	err, _ := resp["error"].(map[string]interface{})
	if data, _ := err["data"].(map[string]interface{}); data["sessionId"] != "0123456789abcdef0123456789abcdef" {
		t.Errorf("error data = %v, want the session id", err["data"])
	}
}

// A session the client found through session/list need not be active to be
// renamed: it is renamed where it is stored.
func TestSessionSetTitleRenamesAStoredSession(t *testing.T) {
	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)
	w.prompt("write the release notes for the migration")
	saveDir := w.session().SaveDir()

	resp, _ := w.call("session/close", map[string]interface{}{"sessionId": w.sessionID})
	mustSucceed(t, resp)

	resp, _ = w.call("session/set_title", map[string]interface{}{"sessionId": w.sessionID, "title": "Release notes"})
	mustSucceed(t, resp)
	stored, err := LoadSession(saveDir, w.sessionID)
	if err != nil {
		t.Fatalf("stored session: %v", err)
	}
	if stored.Title() != "Release notes" {
		t.Errorf("stored title = %q", stored.Title())
	}
	// The list the client shows carries it too.
	resp, _ = w.call("session/list", map[string]interface{}{"cwd": w.cwd})
	mustSucceed(t, resp)
	sessions := resp["result"].(map[string]interface{})["sessions"].([]interface{})
	if len(sessions) != 1 || sessions[0].(map[string]interface{})["title"] != "Release notes" {
		t.Errorf("session/list = %v", sessions)
	}
}

// The title comes from the first message the way the interactive app derives
// it: at once when the message says something, otherwise from the first run.
func TestTitleFollowsTheFirstMessageAndTheFirstRun(t *testing.T) {
	prov := &parityProvider{}
	w := newParityWire(t, parityConfig(), prov)
	w.useProvider(prov)

	before := w.prompt("Fix the `nil` map crash in https://example.com/issue when a skill is missing")
	info := updatesOfType(before, UpdateSessionInfo)
	if len(info) != 1 {
		t.Fatalf("the client got %v title announcements for the first message", len(info))
	}
	if info[0]["title"] != "Fix the nil map crash in when a skill is missing" {
		t.Errorf("title = %q", info[0]["title"])
	}

	// A message that says nothing ("hi") is not a title: the first run's
	// shape becomes one.
	prov2 := &parityProvider{}
	prov2.events = func(call int32) []provider.StreamEvent {
		if call == 1 {
			args, _ := json.Marshal(map[string]string{"path": "."})
			return []provider.StreamEvent{
				{Type: provider.StreamEventText, Text: "Looking"},
				{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "call-1", Name: "list_directory", Arguments: args}},
			}
		}
		return []provider.StreamEvent{
			{Type: provider.StreamEventText, Text: "Done"},
			{Type: provider.StreamEventDone, Usage: &provider.TokenUsage{InputTokens: 10}},
		}
	}
	w.openSession(t.TempDir())
	w.useProvider(prov2)
	before = w.prompt("hi")
	// Nothing was announced for the message itself; what the first run is
	// announced as is its shape, not "hi".
	announced := updatesOfType(before, UpdateSessionInfo)
	if len(announced) != 1 || announced[0]["title"] != "Agent task (1 tool calls)" {
		t.Fatalf("the first run was announced as %v", announced)
	}
	if got := w.session().Title(); got != "Agent task (1 tool calls)" {
		t.Fatalf("title after the first run = %q", got)
	}
	// Later runs leave it alone.
	w.prompt("and again")
	if got := w.session().Title(); got != "Agent task (1 tool calls)" {
		t.Fatalf("title changed on a later run: %q", got)
	}
}

// Changing the mode keeps both API generations in sync: the mode for clients
// on the modes field, the configuration state for clients on config options.
func TestModeSwitchKeepsBothAPIsInSync(t *testing.T) {
	w := newParityWire(t, parityConfig(), &parityProvider{})
	target := "bypass"
	if !permission.IsSwitchableModeID(target) {
		target = permission.BypassMode.String()
	}

	resp, before := w.call("session/set_mode", map[string]interface{}{"sessionId": w.sessionID, "modeId": target})
	mustSucceed(t, resp)

	var kinds []string
	for _, update := range append(w.updatesAround(before, UpdateCurrentMode, 1), w.updatesAround(before, UpdateConfigOption, 1)...) {
		kinds = append(kinds, update["sessionUpdate"].(string))
		if update["sessionUpdate"] == UpdateCurrentMode && update["currentModeId"] != target {
			t.Errorf("current_mode_update = %v", update)
		}
		if update["sessionUpdate"] == UpdateConfigOption {
			mode := optionByID(t, configOptionsOf(t, update["configOptions"]), sessionConfigMode)
			if mode["currentValue"] != target {
				t.Errorf("the mode selector still shows %v", mode["currentValue"])
			}
		}
	}
	for _, msg := range w.messages() {
		if msg["method"] != "session/update" {
			t.Errorf("a message that is not a notification followed set_mode: %v", msg)
		}
	}
	sort.Strings(kinds)
	if strings.Join(kinds, ",") != UpdateConfigOption+","+UpdateCurrentMode {
		t.Errorf("notifications after set_mode = %v", kinds)
	}
}

type parityProbeTool struct{ name string }

func (t parityProbeTool) Name() string                { return t.name }
func (t parityProbeTool) Description() string         { return t.name }
func (t parityProbeTool) Parameters() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (t parityProbeTool) Execute(context.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}
