package debug

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

func TestDisabledByDefault(t *testing.T) {
	os.Unsetenv(envKey)
	Close()
	mu.Lock()
	once = sync.Once{}
	mu.Unlock()
	defer func() {
		Close()
		mu.Lock()
		once = sync.Once{}
		mu.Unlock()
	}()

	Init()

	if Active() {
		t.Fatal("expected debug to be disabled when GGCODE_DEBUG is unset")
	}

	Log("agent", "this should not crash")
	Logf("this should not crash either")
}

func TestEnabledWithEnvVar(t *testing.T) {
	os.Setenv(envKey, "1")
	defer os.Unsetenv(envKey)

	Close()
	mu.Lock()
	once = sync.Once{}
	mu.Unlock()
	defer func() {
		Close()
		mu.Lock()
		once = sync.Once{}
		mu.Unlock()
	}()

	Init()

	if !Active() {
		t.Fatal("expected debug to be enabled when GGCODE_DEBUG=1")
	}
}

func TestPerCategoryEnvOverridesGlobal(t *testing.T) {

	os.Setenv("GGCODE_DEBUG_AGENT", "1")
	os.Setenv("GGCODE_DEBUG_OPENAI", "1")
	defer os.Unsetenv("GGCODE_DEBUG_AGENT")
	defer os.Unsetenv("GGCODE_DEBUG_OPENAI")

	Close()
	mu.Lock()
	once = sync.Once{}
	mu.Unlock()
	defer func() {
		Close()
		mu.Lock()
		once = sync.Once{}
		mu.Unlock()
	}()

	Init()

	if !Active() {
		t.Fatal("expected debug to be enabled when per-category env is set")
	}

	pid := os.Getpid()

	Log("agent", "agent msg")
	Log("openai", "openai msg")
	Log("swarm", "swarm msg - should be filtered")

	time.Sleep(200 * time.Millisecond)

	agentPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-agent-%d.log", pid))
	if _, err := os.Stat(agentPath); err != nil {
		t.Errorf("expected agent log: %v", err)
	}

	openaiPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-openai-%d.log", pid))
	if _, err := os.Stat(openaiPath); err != nil {
		t.Errorf("expected openai log: %v", err)
	}

	swarmPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-swarm-%d.log", pid))
	if _, err := os.Stat(swarmPath); !os.IsNotExist(err) {
		t.Error("expected swarm log to NOT exist when not in per-category env")
	}
}

func TestPerCategoryEnvIgnoredWhenGlobalSet(t *testing.T) {

	os.Setenv("GGCODE_DEBUG_AGENT", "1")
	os.Setenv(envKey, "swarm")
	defer os.Unsetenv("GGCODE_DEBUG_AGENT")
	defer os.Unsetenv(envKey)

	Close()
	mu.Lock()
	once = sync.Once{}
	mu.Unlock()
	defer func() {
		Close()
		mu.Lock()
		once = sync.Once{}
		mu.Unlock()
	}()

	Init()

	pid := os.Getpid()

	Log("agent", "agent msg")
	Log("swarm", "swarm msg")

	time.Sleep(200 * time.Millisecond)

	agentPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-agent-%d.log", pid))
	if _, err := os.Stat(agentPath); err != nil {
		t.Errorf("expected agent log (per-category override): %v", err)
	}

	swarmPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-swarm-%d.log", pid))
	if _, err := os.Stat(swarmPath); !os.IsNotExist(err) {
		t.Error("expected swarm log to NOT exist (global ignored when per-category set)")
	}
}

func TestRotationKeepsAtMostThreeFiles(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "ggcode-debug.log")
	sink, err := newAsyncFileSink(basePath, "", 128, 3, 64)
	if err != nil {
		t.Fatalf("create sink: %v", err)
	}
	defer sink.Close()

	for i := 0; i < 200; i++ {
		sink.Write([]byte(strings.Repeat("x", 32) + "\n"))
	}

	waitFor(t, 2*time.Second, func() bool {
		_, err0 := os.Stat(basePath)
		_, err1 := os.Stat(basePath + ".1")
		_, err2 := os.Stat(basePath + ".2")
		_, err3 := os.Stat(basePath + ".3")
		return err0 == nil && err1 == nil && err2 == nil && os.IsNotExist(err3)
	})
}

