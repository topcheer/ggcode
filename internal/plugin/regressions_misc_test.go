// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package plugin

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/mcp"
	"github.com/topcheer/ggcode/internal/tool"
)

// ---- from zz_issue1601_test.go ----

func TestIssue1601_GrpcEntryNotFailed(t *testing.T) {
	m := NewManager()
	m.LoadAll([]config.PluginConfigEntry{{Name: "p", Type: "grpc", Command: []string{"x"}}})
	if len(m.results) == 0 {
		t.Fatal("expected a recorded result")
	}
	if !m.results[0].Success {
		t.Fatalf("grpc entry must not record failure, got %+v", m.results[0])
	}
}

// ---- from zz_issue2564_test.go ----

func cacheOKSnapshot() bool {
	mcpDisabledMu.Lock()
	defer mcpDisabledMu.Unlock()
	return mcpDisabledCacheOK
}

func writeRawDisabledBytes(t *testing.T, home string, raw []byte) {
	t.Helper()
	path := filepath.Join(home, ".ggcode", "disabled_mcp.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	resetDisabledCache()
}

func TestV2564CorruptFileColdToggleKeepsCacheCold(t *testing.T) {
	home := disabledTestHome(t)

	writeRawDisabledBytes(t, home, []byte(`{"global": ["context7"`))

	if err := SetMCPDisabledIn("", "alpha", true); err != nil {
		t.Fatalf("SetMCPDisabledIn: %v", err)
	}
	if cacheOKSnapshot() {
		t.Fatal("cacheOK=true after cold toggle against corrupt-but-readable file: empty truth was cached (#2564 regression)")
	}

	if !MCPDisabledIn("", "alpha") {
		t.Fatal("newly toggled entry not visible via read path")
	}
}

func TestV2564RepairClobberChainBroken(t *testing.T) {
	home := disabledTestHome(t)
	writeRawDisabledBytes(t, home, []byte(`{"global": ["context7"`))

	if err := SetMCPDisabledIn("", "alpha", true); err != nil {
		t.Fatalf("toggle #1: %v", err)
	}
	if cacheOKSnapshot() {
		t.Fatal("precondition: cache must be cold after corrupt-file toggle")
	}

	writeDisabledFile(t, home, disabledStore{
		Global:     []string{"context7"},
		Workspaces: map[string][]string{"/ws/proj": {"serena"}},
	})

	if err := SetMCPDisabledIn("", "beta", true); err != nil {
		t.Fatalf("toggle #2: %v", err)
	}

	global, ws := loadMCPDisabledBuckets()

	for _, name := range []string{"context7", "beta"} {
		if !global[name] {
			t.Fatalf("entry %q lost after post-repair toggle (repair-clobber chain): global=%v", name, global)
		}
	}
	if !ws["/ws/proj"]["serena"] {
		t.Fatal("workspace bucket entry serena lost after post-repair toggle")
	}
	if !cacheOKSnapshot() {
		t.Fatal("cache should be warm after successfully decoding the repaired store")
	}
}

func TestV2564MissingFileStillCaches(t *testing.T) {
	home := disabledTestHome(t)
	_ = home

	if err := SetMCPDisabledIn("/ws/x", "first", true); err != nil {
		t.Fatalf("SetMCPDisabledIn: %v", err)
	}
	if !cacheOKSnapshot() {
		t.Fatal("missing file must hydrate as cacheable (legitimately empty)")
	}
	if !MCPDisabledIn("/ws/x", "first") {
		t.Fatal("first toggle not visible")
	}
}

func TestV2564ZeroByteFileKeepsCacheCold(t *testing.T) {
	home := disabledTestHome(t)
	writeRawDisabledBytes(t, home, []byte{})

	if err := SetMCPDisabledIn("", "alpha", true); err != nil {
		t.Fatalf("SetMCPDisabledIn: %v", err)
	}
	if cacheOKSnapshot() {
		t.Fatal("cacheOK=true after cold toggle against 0-byte file: empty truth was cached")
	}
}

// ---- from zz_issue2779_test.go ----

func TestIssue2779InstallPropagatesHandlers(t *testing.T) {
	mgr := NewMCPManager(nil, tool.NewRegistry(), "")
	var sampled mcp.SamplingHandler = func(ctx context.Context, params mcp.SamplingParams) (*mcp.SamplingResult, error) {
		return nil, nil
	}
	var elicited mcp.ElicitationHandler = func(ctx context.Context, params mcp.ElicitationParams) (*mcp.ElicitationResult, error) {
		return nil, nil
	}
	mgr.SetSamplingHandler(sampled)
	mgr.SetElicitationHandler(elicited)

	err := mgr.Install(context.Background(), config.MCPServerConfig{
		Name:    "srv-2779",
		Command: "true",
	})
	if err != nil {
		t.Fatalf("Install: %v", err)
	}

	p := mgr.pluginByName("srv-2779")
	if p == nil {
		t.Fatal("installed plugin not found in manager")
	}
	if p.samplingHandler == nil {
		t.Fatal("sampling handler not propagated to runtime-installed plugin - reverse sampling requests will fail with -32601 (#2779: Install bypassed newPluginFromConfig)")
	}
	if p.elicitationHandler == nil {
		t.Fatal("elicitation handler not propagated to runtime-installed plugin (#2779)")
	}
}

// ---- from zz_issue3911_test.go ----

func TestIssue3911_ExecuteDoesNotWriteSharedBackingArray(t *testing.T) {
	shared := make([]string, 1, 8)
	shared[0] = "echo"

	a := &CommandTool{args: shared[0:1], execute: "/bin/echo", name: "a", description: "d"}
	b := &CommandTool{args: shared[0:1], execute: "/bin/echo", name: "b", description: "d"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = a.Execute(context.Background(), json.RawMessage(`{"args":"x y z"}`)) }()
		go func() { defer wg.Done(); _, _ = b.Execute(context.Background(), json.RawMessage(`{"args":"p q r"}`)) }()
	}
	wg.Wait()

	if shared[0] != "echo" {
		t.Fatalf("shared prefix mutated: %q", shared[0])
	}

	full := shared[:cap(shared)]
	for i := 1; i < len(full); i++ {
		if full[i] != "" {
			t.Fatalf("shared backing cell %d written: %q (Execute appended into the shared array)", i, full[i])
		}
	}

	if len(a.args) != 1 || a.args[0] != "echo" {
		t.Errorf("tool args mutated: %v", a.args)
	}
}

