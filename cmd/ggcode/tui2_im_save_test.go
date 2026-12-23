package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

// fakeIMSaveRuntime records the runtime calls the IM form save makes, in order
// (S4#21). running is the set of adapters the manager reports as connected.
type fakeIMSaveRuntime struct {
	events   []string
	running  map[string]bool
	bindings map[string][]string
}

func newFakeIMSaveRuntime(running ...string) *fakeIMSaveRuntime {
	f := &fakeIMSaveRuntime{running: map[string]bool{}, bindings: map[string][]string{}}
	for _, name := range running {
		f.running[name] = true
	}
	return f
}

func (f *fakeIMSaveRuntime) AdapterBindings(name string) []string {
	f.events = append(f.events, "bindings:"+name)
	return f.bindings[name]
}

func (f *fakeIMSaveRuntime) UnbindAdapter(name string) error {
	f.events = append(f.events, "unbind:"+name)
	delete(f.bindings, name)
	// Like the real manager (UnbindAdapter -> stopAdapter), unbinding a running
	// adapter stops it: a save that reads "was running" only after the rename
	// unbinds the old name would never stop the old goroutine.
	f.running[name] = false
	return nil
}

func (f *fakeIMSaveRuntime) BindAdapterToWorkspace(name, workspace string) error {
	f.events = append(f.events, "bind:"+name)
	f.bindings[name] = append(f.bindings[name], workspace)
	return nil
}

func (f *fakeIMSaveRuntime) Snapshot() im.StatusSnapshot {
	var snap im.StatusSnapshot
	for name, up := range f.running {
		status := "disconnected"
		if up {
			status = "connected"
		}
		snap.Adapters = append(snap.Adapters, im.AdapterState{Name: name, Status: status})
	}
	return snap
}

func (f *fakeIMSaveRuntime) StopAdapter(name string) {
	f.events = append(f.events, "stop:"+name)
	f.running[name] = false
}

// StartUnstartedOwnedAdapters records the revive call the save makes after the
// edited adapter is started, like the real manager's revive pass.
func (f *fakeIMSaveRuntime) StartUnstartedOwnedAdapters() {
	f.events = append(f.events, "start-unstarted")
}

// startRecorder returns a startNamed hook that records into the same timeline
// as the runtime calls, so a test can assert the stop -> start order.
func (f *fakeIMSaveRuntime) startRecorder() func(string) error {
	return func(name string) error {
		f.events = append(f.events, "start:"+name)
		f.running[name] = true
		return nil
	}
}

const imSaveTestYAML = `vendor: zai
endpoint: test
model: test-model
im:
  enabled: true
  adapters:
    slack-team:
      platform: slack
      enabled: true
      allow_from:
        - U123
      output_mode: compact
      targets:
        - id: general
          channel: C1
      env:
        SLACK_BOT_TOKEN: old-env-token
        DEBUG: "1"
      extra:
        bot_token: xoxb-old
        custom_opt: v1
        workspace: /tmp/ws
vendors:
  zai:
    endpoints:
      test:
        protocol: openai
        base_url: http://localhost:0
        models:
          - test-model
`

func loadIMSaveTestConfig(t *testing.T) (*config.Config, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ggcode.yaml")
	if err := os.WriteFile(cfgPath, []byte(imSaveTestYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return cfg, cfgPath
}

func reloadIMSaveAdapter(t *testing.T, cfgPath, name string) config.IMAdapterConfig {
	t.Helper()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	a, ok := cfg.GetIMAdapter(name)
	if !ok {
		t.Fatalf("adapter %q missing after save", name)
	}
	return a
}

// S4#21: saving the edit form for a running adapter stops it before starting
// it again, and writes extra/env through the config APIs so the fields the
// form does not show (allow_from, output_mode, targets) survive on disk.
func TestSaveOpenTUIIMAdapterRestartsRunningAdapter(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime("slack-team")
	in := tui2.IMAdapterConfigInfo{
		Name: "slack-team", Platform: "slack", Enabled: true, Workspace: "/tmp/ws2",
		Extra: map[string]string{
			"bot_token": "xoxb-new", "custom_opt": "v2", "workspace": "/tmp/ws2",
			// The form keeps a spec secret it did not echo.
			"app_token": "",
		},
		Env:        map[string]string{"SLACK_BOT_TOKEN": "new-env-token", "DEBUG": "2", "NEW_VAR": "n1"},
		EnvRemoved: []string{"DEBUG"},
	}
	// Deleting a row removes the key from the desired env too, like the form does.
	delete(in.Env, "DEBUG")

	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws2"}, "slack-team", in); err != nil {
		t.Fatalf("save: %v", err)
	}
	if !reflect.DeepEqual(rt.events, []string{"stop:slack-team", "start:slack-team", "start-unstarted"}) {
		t.Fatalf("runtime events = %v, want stop, start, then the revive pass", rt.events)
	}

	saved := reloadIMSaveAdapter(t, cfgPath, "slack-team")
	if !saved.Enabled || saved.Platform != "slack" {
		t.Fatalf("enabled/platform lost: %+v", saved)
	}
	if saved.Extra["bot_token"] != "xoxb-new" || saved.Extra["custom_opt"] != "v2" || saved.Extra["workspace"] != "/tmp/ws2" {
		t.Fatalf("extra not saved as edited: %+v", saved.Extra)
	}
	wantEnv := map[string]string{"SLACK_BOT_TOKEN": "new-env-token", "NEW_VAR": "n1"}
	if !reflect.DeepEqual(saved.Env, wantEnv) {
		t.Fatalf("env = %v, want %v", saved.Env, wantEnv)
	}
	// Fields the form never shows must survive an edit (the old remove+add
	// rebuild dropped them).
	if !reflect.DeepEqual(saved.AllowFrom, []string{"U123"}) || saved.OutputMode != "compact" || len(saved.Targets) != 1 || saved.Targets[0].Channel != "C1" {
		t.Fatalf("hidden adapter fields lost: %+v", saved)
	}
}

// A disabled adapter is stopped (if running) and never started.
func TestSaveOpenTUIIMAdapterDisabledDoesNotStart(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime("slack-team")
	in := tui2.IMAdapterConfigInfo{
		Name: "slack-team", Platform: "slack", Enabled: false, Workspace: "/tmp/ws",
		Extra: map[string]string{"bot_token": "xoxb-old", "custom_opt": "v1", "workspace": "/tmp/ws"},
		Env:   map[string]string{"SLACK_BOT_TOKEN": "old-env-token", "DEBUG": "1"},
	}
	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws"}, "slack-team", in); err != nil {
		t.Fatalf("save: %v", err)
	}
	if !reflect.DeepEqual(rt.events, []string{"stop:slack-team", "start-unstarted"}) {
		t.Fatalf("runtime events = %v, want [stop:slack-team], no start of it, then the revive pass", rt.events)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "slack-team"); saved.Enabled {
		t.Fatal("adapter must be disabled on disk")
	}
}

