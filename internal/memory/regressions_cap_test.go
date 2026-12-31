// cap regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package memory

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// ---- from zz_r414_preference_capture_test.go ----

func TestR414_CapturePreferencesEndToEnd(t *testing.T) {
	dir := t.TempDir()
	added := CapturePreferences(dir, "from now on always run tests with -p=1")
	if added != 1 {
		t.Fatalf("added = %d, want 1", added)
	}
	autoMem := NewProjectAutoMemory(dir)
	if autoMem == nil {
		t.Fatal("NewProjectAutoMemory nil after capture")
	}
	got, err := autoMem.LoadKey("user-preferences")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "-p=1") {
		t.Fatalf("preference not persisted:\n%s", got)
	}

	if again := CapturePreferences(dir, "from now on always run tests with -p=1"); again != 0 {
		t.Fatalf("re-capture added = %d, want 0 (dedupe)", again)
	}
	got2, _ := autoMem.LoadKey("user-preferences")
	if strings.Count(got2, "-p=1") != strings.Count(got, "-p=1") {
		t.Fatal("dedupe changed entry count")
	}
}

func TestR414_LatePositionPreference(t *testing.T) {
	noise := strings.Repeat("build log line with output content here\n", 12)
	text := noise + "\n以后改用 pnpm，不要再用 npm 了"
	prefs := DistillUserPreferences(text)
	if len(prefs) == 0 {
		t.Fatal("late-position preference lost")
	}
	if !strings.Contains(prefs[0], "pnpm") {
		t.Fatalf("captured = %q, want the pnpm statement", prefs[0])
	}
}

func TestR414_NewMarkers(t *testing.T) {
	for _, text := range []string{
		"以后改用 pnpm",
		"以后用 tab 缩进",
		"from here on, quote all paths",
	} {
		if got := DistillUserPreferences(text); len(got) != 1 {
			t.Fatalf("DistillUserPreferences(%q) = %v, want 1", text, got)
		}
	}
}

func TestR414_NoFalsePositive(t *testing.T) {
	for _, text := range []string{
		"帮我用 pnpm 装依赖",
		"the port was changed to 8080",
	} {
		if got := DistillUserPreferences(text); len(got) != 0 {
			t.Fatalf("false positive on %q: %v", text, got)
		}
	}
}

func TestR414_CaptureEntryCap(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 20; i++ {
		CapturePreferences(dir, "from now on prefer option "+string(rune('a'+i)))
	}
	autoMem := NewProjectAutoMemory(dir)
	got, err := autoMem.LoadKey("user-preferences")
	if err != nil {
		t.Fatal(err)
	}

	lines := 0
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "- ") {
			lines++
		}
	}
	if lines > maxPreferenceEntries {
		t.Fatalf("stored %d entries, cap is %d", lines, maxPreferenceEntries)
	}
}

func TestR414_CJKPersistedVerbatim(t *testing.T) {
	dir := t.TempDir()
	CapturePreferences(dir, "以后都不要动 docs/ 下的文件")
	autoMem := NewProjectAutoMemory(dir)
	got, err := autoMem.LoadKey("user-preferences")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "docs/") {
		t.Fatalf("CJK preference not verbatim:\n%s", got)
	}
	if json.Valid([]byte(got)) && strings.Contains(got, `\u`) {
		t.Fatalf("CJK escaped in storage:\n%s", got)
	}
}

// ---- from zz_sa116_usage_aware_cap_test.go ----

func metaFor(key string, created time.Time, uses int) MemoryMeta {
	return MemoryMeta{
		Key:       key,
		Category:  CategoryDefault,
		CreatedAt: created,
		Uses:      uses,
	}
}

func TestUsageAwareCap_NeverUsedEvictedBeforeUsed(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	active := []MemoryMeta{
		metaFor("old-used", base, 7),
		metaFor("mid-never", base.AddDate(0, 1, 0), 0),
		metaFor("new-never", base.AddDate(0, 2, 0), 0),
	}
	kept, evicted := capByCountSplit(active, 2)
	if len(kept) != 2 || len(evicted) != 1 {
		t.Fatalf("kept=%d evicted=%d, want 2/1", len(kept), len(evicted))
	}
	if evicted[0].Key != "mid-never" {
		t.Fatalf("never-used entry must be evicted before used one, evicted=%q", evicted[0].Key)
	}
	for _, m := range kept {
		if m.Key == "mid-never" {
			t.Fatalf("mid-never must not be kept")
		}
	}
	if keptContains(kept, "old-used") == false {
		t.Fatalf("old-used (Uses=7) must survive despite being oldest")
	}
}

func TestUsageAwareCap_AllNeverUsedFallsBackToOldest(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	active := []MemoryMeta{
		metaFor("b", base.AddDate(0, 1, 0), 0),
		metaFor("a", base, 0),
		metaFor("c", base.AddDate(0, 2, 0), 0),
	}
	_, evicted := capByCountSplit(active, 2)
	if len(evicted) != 1 || evicted[0].Key != "a" {
		t.Fatalf("all never-used: oldest must go, got %v", keysOf(evicted))
	}
}

func TestUsageAwareCap_UsedEvictedOnlyWhenNoNeverUsedLeft(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	active := []MemoryMeta{
		metaFor("used-old", base, 3),
		metaFor("used-new", base.AddDate(0, 1, 0), 1),
	}

	_, evicted := capByCountSplit(active, 1)
	if len(evicted) != 1 || evicted[0].Key != "used-old" {
		t.Fatalf("both used: oldest used must go, got %v", keysOf(evicted))
	}
}

func TestUsageAwareCap_DeterministicTiebreak(t *testing.T) {
	ts := time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC)
	active := []MemoryMeta{
		metaFor("zzz", ts, 0),
		metaFor("aaa", ts, 0),
	}
	_, evicted := capByCountSplit(active, 1)
	if len(evicted) != 1 || evicted[0].Key != "aaa" {
		t.Fatalf("same CreatedAt: key order tiebreak expected aaa, got %v", keysOf(evicted))
	}
}

func keysOf(ms []MemoryMeta) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Key
	}
	return out
}

func keptContains(ms []MemoryMeta, key string) bool {
	for _, m := range ms {
		if m.Key == key {
			return true
		}
	}
	return false
}
