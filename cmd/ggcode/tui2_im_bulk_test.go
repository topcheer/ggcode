package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
)

// startBulkTestDummyAdapter runs the dummy adapter through the real
// StartNamedAdapter path (it auto-binds its channel and serves /events) and
// returns once it is listening. It stops with the test or with disable-all.
func startBulkTestDummyAdapter(t *testing.T, mgr *im.Manager, imCfg config.IMConfig, name string) {
	t.Helper()
	portFile := filepath.Join(t.TempDir(), name+".port")
	adapterCfg := imCfg.Adapters[name]
	adapterCfg.Extra = map[string]interface{}{"port_file": portFile}
	imCfg.Adapters[name] = adapterCfg
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = im.StartNamedAdapter(ctx, imCfg, name, mgr) }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(portFile); err == nil && strings.TrimSpace(string(data)) != "" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("dummy adapter %q did not start", name)
}

// The /im panel's batch actions (legacy M/U/D/E) reach the real manager:
// mute-all / unmute-all are runtime-only and never touch the config, and
// disable-all / enable-all persist exactly the adapters that have a binding
// (a configured adapter that was never bound is left alone, unlike the legacy
// TUI) with one Save per action (tui2-retirement S4#19).
func TestOpenTUIIMBulkActionsRunOnRealManager(t *testing.T) {
	mgr := newTestIMManager(t)
	mgr.BindSession(im.SessionBinding{SessionID: "session-1", Workspace: "/tmp/ws"})
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{FirstRun: true, FilePath: cfgPath}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"dummy-a":       {Enabled: true, Platform: "dummy"},
		"dummy-b":       {Enabled: true, Platform: "dummy"},
		"slack-unbound": {Enabled: true, Platform: "slack"},
	}
	startBulkTestDummyAdapter(t, mgr, cfg.IMSnapshot(), "dummy-a")
	startBulkTestDummyAdapter(t, mgr, cfg.IMSnapshot(), "dummy-b")
	if n := len(mgr.Snapshot().CurrentBindings); n != 2 {
		t.Fatalf("bound adapters = %d, want 2 (both dummy adapters auto-bind)", n)
	}
	saves := 0
	save := func() error { saves++; return cfg.Save() }

	// mute-all: runtime only, nothing persisted.
	count, err := openTUIIMAction(cfg, mgr, "mute-all", "", "/tmp/ws")
	if err != nil || count != 2 {
		t.Fatalf("mute-all = %d, %v; want 2, nil", count, err)
	}
	if n := len(mgr.MutedBindings()); n != 2 {
		t.Fatalf("muted bindings after mute-all = %d, want 2", n)
	}
	if saves != 0 {
		t.Fatalf("mute-all persisted the config %d time(s); mute is runtime-only", saves)
	}
	count, err = openTUIIMBulkAction(cfg, mgr, "unmute-all", save)
	if err != nil || count != 2 {
		t.Fatalf("unmute-all = %d, %v; want 2, nil", count, err)
	}
	if n := len(mgr.MutedBindings()); n != 0 {
		t.Fatalf("muted bindings after unmute-all = %d, want 0", n)
	}

	// disable-all: the two running adapters stop and move to disabled, their
	// config flags switch off, the unbound adapter keeps its flag, one Save.
	// (Through openTUIIMBulkAction directly so the Save can be counted;
	// openTUIIMAction only forwards to it with cfg.Save.)
	count, err = openTUIIMBulkAction(cfg, mgr, "disable-all", save)
	if err != nil || count != 2 {
		t.Fatalf("disable-all = %d, %v; want 2, nil", count, err)
	}
	if n := len(mgr.DisabledBindings()); n != 2 {
		t.Fatalf("disabled bindings after disable-all = %d, want 2", n)
	}
	if n := len(mgr.Snapshot().CurrentBindings); n != 0 {
		t.Fatalf("current bindings after disable-all = %d, want 0", n)
	}
	if err := mgr.Emit(context.Background(), im.OutboundEvent{Kind: im.OutboundEventText, Text: "x"}); err == nil {
		t.Fatal("disable-all left a running adapter to deliver to")
	}
	for _, name := range []string{"dummy-a", "dummy-b"} {
		if cfg.IM.Adapters[name].Enabled {
			t.Fatalf("config: %q still enabled after disable-all", name)
		}
		if saved := reloadIMSaveAdapter(t, cfgPath, name); saved.Enabled {
			t.Fatalf("disk: %q still enabled after disable-all", name)
		}
	}
	if !cfg.IM.Adapters["slack-unbound"].Enabled {
		t.Fatal("disable-all switched off the unbound configured adapter; only bound adapters are persisted")
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "slack-unbound"); !saved.Enabled {
		t.Fatal("disk: the unbound configured adapter must stay enabled")
	}
	if saves != 1 {
		t.Fatalf("disable-all saved the config %d time(s), want 1", saves)
	}

	// enable-all: the undo. The flags are set before EnableAll so the restart
	// (through onRestart) sees the adapters enabled; one more Save.
	restarted := map[string]bool{}
	mgr.SetOnRestart(func(name string) error { restarted[name] = true; return nil })
	count, err = openTUIIMBulkAction(cfg, mgr, "enable-all", save)
	if err != nil || count != 2 {
		t.Fatalf("enable-all = %d, %v; want 2, nil", count, err)
	}
	if n := len(mgr.DisabledBindings()); n != 0 {
		t.Fatalf("disabled bindings after enable-all = %d, want 0", n)
	}
	for _, name := range []string{"dummy-a", "dummy-b"} {
		if !restarted[name] {
			t.Fatalf("enable-all did not restart %q", name)
		}
		if !cfg.IM.Adapters[name].Enabled {
			t.Fatalf("config: %q not enabled after enable-all", name)
		}
	}
	if saves != 2 {
		t.Fatalf("enable-all saved the config %d time(s) in total, want 2", saves)
	}
}

// The batch actions need the runtime; unknown batch actions and a missing
// runtime are reported, not ignored.
func TestOpenTUIIMBulkActionErrors(t *testing.T) {
	if _, err := openTUIIMAction(nil, nil, "mute-all", "", "/tmp/ws"); err == nil {
		t.Fatal("mute-all without an IM runtime must fail")
	}
	mgr := newTestIMManager(t)
	if _, err := openTUIIMBulkAction(&config.Config{}, mgr, "bogus-all", func() error { return nil }); err == nil {
		t.Fatal("an unknown batch action must fail")
	}
	if _, err := openTUIIMAction(nil, mgr, "disable-all", "", "/tmp/ws"); err == nil {
		t.Fatal("disable-all without a config must fail")
	}
	if _, err := openTUIIMAction(nil, mgr, "toggle", "", "/tmp/ws"); err == nil {
		t.Fatal("a per-adapter action without an adapter name must fail")
	}
}
