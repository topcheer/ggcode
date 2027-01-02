// Load must not rewrite a config it would not change.
//
// 2027-01-02 13:20:13: a verification program's config.Load rewrote
// ggcode.yaml / mcp_servers.yaml / vendors.yaml / im.yaml on the shared host
// byte-identically - only the mtimes moved - and all 35 seats' hot-reload
// watchers fired over it. writeSecureConfigFile now skips a write whose bytes
// are already on disk; these pins hold that for the write primitive, for an
// already-migrated config, and for a legacy config (migrated exactly once).
package config

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// captureConfigDebug records debug lines emitted while it is active.
func captureConfigDebug(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var lines []string
	debug.SetLiveSink(func(_ string, msg string) {
		mu.Lock()
		lines = append(lines, msg)
		mu.Unlock()
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), lines...)
	}
}

type fileSnap struct {
	data  []byte
	mtime time.Time
}

// pinConfigDir stamps every config file in dir (lock files aside) with a
// fixed past mtime and returns the snapshot a later Load is compared against.
// A fixed past time, not "now": a rewrite stamps the current time, which is
// distinguishable on every filesystem's mtime granularity.
func pinConfigDir(t *testing.T, dir string, at time.Time) map[string]fileSnap {
	t.Helper()
	snaps := map[string]fileSnap{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".lock") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		snaps[e.Name()] = fileSnap{data: data, mtime: info.ModTime()}
	}
	if len(snaps) == 0 {
		t.Fatalf("precondition: %s holds no config files to pin", dir)
	}
	return snaps
}

func assertConfigDirUnchanged(t *testing.T, dir string, before map[string]fileSnap) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() || strings.HasSuffix(e.Name(), ".lock") {
			continue
		}
		seen[e.Name()] = true
		want, ok := before[e.Name()]
		if !ok {
			t.Errorf("%s: file appeared after an unchanged Load", e.Name())
			continue
		}
		p := filepath.Join(dir, e.Name())
		got, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want.data) {
			t.Errorf("%s: content changed across an unchanged Load\n--- before ---\n%s\n--- after ---\n%s", e.Name(), want.data, got)
		}
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(want.mtime) {
			t.Errorf("%s: mtime changed across an unchanged Load: %v -> %v", e.Name(), want.mtime, info.ModTime())
		}
	}
	for name := range before {
		if !seen[name] {
			t.Errorf("%s: file disappeared across an unchanged Load", name)
		}
	}
}

func assertNoLine(t *testing.T, lines []string, substr, when string) {
	t.Helper()
	for _, l := range lines {
		if strings.Contains(l, substr) {
			t.Errorf("unexpected %q debug line %s: %s", substr, when, l)
		}
	}
}

func TestWriteSecureConfigFile_SkipsByteIdenticalRewrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ggcode.yaml")
	data := []byte("language: en\n")
	if err := writeSecureConfigFile(path, data); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := writeSecureConfigFile(path, data); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Fatalf("byte-identical write bumped the mtime: got %v, want %v", info.ModTime(), past)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != secureConfigFileMode {
		t.Fatalf("a loosened file mode must still be tightened on skip: %v", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, data) {
		t.Fatalf("content changed on a skipped write:\n%s", got)
	}

	next := []byte("language: fr\n")
	if err := writeSecureConfigFile(path, next); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, next) {
		t.Fatalf("changed content was not written:\n%s", got)
	}
	info, _ = os.Stat(path)
	if !info.ModTime().After(past) {
		t.Fatalf("a real write must stamp the mtime, still %v", info.ModTime())
	}
}

// already-migrated fixture: no vendors/im/mcp_servers section in the main
// file, the three external files in place, no plaintext keys.
const migratedMainYAML = `language: en
vendor: zai
endpoint: cn-coding-openai
model: glm-5-turbo
`

func writeMigratedFixture(t *testing.T, dir string) string {
	t.Helper()
	main := filepath.Join(dir, "ggcode.yaml")
	writeTestFile(t, main, migratedMainYAML)
	writeTestFile(t, MCPServersPath(dir), "- name: srv\n  type: stdio\n  command: echo\n")
	writeTestFile(t, IMPath(dir), "enabled: false\n")
	writeTestFile(t, VendorsPath(dir), "custom:\n  display_name: Custom\n")
	return main
}

func TestLoad_AlreadyMigratedConfigIsNotRewritten(t *testing.T) {
	withTestHome(t)
	dir := filepath.Join(os.Getenv("HOME"), ".ggcode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	main := writeMigratedFixture(t, dir)
	lines := captureConfigDebug(t)

	// First Load may normalise the hand-written fixture; that is its one write.
	if _, err := Load(main); err != nil {
		t.Fatalf("first Load: %v", err)
	}
	mark := len(lines())
	before := pinConfigDir(t, dir, time.Now().Add(-2*time.Hour))

	cfg, err := Load(main)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "srv" {
		t.Fatalf("second Load lost the MCP servers: %+v", cfg.MCPServers)
	}
	assertConfigDirUnchanged(t, dir, before)
	assertNoLine(t, lines()[mark:], "migrated", "on the second Load of a migrated config")
}

func TestLoad_LegacyConfigMigratesExactlyOnce(t *testing.T) {
	withTestHome(t)
	dir := filepath.Join(os.Getenv("HOME"), ".ggcode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "ggcode.yaml")
	legacy := migratedMainYAML + `mcp_servers:
  - name: legacy-srv
    type: stdio
    command: npx
    args:
      - -y
      - legacy-srv
`
	writeTestFile(t, main, legacy)
	lines := captureConfigDebug(t)

	cfg, err := Load(main)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "legacy-srv" {
		t.Fatalf("legacy section not loaded: %+v", cfg.MCPServers)
	}
	if !fileExists(MCPServersPath(dir)) {
		t.Fatal("first Load must write mcp_servers.yaml")
	}
	if hasMainSection(main, "mcp_servers") {
		t.Fatal("first Load must drop the section from the main config")
	}
	migrations := 0
	for _, l := range lines() {
		if strings.Contains(l, "migrated mcp_servers from main config") {
			migrations++
		}
	}
	if migrations != 1 {
		t.Fatalf("expected one mcp_servers migration line on the first Load, got %d", migrations)
	}

	mark := len(lines())
	before := pinConfigDir(t, dir, time.Now().Add(-2*time.Hour))

	cfg2, err := Load(main)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if len(cfg2.MCPServers) != 1 || cfg2.MCPServers[0].Name != "legacy-srv" {
		t.Fatalf("second Load lost the migrated servers: %+v", cfg2.MCPServers)
	}
	assertConfigDirUnchanged(t, dir, before)
	assertNoLine(t, lines()[mark:], "migrated", "on the second Load of a migrated config")
}
