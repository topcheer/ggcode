package agentruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lsp"
	"github.com/topcheer/ggcode/internal/plugin"
)

// The test binary doubles as a minimal stdio MCP server for the release test
// below (the os.Args[0] helper-process pattern): it records its pid, touches a
// heartbeat file while alive, answers the initialize handshake and
// tools/list, and otherwise waits on stdin. It only serves when the parent
// sets fakeMCPServerPIDEnv; a plain `go test` run leaves it a no-op.
const (
	fakeMCPServerPIDEnv  = "GGCODE_TEST_FAKE_MCP_SERVER_PID"
	fakeMCPServerBeatEnv = "GGCODE_TEST_FAKE_MCP_SERVER_BEAT"
)

func TestHelperFakeMCPServerProcess(t *testing.T) {
	pidFile := os.Getenv(fakeMCPServerPIDEnv)
	if pidFile == "" {
		return
	}
	_ = os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o644)
	if beatFile := os.Getenv(fakeMCPServerBeatEnv); beatFile != "" {
		go func() {
			for {
				_ = os.WriteFile(beatFile, []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644)
				time.Sleep(100 * time.Millisecond)
			}
		}()
	}

	in := bufio.NewReader(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			os.Exit(0)
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal([]byte(line), &req) != nil || len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		var result interface{}
		switch req.Method {
		case "initialize":
			result = map[string]interface{}{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
				"serverInfo":      map[string]interface{}{"name": "fake", "version": "0"},
			}
		case "tools/list":
			result = map[string]interface{}{"tools": []interface{}{}}
		default:
			result = map[string]interface{}{}
		}
		if err := enc.Encode(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			os.Exit(0)
		}
	}
}

func fakeMCPServerInfo(core *InteractiveRuntimeCore) *plugin.MCPServerInfo {
	infos := core.MCPManager.Snapshot()
	for i := range infos {
		if infos[i].Name == "fake" {
			return &infos[i]
		}
	}
	return nil
}

func beatAge(beatFile string) time.Duration {
	st, err := os.Stat(beatFile)
	if err != nil {
		return 0
	}
	return time.Since(st.ModTime())
}

// A desktop-style front-end rebuilds the core in-process on every InitAgent
// re-entry (/clear, session switch, workspace switch). ReleaseForRebuild is
// what it calls on the previous core, so it has to stop everything the old
// core started - MCP server process included, background context, session
// index loop - while leaving the process-global LSP sessions alone (they are
// shared with the next core and lsp.ShutdownAll cannot be undone).
func TestReleaseForRebuildStopsCoreServicesAndKeepsLSP(t *testing.T) {
	wd := t.TempDir()
	pidFile := filepath.Join(t.TempDir(), "fake-mcp.pid")
	beatFile := filepath.Join(t.TempDir(), "fake-mcp.beat")

	cfg := config.DefaultConfig()
	cfg.MCPServers = []config.MCPServerConfig{{
		Name:    "fake",
		Type:    "stdio",
		Command: os.Args[0],
		Args:    []string{"-test.run=^TestHelperFakeMCPServerProcess$"},
		Env: map[string]string{
			fakeMCPServerPIDEnv:  pidFile,
			fakeMCPServerBeatEnv: beatFile,
		},
	}}
	policy := BuildInteractivePermissionPolicy(cfg, wd, false)
	core, err := BuildInteractiveRuntimeCore(cfg, wd, policy, WithoutSessionIndexHost())
	if err != nil {
		t.Fatalf("BuildInteractiveRuntimeCore: %v", err)
	}
	// Not Close(): that is the process-final path (lsp.ShutdownAll is a
	// one-shot) and must not run inside a test binary.
	t.Cleanup(core.ReleaseForRebuild)

	core.StartBackgroundServices()
	if core.mcpCtx == nil || core.mcpCtx.Err() != nil {
		t.Fatal("expected a live background context after StartBackgroundServices")
	}
	if core.sessionIndex == nil {
		t.Fatal("expected the core to own the session index manager it started")
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		info := fakeMCPServerInfo(core)
		if info != nil && info.Status == plugin.MCPStatusConnected {
			break
		}
		if time.Now().After(deadline) {
			status, statusErr := "(missing)", ""
			if info != nil {
				status, statusErr = string(info.Status), info.Error
			}
			t.Fatalf("fake MCP server never connected (status %s, error %q)", status, statusErr)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(pidFile); err != nil {
		t.Fatalf("fake MCP server did not record its pid: %v", err)
	}
	for beatAge(beatFile) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("fake MCP server never started its heartbeat")
		}
		time.Sleep(20 * time.Millisecond)
	}

	core.ReleaseForRebuild()

	if !errors.Is(core.mcpCtx.Err(), context.Canceled) {
		t.Fatalf("background context must be cancelled by release, got %v", core.mcpCtx.Err())
	}
	if info := fakeMCPServerInfo(core); info != nil && info.Status == plugin.MCPStatusConnected {
		t.Fatal("MCP plugin still connected after release")
	}
	if core.sessionIndex != nil {
		t.Fatal("session index manager must be cleared once stopped")
	}
	if core.memReclaimStop != nil {
		t.Fatal("memreclaim stop must be consumed by release")
	}

	// The spawned stdio server process must die with the core: its heartbeat
	// goes stale within the observation window.
	for beatAge(beatFile) <= 1500*time.Millisecond {
		if time.Now().After(deadline) {
			pid, _ := os.ReadFile(pidFile)
			t.Fatalf("MCP server process (pid %s) outlived the released core; heartbeat age %s",
				strings.TrimSpace(string(pid)), beatAge(beatFile))
		}
		time.Sleep(100 * time.Millisecond)
	}

	// LSP sessions are process-global: a release must not shut them down,
	// or every LSP call of the NEXT core fails with "LSP sessions are shut
	// down". Point the go server at a missing binary: the call must fail on
	// the launch, not on a closed session manager.
	prev := lsp.ServerOverrides()
	t.Cleanup(func() { lsp.SetServerOverrides(prev) })
	lsp.SetServerOverrides(map[string]config.LSPServerConfig{"go": {Binary: filepath.Join(t.TempDir(), "missing-lsp-binary")}})
	_, hoverErr := lsp.Hover(context.Background(), wd, "a.go", lsp.Position{})
	if hoverErr == nil {
		t.Fatal("expected the missing LSP binary to fail the hover")
	}
	if strings.Contains(hoverErr.Error(), "shut down") {
		t.Fatalf("release must not shut the process-global LSP sessions down: %v", hoverErr)
	}

	// Idempotent: a second release (Close after a rebuild, or two re-entries
	// with nothing in between) must be a no-op, not a panic or a double stop.
	core.ReleaseForRebuild()
}