// ---- from zz_issue4042_test.go ----

func TestIssue4042ZeroToolRefreshNotFailed(t *testing.T) {
	src, err := os.ReadFile("mcp_loader.go")
	if err != nil {
		t.Fatalf("read mcp_loader.go: %v", err)
	}
	text := string(src)

	sig := strings.Index(text, "func (m *MCPPlugin) refreshTools(client *mcp.Client) (changed bool, count int, err error)")
	if sig < 0 {
		t.Fatal("refreshTools must return (changed, count, err) explicitly (#4042)")
	}

	errPath := strings.Index(text, "return false, 0, err")
	if errPath < 0 {
		t.Fatal("refreshTools error path must propagate err (#4042)")
	}

	caller := strings.Index(text, "changed, count, err := m.refreshTools(client)")
	if caller < 0 {
		t.Fatal("refreshToolsNow must receive the explicit error (#4042)")
	}
	window := text[caller : caller+600]
	if !strings.Contains(window, "if err != nil {\n\t\treturn RefreshFailed, 0") && !strings.Contains(window, "if err != nil {") {
		t.Fatal("refreshToolsNow must gate RefreshFailed on err != nil (#4042)")
	}
	for _, line := range strings.Split(window, "\n") {
		trimmedLine := strings.TrimSpace(line)
		if strings.HasPrefix(trimmedLine, "//") {
			continue
		}
		if strings.Contains(line, "count == 0 && !changed") {
			t.Fatal("ambiguous zero-count failure predicate still present (#4042 regression)")
		}
	}
}

// ---- from zz_issue4071_test.go ----

func TestIssue4071UnregisterSitesUseOwnedNames(t *testing.T) {
	src, err := os.ReadFile("mcp_loader.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)

	if !strings.Contains(text, "func (m *MCPPlugin) OwnedToolNames()") {
		t.Fatal("OwnedToolNames accessor missing (#4071)")
	}
	if strings.Count(text, ".OwnedToolNames()") < 4 {
		t.Fatal("the 4 indirect unregister paths must enumerate OwnedToolNames() (#4071)")
	}
	for _, m := range regexp.MustCompile(`range (previous|plugin|p)\.Info\(\)\.ToolNames`).FindAllString(text, -1) {
		t.Fatalf("unregister loop still keys on the Info() display snapshot: %q (#4071)", m)
	}

	for _, m := range regexp.MustCompile(`range\s+(\w+)\.ToolNames\(\)`).FindAllStringSubmatch(text, -1) {
		t.Fatalf("unregister-site still enumerates full ToolNames() via %q (#4071/#1594-A regression)", m[0])
	}

	if n := strings.Count(text, ".RegisteredNames()"); n < 5 {
		t.Fatalf("expected >=5 RegisteredNames() unregister sites, found %d", n)
	}
}

func TestIssue4071SkippedAdapterOwnsNothing(t *testing.T) {
	registry := tool.NewRegistry()
	tools := []mcp.ToolDefinition{{Name: "echo"}}

	first := mcp.NewAdapter("github", nil, tools)
	if err := first.RegisterTools(registry); err != nil {
		t.Fatalf("first register: %v", err)
	}
	if len(first.RegisteredNames()) != 1 {
		t.Fatalf("first adapter must own the tool, got %v", first.RegisteredNames())
	}

	second := mcp.NewAdapter("github", nil, tools)
	if err := second.RegisterTools(registry); err != nil {
		t.Fatalf("second register: %v", err)
	}
	if len(second.RegisteredNames()) != 0 {
		t.Fatalf("collision-skipped adapter must own nothing, got %v", second.RegisteredNames())
	}
	if len(second.ToolNames()) != 1 {
		t.Fatal("fixture premise: ToolNames still lists the definition (the trap)")
	}

	for _, tn := range second.RegisteredNames() {
		registry.Unregister(tn)
	}
	if _, ok := registry.Get(first.RegisteredNames()[0]); !ok {
		t.Fatal("sibling's tool was unregistered by the skipped adapter (#4071 core regression)")
	}
}
