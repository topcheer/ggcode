package config

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
	"gopkg.in/yaml.v3"
)

// Another process holding the config lock (flock on "<config>.lock") must
// block a patch: the read-modify-write in patchConfigFile is what lost
// updates when the TUI/daemon and `ggcode config set` raced.
func TestPatchConfigFileWaitsForCrossProcessLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeTestFile(t, path, "model: glm-4.6\n")

	unlock, err := util.FileLock(path + ".lock")
	if err != nil {
		t.Fatalf("taking the config lock as a stand-in second process: %v", err)
	}

	cfg := &Config{FilePath: path}
	done := make(chan error, 1)
	go func() {
		done <- cfg.patchConfigFile(func(raw map[string]interface{}) {
			raw["model"] = "glm-5"
		})
	}()

	select {
	case err := <-done:
		unlock()
		t.Fatalf("patchConfigFile completed while another process held the config lock (err=%v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	unlock()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("patchConfigFile: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("patchConfigFile did not complete after the lock was released")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading config: %v", err)
	}
	var raw map[string]interface{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parsing config: %v", err)
	}
	if raw["model"] != "glm-5" {
		t.Fatalf("model = %v, want glm-5", raw["model"])
	}
}

// Real multi-process repro: N helper processes (this test binary re-executed)
// each write their own keys to the same config file. Before the flock every
// process read the file, patched its own map and wrote it back, so only the
// last writer's keys survived (115/300 lost in the review repro).
func TestConfigWritesAcrossProcessesLoseNoUpdates(t *testing.T) {
	const (
		helperDirEnv    = "GGCODE_TEST_CONFIG_LOCK_DIR"
		helperPrefixEnv = "GGCODE_TEST_CONFIG_LOCK_PREFIX"
		helperCountEnv  = "GGCODE_TEST_CONFIG_LOCK_COUNT"
	)

	if dir := os.Getenv(helperDirEnv); dir != "" {
		// Helper mode: act as a separate `ggcode config set` process.
		path := filepath.Join(dir, "config.yaml")
		prefix := os.Getenv(helperPrefixEnv)
		n, err := strconv.Atoi(os.Getenv(helperCountEnv))
		if err != nil {
			os.Exit(2)
		}
		cfg := &Config{FilePath: path}
		for i := 0; i < n; i++ {
			key := fmt.Sprintf("%s_%d", prefix, i)
			if err := cfg.patchConfigFile(func(raw map[string]interface{}) {
				raw[key] = i
			}); err != nil {
				os.Exit(3)
			}
		}
		os.Exit(0)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeTestFile(t, path, "model: glm-4.6\n")

	const procs, writesPerProc = 3, 30
	cmds := make([]*exec.Cmd, 0, procs)
	outputs := make([]*bytes.Buffer, 0, procs)
	for p := 0; p < procs; p++ {
		cmd := exec.Command(os.Args[0], "-test.run=^TestConfigWritesAcrossProcessesLoseNoUpdates$", "-test.count=1")
		cmd.Env = append(os.Environ(),
			helperDirEnv+"="+dir,
			fmt.Sprintf("%s=p%d", helperPrefixEnv, p),
			fmt.Sprintf("%s=%d", helperCountEnv, writesPerProc),
		)
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Start(); err != nil {
			t.Fatalf("starting helper process %d: %v", p, err)
		}
		cmds = append(cmds, cmd)
		outputs = append(outputs, &out)
	}
	var wg sync.WaitGroup
	errs := make([]error, procs)
	for i := range cmds {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = cmds[i].Wait()
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("helper process %d failed: %v\n%s", i, err, outputs[i].String())
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading config: %v", err)
	}
	var raw map[string]interface{}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parsing config: %v", err)
	}
	missing := 0
	for p := 0; p < procs; p++ {
		for i := 0; i < writesPerProc; i++ {
			key := fmt.Sprintf("p%d_%d", p, i)
			if _, ok := raw[key]; !ok {
				missing++
				if missing <= 5 {
					t.Errorf("key %q missing after %d concurrent writers", key, procs)
				}
			}
		}
	}
	if missing != 0 {
		t.Fatalf("%d of %d keys were lost across %d processes writing the same config file", missing, procs*writesPerProc, procs)
	}
}

// Load's system_prompt write-back used to rewrite the map it had parsed
// before taking the lock, dropping keys another process wrote in between.
func TestLoadSystemPromptWriteBackPreservesConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeTestFile(t, path, "system_prompt: legacy\nmodel: glm-4.6\n")

	// Simulate a concurrent `config set vendor zai` landing after Load's
	// initial read: rewriteConfigDroppingSystemPrompt must re-read.
	writeTestFile(t, path, "system_prompt: legacy\nmodel: glm-4.6\nvendor: zai\n")
	if err := rewriteConfigDroppingSystemPrompt(path, map[string]interface{}{"model": "glm-4.6"}); err != nil {
		t.Fatalf("rewriteConfigDroppingSystemPrompt: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading config: %v", err)
	}
	assertYAMLNotHasKey(t, data, "system_prompt", "legacy key must be removed")
	assertYAMLHasKey(t, data, "vendor", "concurrent write must survive the write-back")
}
