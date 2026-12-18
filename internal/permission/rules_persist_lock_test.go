package permission

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/debug"
)

func TestRulesPersist_CorruptFileIsReportedNotSilentlyEmpty(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	debug.SetLiveSink(func(_ string, msg string) {
		mu.Lock()
		lines = append(lines, msg)
		mu.Unlock()
	})
	t.Cleanup(func() { debug.SetLiveSink(nil) })

	path := filepath.Join(t.TempDir(), "permission_rules.json")
	if err := os.WriteFile(path, []byte(`{"tool_overrides": "run_command", "command_deny_patterns": [`), 0644); err != nil {
		t.Fatal(err)
	}

	data, err := LoadRulesStrict(path)
	if err == nil {
		t.Fatal("corrupt rules file must surface an error so callers can fail closed")
	}
	if data == nil || len(data.ToolOverrides) != 0 || len(data.CommandDenyPatterns) != 0 {
		t.Fatalf("corrupt rules file must yield empty (not partially applied) rules, got %+v", data)
	}

	// Legacy accessor keeps its contract: non-nil, empty.
	if legacy := LoadRules(path); legacy == nil || len(legacy.ToolOverrides) != 0 {
		t.Fatalf("LoadRules must return empty non-nil rules for a corrupt file, got %+v", legacy)
	}

	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "corrupt") || !strings.Contains(joined, path) {
		t.Fatalf("expected an explicit corrupt-rules log line naming %s, got %q", path, joined)
	}
}

func TestRulesPersist_UnreadableFileIsReported(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permission_rules.json")
	if err := os.Mkdir(path, 0000); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRulesStrict(path); err == nil {
		t.Fatal("unreadable rules file must surface an error")
	}
}

func TestRulesPersist_MissingFileIsEmptyNoError(t *testing.T) {
	data, err := LoadRulesStrict(filepath.Join(t.TempDir(), "missing.json"))
	if err != nil {
		t.Fatalf("missing file must not be an error: %v", err)
	}
	if data == nil || data.ToolOverrides == nil {
		t.Fatalf("expected non-nil empty rules, got %+v", data)
	}
}

// Two writers used to share path+".tmp": concurrent SaveRules calls interleaved
// their bytes into the same temp file and then renamed that half-written file
// into place, producing the very corruption LoadRules used to swallow.
func TestRulesPersist_ConcurrentSavesStayAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "permission_rules.json")

	const writers = 32
	inputs := make([]*PermissionRulesFile, writers)
	for i := range inputs {
		inputs[i] = &PermissionRulesFile{
			ToolOverrides:        map[string]string{fmt.Sprintf("tool_%d", i): "allow"},
			CommandAllowPatterns: []string{fmt.Sprintf("allow-cmd-%d*", i)},
			CommandDenyPatterns:  []string{fmt.Sprintf("deny-cmd-%d*", i)},
		}
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- SaveRules(path, inputs[i])
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("SaveRules: %v", err)
		}
	}

	got, err := LoadRulesStrict(path)
	if err != nil {
		t.Fatalf("concurrent saves produced a corrupt rules file: %v", err)
	}
	matched := false
	for i, in := range inputs {
		if got.ToolOverrides[fmt.Sprintf("tool_%d", i)] == "allow" &&
			len(got.ToolOverrides) == 1 &&
			len(got.CommandAllowPatterns) == 1 && got.CommandAllowPatterns[0] == in.CommandAllowPatterns[0] &&
			len(got.CommandDenyPatterns) == 1 && got.CommandDenyPatterns[0] == in.CommandDenyPatterns[0] {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("resulting rules file is a torn mix of writers: %s", rulesJSONForTest(t, got))
	}

	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "permission_rules.json" {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("temp files left behind after concurrent saves: %v", names)
	}
}

func rulesJSONForTest(t *testing.T, v any) string {
	t.Helper()
	b, _ := json.Marshal(v)
	return string(b)
}