// An adapter that is not running is started without a stop; with no IM
// runtime only the config is written.
func TestSaveOpenTUIIMAdapterStartsWithoutStopWhenIdle(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime()
	in := tui2.IMAdapterConfigInfo{
		Name: "slack-team", Platform: "slack", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"bot_token": "xoxb-old", "custom_opt": "v1", "workspace": "/tmp/ws"},
		Env:   map[string]string{"SLACK_BOT_TOKEN": "old-env-token", "DEBUG": "1"},
	}
	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws"}, "slack-team", in); err != nil {
		t.Fatalf("save: %v", err)
	}
	if !reflect.DeepEqual(rt.events, []string{"start:slack-team", "start-unstarted"}) {
		t.Fatalf("runtime events = %v, want start then the revive pass", rt.events)
	}

	// No runtime at all (config-only embedding): still persisted, and nothing
	// is started.
	in.Extra["custom_opt"] = "v9"
	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg, workingDir: "/tmp/ws"}, "slack-team", in); err != nil {
		t.Fatalf("config-only save: %v", err)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "slack-team"); saved.Extra["custom_opt"] != "v9" {
		t.Fatalf("config-only save did not persist: %+v", saved.Extra)
	}
}

// A rename still removes and adds: the fields the form does not show are
// carried over to the new name, and the old running adapter is stopped before
// the new one starts.
func TestSaveOpenTUIIMAdapterRenameCarriesHiddenFields(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime("slack-team")
	rt.bindings["slack-team"] = []string{"/tmp/ws"}
	in := tui2.IMAdapterConfigInfo{
		Name: "slack-renamed", Platform: "slack", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"bot_token": "xoxb-old", "custom_opt": "v1", "workspace": "/tmp/ws"},
		Env:   map[string]string{"SLACK_BOT_TOKEN": "old-env-token", "DEBUG": "1"},
	}
	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws"}, "slack-team", in); err != nil {
		t.Fatalf("save: %v", err)
	}
	joined := strings.Join(rt.events, ",")
	if strings.Count(joined, "start:") != 1 || !strings.Contains(joined, "start:slack-renamed") {
		t.Fatalf("starts = %v, want the renamed adapter started once", rt.events)
	}
	if !strings.Contains(joined, "unbind:slack-team") || !strings.Contains(joined, "bind:slack-renamed") {
		t.Fatalf("rename must move the binding: %v", rt.events)
	}
	if strings.Index(joined, "stop:slack-team") < 0 || strings.Index(joined, "stop:slack-team") > strings.Index(joined, "start:slack-renamed") {
		t.Fatalf("old adapter must be stopped before the new one starts: %v", rt.events)
	}
	if _, ok := cfg.GetIMAdapter("slack-team"); ok {
		t.Fatal("old name must be gone after a rename")
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "slack-renamed")
	if !reflect.DeepEqual(saved.AllowFrom, []string{"U123"}) || saved.OutputMode != "compact" || len(saved.Targets) != 1 || saved.Env["DEBUG"] != "1" {
		t.Fatalf("hidden adapter fields lost on rename: %+v", saved)
	}
}

// S4#21 review: a save also revives the other owned adapters that are
// configured but not running, like the pre-S4#21 editor did - after the edited
// adapter is started (so the revive pass cannot start it twice), also when the
// edited adapter fails to start (the config is saved either way).
func TestSaveOpenTUIIMAdapterRevivesUnstartedOwnedAdapters(t *testing.T) {
	cfg, _ := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime()
	in := tui2.IMAdapterConfigInfo{
		Name: "slack-team", Platform: "slack", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"bot_token": "xoxb-old", "custom_opt": "v1", "workspace": "/tmp/ws"},
		Env:   map[string]string{"SLACK_BOT_TOKEN": "old-env-token", "DEBUG": "1"},
	}
	_, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg, mgr: rt, startNamed: func(string) error {
		return errors.New("dial failed")
	}, workingDir: "/tmp/ws"}, "slack-team", in)
	if err == nil || !strings.Contains(err.Error(), "saved, but adapter failed to start: dial failed") {
		t.Fatalf("a failed start must still report 'saved', got %v", err)
	}
	if !reflect.DeepEqual(rt.events, []string{"start-unstarted"}) {
		t.Fatalf("runtime events = %v, want the revive pass even when the edited adapter failed to start", rt.events)
	}
}
