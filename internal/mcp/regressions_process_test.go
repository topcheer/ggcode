// Process-exit regression pins for the Room-host zombie leak (2027-01-02).
package mcp

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// A stdio server's direct child can exit while a descendant still holds the
// inherited stderr pipe. The process watcher used to wait for stderr EOF before
// calling cmd.Wait(), so the exited direct child stayed a zombie for the life of
// the parent. Wait must happen on process exit, not on pipe EOF.
func TestStdioProcessIsReapedWhenDescendantHoldsStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses /bin/sh and a background descendant")
	}

	client := NewClientFromConfig(config.MCPServerConfig{
		Name:    "reap-descendant-stderr",
		Type:    "stdio",
		Command: "/bin/sh",
		// The shell exits at once; sleep keeps the inherited stderr pipe open.
		Args: []string{"-c", "sleep 30 >&2 & exit 0"},
	})
	if err := client.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	select {
	case <-client.procWaitDone:
	case <-time.After(5 * time.Second):
		tr := client.snapshotTransport()
		pid := 0
		if tr.cmd != nil && tr.cmd.Process != nil {
			pid = tr.cmd.Process.Pid
		}
		t.Fatalf("MCP child pid %d was not reaped while a descendant held stderr", pid)
	}

	tr := client.snapshotTransport()
	if tr.cmd == nil {
		t.Fatal("process watcher cleared the command before the test could inspect ProcessState")
	}
	if tr.cmd.ProcessState == nil {
		t.Fatalf("MCP child pid %d has no ProcessState: cmd.Wait did not run", tr.cmd.Process.Pid)
	}
}
