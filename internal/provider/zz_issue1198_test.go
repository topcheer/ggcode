package provider

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestIssue1198_Sub128KCachePersists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(config.ConfigDir(), "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	cacheJSON := `{
  "version": 2,
  "entries": {
    "vendor|url|tiny-model": 8192,
    "vendor|url|normal-model": 200000
  }
}`
	cachePath := filepath.Join(dir, "context_windows.json")
	if err := os.WriteFile(cachePath, []byte(cacheJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	tinyModel := LookupProbeCache("vendor|url|tiny-model")
	if tinyModel != 8192 {
		t.Errorf("sub-128K entry was dropped: got %d, want 8192", tinyModel)
	}

	normalModel := LookupProbeCache("vendor|url|normal-model")
	if normalModel != 200_000 {
		t.Errorf("normal entry incorrect: got %d, want 200000", normalModel)
	}
}

func TestIssue1198_LegacyCacheMigration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(config.ConfigDir(), "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	legacyJSON := `{
  "vendor|url|legacy64k": 64000,
  "vendor|url|legacy100k": 100000,
  "vendor|url|claude": 200000
}`
	cachePath := filepath.Join(dir, "context_windows.json")
	if err := os.WriteFile(cachePath, []byte(legacyJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	legacy64k := LookupProbeCache("vendor|url|legacy64k")
	if legacy64k != 0 {
		t.Errorf("legacy 64K entry survived migration: got %d, want 0", legacy64k)
	}

	legacy100k := LookupProbeCache("vendor|url|legacy100k")
	if legacy100k != 0 {
		t.Errorf("legacy 100K entry survived migration: got %d, want 0", legacy100k)
	}

	claude := LookupProbeCache("vendor|url|claude")
	if claude != 200_000 {
		t.Errorf("claude entry incorrect after migration: got %d, want 200000", claude)
	}

	data, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	dataStr := string(data)
	if !containsJSONString(dataStr, "version") {
		t.Error("cache file was not upgraded to include version field")
	}
	if !containsJSONString(dataStr, fmt.Sprintf(`"version": %d`, probeCacheVersion)) {
		t.Error("cache file version is not current after migration")
	}
}

func TestIssue1198_CacheVersionDowngrade(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	dir := filepath.Join(config.ConfigDir(), "state")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	v1JSON := `{
  "version": 1,
  "entries": {
    "vendor|url|old64k": 64000,
    "vendor|url|good-model": 200000
  }
}`
	cachePath := filepath.Join(dir, "context_windows.json")
	if err := os.WriteFile(cachePath, []byte(v1JSON), 0o644); err != nil {
		t.Fatal(err)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	old64k := LookupProbeCache("vendor|url|old64k")
	if old64k != 0 {
		t.Errorf("v1 sub-128K entry survived migration: got %d, want 0", old64k)
	}

	goodModel := LookupProbeCache("vendor|url|good-model")
	if goodModel != 200_000 {
		t.Errorf("good model entry incorrect after migration: got %d, want 200000", goodModel)
	}

	data, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	dataStr := string(data)
	if !containsJSONString(dataStr, fmt.Sprintf(`"version": %d`, probeCacheVersion)) {
		t.Error("cache version was not updated by migration")
	}
}

func TestIssue1198_InferSub128KThenSurviveReload(t *testing.T) {
	resetProbeCacheForTest(t)

	err := errors.New("maximum context length is 8192 tokens")
	var setMax int
	probeKey := "vendor|url|tiny-model"

	result := InferContextWindowFromError(
		err,
		10_000,
		200_000,
		probeKey,
		func(n int) { setMax = n },
	)

	if result != 8192 {
		t.Errorf("expected 8192, got %d", result)
	}
	if setMax != 8192 {
		t.Errorf("setMax called with %d, want 8192", setMax)
	}

	cached := LookupProbeCache(probeKey)
	if cached != 8192 {
		t.Errorf("cache = %d, want 8192", cached)
	}

	probeCacheMu.Lock()
	probeCache = nil
	probeLoaded = false
	probeCacheMu.Unlock()

	reloaded := LookupProbeCache(probeKey)
	if reloaded != 8192 {
		t.Errorf("after reload, cache = %d, want 8192", reloaded)
	}
}

func containsJSONString(s, substr string) bool {
	return len(s) > 0 && len(substr) > 0 && indexOfSubstring(s, substr) >= 0
}

func indexOfSubstring(s, substr string) int {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return i
		}
	}
	return -1
}
