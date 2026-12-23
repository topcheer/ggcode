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

// The rollback restores only the flags its own enable-all wrote (#6221
// follow-up). Three adapters are current and one, dummy-m, is muted:
// disable-all skips muted bindings, so dummy-m stays current and enabled
// while a, b and c move to the disabled set. c comes back on its own between
// the two bulk actions (a single enable), so enable-all's `names` are a and
// b only; while it restarts them another path disables c again. After dummy-b's
// restart fails: b is restored to enabled=false in the config and on disk,
// c (disabled, but not by this enable-all's flags) and dummy-m (never
// disabled) keep enabled=true, and the error counts exactly b.
func TestOpenTUIIMBulkActionEnableAllRollbackRestoresOnlyItsOwnFlags(t *testing.T) {
	mgr := newTestIMManager(t)
	mgr.BindSession(im.SessionBinding{SessionID: "session-1", Workspace: "/tmp/ws"})
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	cfg := &config.Config{FirstRun: true, FilePath: cfgPath}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"dummy-a": {Enabled: true, Platform: "dummy"},
		"dummy-b": {Enabled: true, Platform: "dummy"},
		"dummy-c": {Enabled: true, Platform: "dummy"},
		"dummy-m": {Enabled: true, Platform: "dummy"},
	}
	for _, name := range []string{"dummy-a", "dummy-b", "dummy-c", "dummy-m"} {
		startBulkTestDummyAdapter(t, mgr, cfg.IMSnapshot(), name)
	}
	if err := mgr.MuteBinding("dummy-m"); err != nil {
		t.Fatalf("mute dummy-m: %v", err)
	}
	saves := 0
	save := func() error { saves++; return cfg.Save() }
	if _, err := openTUIIMBulkAction(cfg, mgr, "disable-all", save); err != nil {
		t.Fatalf("disable-all: %v", err)
	}
	if names := disabledBindingAdapters(mgr); strings.Join(names, ",") != "dummy-a,dummy-b,dummy-c" {
		t.Fatalf("disabled after disable-all = %v, want a, b, c (the muted dummy-m is skipped)", names)
	}
	if !cfg.IM.Adapters["dummy-m"].Enabled {
		t.Fatal("precondition: a muted binding keeps enabled=true through disable-all")
	}
	// c is enabled on its own again (the single-adapter enable path) before
	// the bulk enable-all, so it is current and not among the bulk's names.
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	withPorts := cfg.IMSnapshot()
	for _, name := range []string{"dummy-a", "dummy-b", "dummy-c"} {
		adapter := withPorts.Adapters[name]
		adapter.Extra = map[string]interface{}{"port_file": filepath.Join(t.TempDir(), name+".port")}
		withPorts.Adapters[name] = adapter
	}
	if err := cfg.SetIMAdapterEnabled("dummy-c", true); err != nil {
		t.Fatal(err)
	}
	if err := mgr.EnableBinding("dummy-c"); err != nil {
		t.Fatalf("enable dummy-c on its own: %v", err)
	}
	mgr.SetOnRestart(func(name string) error {
		switch name {
		case "dummy-a":
			// Another path disables c while the enable-all restarts a and b.
			if err := mgr.DisableBinding("dummy-c"); err != nil {
				return err
			}
			return im.StartNamedAdapter(ctx, withPorts, name, mgr)
		case "dummy-b":
			return errors.New("dial: refused")
		}
		return im.StartNamedAdapter(ctx, withPorts, name, mgr)
	})
	count, err := openTUIIMBulkAction(cfg, mgr, "enable-all", save)
	if err == nil || !strings.Contains(err.Error(), "config restored for 1 adapter(s)") || !strings.Contains(err.Error(), "dummy-b") {
		t.Fatalf("enable-all err = %v, want exactly dummy-b restored", err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want the 2 bindings EnableAll moved back", count)
	}
	if cfg.IM.Adapters["dummy-b"].Enabled || reloadIMSaveAdapter(t, cfgPath, "dummy-b").Enabled {
		t.Fatal("dummy-b must be enabled=false in the config and on disk")
	}
	if !cfg.IM.Adapters["dummy-a"].Enabled || !reloadIMSaveAdapter(t, cfgPath, "dummy-a").Enabled {
		t.Fatal("dummy-a restarted: it must stay enabled")
	}
	// c was disabled during the enable-all, but its flag was not this
	// enable-all's to restore; the rollback must leave it alone.
	if !cfg.IM.Adapters["dummy-c"].Enabled || !reloadIMSaveAdapter(t, cfgPath, "dummy-c").Enabled {
		t.Fatal("dummy-c was not among the enable-all's flags: the rollback must not switch it off")
	}
	if !cfg.IM.Adapters["dummy-m"].Enabled || !reloadIMSaveAdapter(t, cfgPath, "dummy-m").Enabled {
		t.Fatal("the muted dummy-m was never disabled: the rollback must leave its flag alone")
	}
	if disabled := mgr.DisabledBindings(); len(disabled) != 2 {
		t.Fatalf("disabled bindings = %v, want b (restored) and c (the other path's)", disabled)
	}
	if saves != 1 {
		t.Fatalf("saves = %d, want only disable-all's save", saves)
	}
}
