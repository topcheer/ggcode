package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commandspkg "github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/tui2"
)

func writeCommand(t *testing.T, dir, name, frontmatter, body string) {
	t.Helper()
	p := filepath.Join(dir, ".ggcode", "commands", name+".md")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("---\n"+frontmatter+"---\n"+body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The catalog exposes .ggcode/commands/*.md as /name with $DIR/$ARGS
// expansion and usage recording; agent-only commands are refused and
// unknown names fall through (audit F1, S1#86, S2#108, S6#65).
func TestTUI2CustomCommandsCatalogOverRealManager(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // skill_usage.json lives under HOME
	// commands.RecordUsage debounces per skill name for a minute in
	// process-global state (lastWriteByName) that this package cannot reset, so
	// a fixed name is swallowed under -count=N and the file never appears under
	// the second run's HOME. A name per run keeps the recording path honest.
	name := fmt.Sprintf("deploy-%d", time.Now().UnixNano())
	dir := t.TempDir()
	writeCommand(t, dir, name, "description: Deploy the app\nargument-hint: <target>\n", "Deploy the project to $ARGS from $DIR.\n")
	writeCommand(t, dir, "internal", "description: agent only\nuser-invocable: false\n", "Internal helper.\n")
	mgr := commandspkg.NewManager(dir)
	cat := newTUI2CustomCommands(mgr, func() string { return dir })

	infos := cat.CustomCommands()
	if len(infos) != 1 || infos[0].Name != name || infos[0].Description != "Deploy the app" || infos[0].ArgumentHint != "<target>" {
		t.Fatalf("CustomCommands = %+v", infos)
	}
	got, err := cat.ExpandCustomCommand(name, "staging")
	if err != nil || got != "Deploy the project to staging from "+dir+"." {
		t.Fatalf("ExpandCustomCommand = %q, %v", got, err)
	}
	if _, err := cat.ExpandCustomCommand("internal", ""); err == nil || !strings.Contains(err.Error(), "agent-only") {
		t.Fatalf("agent-only command error = %v", err)
	}
	if _, err := cat.ExpandCustomCommand("nope", ""); !errors.Is(err, tui2.ErrUnknownCustomCommand) {
		t.Fatalf("unknown command error = %v, want ErrUnknownCustomCommand", err)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".ggcode", "skill_usage.json")); err != nil {
		t.Fatalf("usage was not recorded: %v", err)
	}
}

// A command file added after startup is picked up by the reload loop's
// manager.Reload (the loop itself is a 2 s ticker; only the reload path is
// asserted here).
func TestTUI2CommandReloadPicksUpNewFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	mgr := commandspkg.NewManager(dir)
	cat := newTUI2CustomCommands(mgr, func() string { return dir })
	if len(cat.CustomCommands()) != 0 {
		t.Fatalf("fresh project has commands: %+v", cat.CustomCommands())
	}
	writeCommand(t, dir, "late", "description: added later\n", "Late $ARGS\n")
	if !mgr.Reload() {
		t.Fatal("Reload() = false after adding a command file")
	}
	infos := cat.CustomCommands()
	if len(infos) != 1 || infos[0].Name != "late" {
		t.Fatalf("CustomCommands after reload = %+v", infos)
	}
	if stop := startTUI2CommandReload(mgr, func() {}); stop == nil {
		t.Fatal("reload loop stop func is nil")
	} else {
		stop()
	}
	if stop := startTUI2CommandReload(nil, nil); stop == nil {
		t.Fatal("nil manager must still return a stop func")
	} else {
		stop()
	}
}
