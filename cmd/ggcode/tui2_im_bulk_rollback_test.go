package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
)

// A failed enable-all is rolled back (#6217 follow-up). EnableAll moves every
// disabled binding back to current before it restarts anything and the config
// was already written enabled, so the adapter whose restart failed goes back
// to disabled in the runtime and to enabled=false in the config (on disk
// too), the one that restarted stays enabled, the final Save does not run,
// and the error says how many adapters were restored. `E` can then retry.
func TestOpenTUIIMBulkActionEnableAllRollsBackOnRestartFailure(t *testing.T) {
	mgr := newTestIMManager(t)
	mgr.BindSession(im.SessionBinding{SessionID: "session-1", Workspace: "/tmp/ws"})
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{FirstRun: true, FilePath: cfgPath}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"dummy-a": {Enabled: true, Platform: "dummy"},
		"dummy-b": {Enabled: true, Platform: "dummy"},
	}
	startBulkTestDummyAdapter(t, mgr, cfg.IMSnapshot(), "dummy-a")
	startBulkTestDummyAdapter(t, mgr, cfg.IMSnapshot(), "dummy-b")
	saves := 0
	save := func() error { saves++; return cfg.Save() }
	if _, err := openTUIIMBulkAction(cfg, mgr, "disable-all", save); err != nil {
		t.Fatalf("disable-all: %v", err)
	}

	// dummy-a restarts for real (its own port file, like the first start);
	// dummy-b's restart fails.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	withPorts := cfg.IMSnapshot()
	for _, name := range []string{"dummy-a", "dummy-b"} {
		adapter := withPorts.Adapters[name]
		adapter.Extra = map[string]interface{}{"port_file": filepath.Join(t.TempDir(), name+".port")}
		withPorts.Adapters[name] = adapter
	}
	mgr.SetOnRestart(func(name string) error {
		if name == "dummy-b" {
			return errors.New("dial: refused")
		}
		return im.StartNamedAdapter(ctx, withPorts, name, mgr)
	})
	count, err := openTUIIMBulkAction(cfg, mgr, "enable-all", save)
	if err == nil || !strings.Contains(err.Error(), "config restored for 1 adapter(s)") || !strings.Contains(err.Error(), "dummy-b") || !strings.Contains(err.Error(), "dial: refused") || strings.Count(err.Error(), "enable-all") != 1 {
		t.Fatalf("enable-all err = %v, want the restore notice around the restart failure", err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want the 2 bindings EnableAll moved back", count)
	}
	if !cfg.IM.Adapters["dummy-a"].Enabled || !reloadIMSaveAdapter(t, cfgPath, "dummy-a").Enabled {
		t.Fatal("dummy-a restarted: it must stay enabled in the config and on disk")
	}
	if cfg.IM.Adapters["dummy-b"].Enabled {
		t.Fatal("config: dummy-b must be enabled=false after the failed restart")
	}
	if reloadIMSaveAdapter(t, cfgPath, "dummy-b").Enabled {
		t.Fatal("disk: dummy-b must end with enabled: false")
	}
	disabled := mgr.DisabledBindings()
	if len(disabled) != 1 || disabled[0].Adapter != "dummy-b" {
		t.Fatalf("disabled bindings = %v, want dummy-b back in the disabled set so E can retry", disabled)
	}
	if saves != 1 {
		t.Fatalf("saves = %d, want only disable-all's save (the failed enable-all must not save)", saves)
	}

	// E retries just the restored adapter and brings it back.
	mgr.SetOnRestart(func(name string) error { return im.StartNamedAdapter(ctx, withPorts, name, mgr) })
	count, err = openTUIIMBulkAction(cfg, mgr, "enable-all", save)
	if err != nil || count != 1 {
		t.Fatalf("retry enable-all = %d, %v; want 1, nil", count, err)
	}
	if !cfg.IM.Adapters["dummy-b"].Enabled || !reloadIMSaveAdapter(t, cfgPath, "dummy-b").Enabled {
		t.Fatal("the retried adapter must be enabled again in the config and on disk")
	}
	if n := len(mgr.DisabledBindings()); n != 0 {
		t.Fatalf("disabled bindings after the retry = %d, want 0", n)
	}
}

// When every restart succeeds nothing is restored, and an enable-all with
// nothing to do does not save.
func TestOpenTUIIMBulkActionEnableAllSuccessIsUnchanged(t *testing.T) {
	mgr := newTestIMManager(t)
	cfg := &config.Config{FirstRun: true, FilePath: filepath.Join(t.TempDir(), "config.yaml")}
	saves := 0
	save := func() error { saves++; return cfg.Save() }
	mgr.SetOnRestart(func(string) error { return errors.New("must not be called") })
	count, err := openTUIIMBulkAction(cfg, mgr, "enable-all", save)
	if err != nil || count != 0 || saves != 0 {
		t.Fatalf("enable-all with nothing disabled = %d, %v, saves %d; want 0, nil, 0", count, err, saves)
	}
}