func TestTagFilter(t *testing.T) {
	os.Setenv(envKey, "agent")
	defer os.Unsetenv(envKey)

	Close()
	mu.Lock()
	once = sync.Once{}
	mu.Unlock()

	Init()
	defer func() {
		Close()
		mu.Lock()
		once = sync.Once{}
		mu.Unlock()
	}()

	pid := os.Getpid()

	Log("agent", "agent message")
	Log("openai", "openai message")
	Log("unknown", "unknown message")

	time.Sleep(200 * time.Millisecond)

	agentPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-agent-%d.log", pid))
	if _, err := os.Stat(agentPath); err != nil {
		t.Errorf("expected agent log file: %v", err)
	}

	openaiPath := filepath.Join(defaultLogDir, fmt.Sprintf("ggcode-openai-%d.log", pid))
	if _, err := os.Stat(openaiPath); !os.IsNotExist(err) {
		t.Error("expected openai log to NOT exist when filtered")
	}
}

func TestCleanupCompatPathDoesNotRemoveAnotherInstanceAlias(t *testing.T) {
	dir := t.TempDir()
	alias := filepath.Join(dir, "ggcode-debug.log")
	other := filepath.Join(dir, "other.log")
	if err := os.WriteFile(other, []byte("other"), 0o644); err != nil {
		t.Fatalf("write other log: %v", err)
	}
	if err := os.Symlink(other, alias); err != nil {
		t.Fatalf("create alias: %v", err)
	}

	sink := &asyncFileSink{
		basePath:   filepath.Join(dir, "self.log"),
		compatPath: alias,
	}
	sink.cleanupCompatPath()

	if _, err := os.Lstat(alias); err != nil {
		t.Fatalf("expected alias for another instance to remain, err=%v", err)
	}
}

func TestParseTagFilter(t *testing.T) {
	tests := []struct {
		input string
		want  map[string]bool
	}{
		{"", nil},
		{"1", nil},
		{"true", nil},
		{"all", nil},
		{"agent", map[string]bool{"agent": true}},
		{"agent,openai", map[string]bool{"agent": true, "openai": true}},
		{" agent , openai ", map[string]bool{"agent": true, "openai": true}},
	}

	for _, tt := range tests {
		got := parseTagFilter(tt.input)
		if tt.want == nil && got != nil {
			t.Errorf("parseTagFilter(%q) = %v, want nil", tt.input, got)
		}
		if tt.want != nil && got == nil {
			t.Errorf("parseTagFilter(%q) = nil, want %v", tt.input, tt.want)
		}
		if tt.want != nil && got != nil {
			for k := range tt.want {
				if !got[k] {
					t.Errorf("parseTagFilter(%q): missing key %q", tt.input, k)
				}
			}
		}
	}
}

func waitFor(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestResolveDebugDirReturnsUserPrivateDir(t *testing.T) {
	dir := resolveDebugDir()
	if dir == "" {
		t.Fatal("resolveDebugDir should not return empty")
	}

	home := util.HomeDir()
	expectedDefault := filepath.Join(home, ".ggcode", "debug")
	if dir == expectedDefault {

		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat debug dir: %v", err)
		}
		perm := info.Mode().Perm()
		if perm != 0o700 {
			t.Errorf("debug dir permissions = %04o, want 0700", perm)
		}
	}

	// The UID-scoped fallback is only used when the home default is unusable.
	// A HOME that itself lives under the temp root (an outer runner exporting
	// HOME=$(mktemp -d)) puts the home default under os.TempDir() too, and
	// that path carries no UID by design - so only a non-default dir is held
	// to the fallback contract.
	if dir != expectedDefault && strings.HasPrefix(dir, os.TempDir()) {
		uid := "0"
		if u, err := user.Current(); err == nil {
			uid = u.Uid
		}
		if !strings.Contains(dir, uid) {
			t.Errorf("fallback dir %q should contain UID %q", dir, uid)
		}
	}
}

func TestDebugLogFilePermissions(t *testing.T) {
	Init()
	defer Close()

	dir := resolveDebugDir()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Skipf("no debug dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".log") {
			info, err := e.Info()
			if err != nil {
				continue
			}
			perm := info.Mode().Perm()
			if perm != 0o600 {
				t.Errorf("log file %s permissions = %04o, want 0600", e.Name(), perm)
			}
			return
		}
	}
	t.Log("no log file found yet (async writer)")
}
