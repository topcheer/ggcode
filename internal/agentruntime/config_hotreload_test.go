package agentruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
)

func writeConfig(t *testing.T, path, fbVendor string) {
	t.Helper()
	yaml := "language: en\n"
	if fbVendor != "" {
		yaml += "fallback:\n  enabled: true\n  vendor: " + fbVendor + "\n  endpoint: default\n  model: m1\n"
	}
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newTestAccess(t *testing.T, cfgPath string) *configAccess {
	t.Helper()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return NewConfigAccess(cfg, t.TempDir())
}

func TestConfigHotReload_FallbackRefresh(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")

	access := newTestAccess(t, cfgPath)
	if access.cfg.Fallback.IsConfigured() {
		t.Fatal("baseline should have no fallback")
	}

	w := NewConfigHotReload(cfgPath, access)
	w.interval = 10 * time.Millisecond

	writeConfig(t, cfgPath, "anthropic")
	w.pollOnce()

	if !access.cfg.Fallback.IsConfigured() {
		t.Fatalf("fallback not refreshed: %+v", access.cfg.Fallback)
	}
	if access.cfg.Fallback.Vendor != "anthropic" {
		t.Fatalf("wrong vendor: %q", access.cfg.Fallback.Vendor)
	}
}

func TestConfigHotReload_VendorDefsRefresh(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")

	access := newTestAccess(t, cfgPath)
	if len(access.cfg.Vendors) == 0 {
		t.Skip("no vendor defs loadable in this environment")
	}
	before := access.cfg.Vendors

	w := NewConfigHotReload(cfgPath, access)

	fresh, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	fresh.Vendors = map[string]config.VendorConfig{"custom-vendor": {DisplayName: "Custom"}}
	w.applyFreshConfig(fresh)

	if _, ok := access.cfg.Vendors["custom-vendor"]; !ok {
		t.Fatal("vendor definitions not refreshed in place")
	}
	_ = before
}

func TestConfigHotReload_InvalidYAMLKeepsLastGood(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "anthropic")

	access := newTestAccess(t, cfgPath)
	w := NewConfigHotReload(cfgPath, access)

	if err := os.WriteFile(cfgPath, []byte("vendor: [broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	w.pollOnce()

	if !access.cfg.Fallback.IsConfigured() {
		t.Fatal("broken yaml must not wipe the last good config")
	}
}

func TestConfigHotReload_NoChangeNoRefresh(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")

	access := newTestAccess(t, cfgPath)
	w := NewConfigHotReload(cfgPath, access)

	for i := 0; i < 2; i++ {
		w.pollOnce()
	}
	if access.cfg.Language != "en" {
		t.Fatalf("language unexpectedly changed: %q", access.cfg.Language)
	}
}

func TestConfigHotReload_SessionSelectionPreserved(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")

	access := newTestAccess(t, cfgPath)

	access.cfg.Model = "glm-5.2-custom"

	w := NewConfigHotReload(cfgPath, access)
	fresh, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Model == "glm-5.2-custom" {
		t.Skip("test config already equals session override")
	}
	w.applyFreshConfig(fresh)

	if access.cfg.Model != "glm-5.2-custom" {
		t.Fatalf("session model selection stomped by reload: %q", access.cfg.Model)
	}
}

func TestConfigHotReload_ConcurrentAccessUnderRefresh(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "")

	access := newTestAccess(t, cfgPath)
	w := NewConfigHotReload(cfgPath, access)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w.interval = 5 * time.Millisecond
	w.Start(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_, _ = access.Get("vendor")
			if i%20 == 0 {
				writeConfig(t, cfgPath, "anthropic")
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	<-done
	cancel()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		idle := !w.polling
		w.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(time.Millisecond)
	}
}

func TestApplyFreshConfigRefreshesFallbacks(t *testing.T) {

	a := &configAccess{cfg: &config.Config{}}
	a.cfg.Fallbacks = []config.FallbackConfig{{Vendor: "old"}}
	w := &ConfigHotReload{access: a}
	fresh := &config.Config{}
	fresh.Fallbacks = []config.FallbackConfig{{Vendor: "new"}}
	w.applyFreshConfig(fresh)
	if len(a.cfg.Fallbacks) != 1 || a.cfg.Fallbacks[0].Vendor != "new" {
		t.Fatalf("fallbacks chain not refreshed: %+v", a.cfg.Fallbacks)
	}
}

// ---- content debounce: a byte-identical rewrite is not a change ----
//
// 2027-01-02 13:20:13: config.Load's migration save rewrote the config files
// byte-identically (only mtimes moved) and every seat's hot-reload fired.
// Content is the only trigger for both config-family watchers; these pins and
// the MCP ones below hold that line.

func captureHotReloadDebug(t *testing.T) func() []string {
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

func countDebugLines(lines []string, substr string) int {
	n := 0
	for _, l := range lines {
		if strings.Contains(l, substr) {
			n++
		}
	}
	return n
}

// rewriteIdenticalWithNewMtime reproduces the incident's write shape: same
// bytes, fresh mtime (config.Load writes via temp-file + rename). The tests
// do not depend on the filesystem honouring Chtimes - on coarse-granularity
// filesystems the hash alone must keep the reload count at zero.
func rewriteIdenticalWithNewMtime(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// normalizedConfigBytes returns the config file as Load's own Save left it
// (newTestAccess runs Load), i.e. the form a real on-disk file is in: the
// watcher's edits must start from it, since Load's bootstrap and compaction
// of a hand-written fixture would otherwise count as a second, unrelated
// content change.
func normalizedConfigBytes(t *testing.T, cfgPath string) []byte {
	t.Helper()
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// replaceOnce swaps exactly one occurrence of old for new in data.
func replaceOnce(t *testing.T, data []byte, old, new string) []byte {
	t.Helper()
	if n := strings.Count(string(data), old); n != 1 {
		t.Fatalf("fixture: %q occurs %d time(s), want exactly 1:\\n%s", old, n, data)
	}
	return []byte(strings.Replace(string(data), old, new, 1))
}

func TestConfigHotReload_IdenticalRewriteDoesNotReload(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "anthropic")
	access := newTestAccess(t, cfgPath)
	stable := normalizedConfigBytes(t, cfgPath)
	lines := captureHotReloadDebug(t)

	w := NewConfigHotReload(cfgPath, access)
	w.seedBaselines()
	if w.pollOnce() {
		t.Fatal("seeded watcher reloaded with no change at all")
	}

	// (a) same bytes, new mtime: no reload, no "refreshed" line, one "unchanged".
	rewriteIdenticalWithNewMtime(t, cfgPath)
	if w.pollOnce() {
		t.Fatal("byte-identical rewrite reloaded the config")
	}
	if n := countDebugLines(lines(), "config refreshed"); n != 0 {
		t.Fatalf("identical rewrite logged %d 'config refreshed' line(s)", n)
	}
	if n := countDebugLines(lines(), "rewritten with identical content"); n != 1 {
		t.Fatalf("expected exactly one 'unchanged' line for the rewrite, got %d", n)
	}

	// (b) one byte of real change: exactly one reload, then quiet.
	edited := replaceOnce(t, stable, "model: m1", "model: m2")
	if err := os.WriteFile(cfgPath, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if !w.pollOnce() {
		t.Fatal("real change did not reload")
	}
	if access.cfg.Fallback.Model != "m2" {
		t.Fatalf("real change not applied: fallback model %q", access.cfg.Fallback.Model)
	}
	if w.pollOnce() {
		t.Fatal("no-change poll after a reload reloaded again")
	}
	if n := countDebugLines(lines(), "config refreshed"); n != 1 {
		t.Fatalf("expected exactly 1 'config refreshed' line, got %d", n)
	}
}

func TestConfigHotReload_BurstOfChangesReloadsOnce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "anthropic")
	access := newTestAccess(t, cfgPath)
	stable := normalizedConfigBytes(t, cfgPath)
	lines := captureHotReloadDebug(t)

	w := NewConfigHotReload(cfgPath, access)
	w.seedBaselines()

	// Two real edits between polls are one burst.
	step1 := replaceOnce(t, stable, "model: m1", "model: m2")
	step2 := replaceOnce(t, step1, "model: m2", "model: m3")
	for _, b := range [][]byte{step1, step2} {
		if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if !w.pollOnce() {
		t.Fatal("burst did not reload")
	}
	if w.pollOnce() {
		t.Fatal("burst reloaded a second time")
	}
	if n := countDebugLines(lines(), "config refreshed"); n != 1 {
		t.Fatalf("burst produced %d reloads, want 1", n)
	}
	if access.cfg.Fallback.Model != "m3" {
		t.Fatalf("reload must apply the final state of the burst, got model %q", access.cfg.Fallback.Model)
	}
}

func TestConfigHotReload_ContentChangeWithoutMtimeBumpStillReloads(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	writeConfig(t, cfgPath, "anthropic")
	access := newTestAccess(t, cfgPath)
	stable := normalizedConfigBytes(t, cfgPath)

	w := NewConfigHotReload(cfgPath, access)
	w.seedBaselines()
	before, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	// Hash decides, never mtime precision: a real edit whose mtime did not
	// advance (coarse filesystem granularity) must still reload.
	edited := replaceOnce(t, stable, "model: m1", "model: m2")
	if err := os.WriteFile(cfgPath, edited, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(cfgPath, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !w.pollOnce() {
		t.Fatal("content change with an unchanged mtime was missed")
	}
	if access.cfg.Fallback.Model != "m2" {
		t.Fatalf("change not applied: fallback model %q", access.cfg.Fallback.Model)
	}
}
