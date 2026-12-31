package tui2

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/memory"
)

// /memory forget|restore|forgotten|clear drive the real auto-memory store
// (the legacy handleMemoryCommand semantics): forget is a restorable soft
// delete, restore lifts it, clear needs the confirm word and then removes
// every memory file.
func TestMemorySlashForgetsRestoresAndClears(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store := memory.NewProjectAutoMemory(t.TempDir())
	if store == nil {
		t.Fatal("NewProjectAutoMemory returned nil for a scratch project")
	}
	if err := store.SaveMemoryWithSource("deploy-notes", "Use blue-green deploys", "test"); err != nil {
		t.Fatalf("save memory: %v", err)
	}
	memFile := filepath.Join(store.Dir(), "deploy-notes.md")
	if _, err := os.Stat(memFile); err != nil {
		t.Fatalf("precondition: memory file missing: %v", err)
	}
	sh, app := newAdminShell(t, func(o *Options) { o.MemoryAdmin = store })

	if got := slashReply(t, app, sh, "/memory forget"); !strings.Contains(got, "Usage: /memory forget <key> | /memory restore <key> | /memory forgotten") {
		t.Fatalf("forget usage = %q", got)
	}
	if got := slashReply(t, app, sh, "/memory forget deploy-notes"); !strings.Contains(got, `Memory "deploy-notes" forgotten (restorable via /memory restore until next GC).`) {
		t.Fatalf("forget reply = %q", got)
	}
	// The legacy semantics: the file stays until GC; the sidecar marks it.
	if _, err := os.Stat(memFile); err != nil {
		t.Fatalf("forget must be a soft delete, file gone: %v", err)
	}
	if got := slashReply(t, app, sh, "/memory forgotten"); !strings.Contains(got, "Forgotten memories:") || !strings.Contains(got, "deploy-notes") {
		t.Fatalf("forgotten listing = %q", got)
	}
	if got := slashReply(t, app, sh, "/memory restore deploy-notes"); !strings.Contains(got, `Memory "deploy-notes" restored.`) {
		t.Fatalf("restore reply = %q", got)
	}
	if items := store.ListForgotten(); len(items) != 0 {
		t.Fatalf("restore left %v forgotten", items)
	}
	if got := slashReply(t, app, sh, "/memory forgotten"); !strings.Contains(got, "No forgotten memories.") {
		t.Fatalf("empty forgotten listing = %q", got)
	}
	if got := slashReply(t, app, sh, "/memory restore deploy-notes"); !strings.Contains(got, "Restoring memory failed:") {
		t.Fatalf("restoring a live memory should fail: %q", got)
	}

	// clear asks first; the files survive until the confirm word.
	if got := slashReply(t, app, sh, "/memory clear"); !strings.Contains(got, "/memory clear deletes every auto memory file for good. Re-run as /memory clear confirm.") {
		t.Fatalf("clear confirmation = %q", got)
	}
	if _, err := os.Stat(memFile); err != nil {
		t.Fatalf("clear without confirm removed the file: %v", err)
	}
	if got := slashReply(t, app, sh, "/memory clear confirm"); !strings.Contains(got, "All auto memories cleared.") {
		t.Fatalf("clear reply = %q", got)
	}
	if _, err := os.Stat(memFile); !os.IsNotExist(err) {
		t.Fatalf("clear confirm left the memory file behind (err=%v)", err)
	}

	// Without a store the subcommands say so; a bare /memory still falls
	// through to the instructions panel.
	sh2, app2 := newAdminShell(t, nil)
	for _, cmd := range []string{"/memory forget x", "/memory restore x", "/memory forgotten", "/memory clear confirm"} {
		if got := slashReply(t, app2, sh2, cmd); !strings.Contains(got, "Auto memory is not available in this session.") {
			t.Fatalf("%s without a store = %q", cmd, got)
		}
	}
	if handled := uiEval(t, app2, func() bool { return sh2.handleMemorySlash("") }); handled {
		t.Fatal("bare /memory must fall through to the instructions panel")
	}
	if handled := uiEval(t, app2, func() bool { return sh2.handleMemorySlash("bogus") }); handled {
		t.Fatal("an unknown /memory argument must fall through to the instructions panel")
	}
}
