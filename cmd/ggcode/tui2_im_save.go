package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

// imSaveRuntime is the slice of *im.Manager the IM form save needs. Tests pass
// a recorder so the stop -> start -> revive order can be asserted (S4#21).
type imSaveRuntime interface {
	AdapterBindings(name string) []string
	UnbindAdapter(name string) error
	BindAdapterToWorkspace(name, workspace string) error
	Snapshot() im.StatusSnapshot
	StopAdapter(name string)
	StartUnstartedOwnedAdapters()
}

// imSaveDeps groups what saveOpenTUIIMAdapter needs from the tui2 runtime.
type imSaveDeps struct {
	cfg        *config.Config
	mgr        imSaveRuntime // nil = no IM runtime (config only)
	startNamed func(name string) error
	workingDir string
}

// imAdapterRunning mirrors the legacy TUI's isAdapterRunning
// (internal/tui/im_edit.go): the manager reports the adapter and it is not
// in the "disconnected" state.
func imAdapterRunning(mgr imSaveRuntime, name string) bool {
	if mgr == nil || strings.TrimSpace(name) == "" {
		return false
	}
	for _, state := range mgr.Snapshot().Adapters {
		if state.Name == name {
			return state.Status != "disconnected"
		}
	}
	return false
}

// openTUIIMSaveDeps is the save wiring the IM form and the WeChat QR login
// share: the config, the runtime (nil = no IM runtime) and the named start.
func openTUIIMSaveDeps(cfg *config.Config, mgr *im.Manager, workingDir string) imSaveDeps {
	var runtime imSaveRuntime
	if mgr != nil {
		runtime = mgr
	}
	return imSaveDeps{
		cfg: cfg, mgr: runtime, workingDir: workingDir,
		startNamed: func(name string) error {
			return im.StartNamedAdapter(context.Background(), cfg.IMSnapshot(), name, mgr)
		},
	}
}

// saveOpenTUIIMAdapter persists the IM form and restarts the adapter (S4#21).
//
// Editing an existing adapter under the same name goes through the config
// APIs the legacy editor used (SetIMAdapterExtra / SetIMAdapterEnv), so every
// field the form does not show (targets, allow_from, transport, ...) survives;
// the previous remove + add rebuild silently dropped them. A new adapter, a
// rename or a platform change still removes and adds (there is no rename
// API), carrying those fields over.
//
// A running adapter is stopped before it is started again, like the legacy
// editor did: tui2 never stopped it, so editing a token left the old
// goroutine connected (RegisterAdapterCancel overwrites the cancel map) and
// the old connection kept answering. A disabled adapter is stopped and not
// started. Like the pre-S4#21 editor, a save then revives the other owned
// adapters that are configured but not running.
//
// For a nostr adapter the legacy create rules run first (S4#9): a blank
// private_key generates one and blank relays get the default trio; the result
// carries the npub QR and the one-time nsec notice for the form to show.
func saveOpenTUIIMAdapter(d imSaveDeps, original string, in tui2.IMAdapterConfigInfo) (tui2.IMSaveResult, error) {
	if d.cfg == nil {
		return tui2.IMSaveResult{}, fmt.Errorf("config unavailable")
	}
	result, err := prepareOpenTUINostrKey(&in)
	if err != nil {
		return tui2.IMSaveResult{}, err
	}
	// Whether the adapter runs is read before anything is replaced: a rename
	// unbinds the old name on the way, and the stop must still happen.
	stopName := in.Name
	if original != "" && original != in.Name {
		stopName = original
	}
	wasRunning := imAdapterRunning(d.mgr, stopName)
	if old, ok := d.cfg.GetIMAdapter(in.Name); ok && original == in.Name && old.Platform == in.Platform {
		if err := patchOpenTUIIMAdapter(d.cfg, in.Name, in); err != nil {
			return tui2.IMSaveResult{}, err
		}
	} else if err := replaceOpenTUIIMAdapter(d, original, in); err != nil {
		return tui2.IMSaveResult{}, err
	}
	if d.mgr == nil {
		return result, nil
	}
	if wasRunning {
		d.mgr.StopAdapter(stopName)
	}
	// The edited adapter starts first; then every other owned adapter that is
	// configured but not running is revived (StartUnstartedOwnedAdapters skips
	// the one just started, so it is not started twice). A disabled adapter is
	// not started; the others still are.
	var startErr error
	if in.Enabled && d.startNamed != nil {
		startErr = d.startNamed(in.Name)
	}
	d.mgr.StartUnstartedOwnedAdapters()
	if startErr != nil {
		return result, fmt.Errorf("saved, but adapter failed to start: %w", startErr)
	}
	return result, nil
}

// patchOpenTUIIMAdapter applies the form to an existing adapter key by key.
func patchOpenTUIIMAdapter(cfg *config.Config, name string, in tui2.IMAdapterConfigInfo) error {
	if err := cfg.SetIMAdapterEnabled(name, in.Enabled); err != nil {
		return err
	}
	if err := cfg.SetIMAdapterExtra(name, "workspace", in.Workspace); err != nil {
		return err
	}
	for _, key := range sortedIMKeys(in.Extra) {
		if key == "workspace" {
			continue
		}
		if err := cfg.SetIMAdapterExtra(name, key, in.Extra[key]); err != nil {
			return err
		}
	}
	for _, key := range in.EnvRemoved {
		if err := cfg.DeleteIMAdapterEnv(name, key); err != nil {
			return err
		}
	}
	for _, key := range sortedIMKeys(in.Env) {
		if err := cfg.SetIMAdapterEnv(name, key, in.Env[key]); err != nil {
			return err
		}
	}
	return nil
}

// replaceOpenTUIIMAdapter removes the old adapter (if any) and adds the new
// one, carrying over the fields the form does not edit, then moves a binding
// for the current workspace to the new name like before.
func replaceOpenTUIIMAdapter(d imSaveDeps, original string, in tui2.IMAdapterConfigInfo) error {
	cfg, mgr := d.cfg, d.mgr
	extra := make(map[string]interface{}, len(in.Extra)+1)
	for k, v := range in.Extra {
		extra[k] = v
	}
	extra["workspace"] = in.Workspace
	adapter := config.IMAdapterConfig{
		Enabled: in.Enabled, Platform: in.Platform, Extra: extra,
		Env: copyIMEnv(in.Env),
	}
	var old config.IMAdapterConfig
	var oldBindings []string
	if original != "" {
		old, _ = cfg.GetIMAdapter(original)
		if mgr != nil {
			oldBindings = mgr.AdapterBindings(original)
		}
		carryIMFields(&adapter, old)
		if err := cfg.RemoveIMAdapter(original); err != nil {
			return err
		}
	}
	if err := cfg.AddIMAdapter(in.Name, adapter); err != nil {
		// Keep the old configuration if the new one cannot be written.
		if original != "" {
			_ = cfg.AddIMAdapter(original, old)
		}
		return err
	}
	if mgr == nil {
		return nil
	}
	if original != "" && original != in.Name {
		_ = mgr.UnbindAdapter(original)
		for _, ws := range oldBindings {
			if strings.EqualFold(strings.TrimSpace(ws), strings.TrimSpace(d.workingDir)) {
				_ = mgr.BindAdapterToWorkspace(in.Name, d.workingDir)
				break
			}
		}
	}
	return nil
}

// carryIMFields copies the config fields the form does not edit from the old
// adapter to its replacement, so a rename keeps them.
func carryIMFields(dst *config.IMAdapterConfig, old config.IMAdapterConfig) {
	dst.Transport = old.Transport
	dst.Command = old.Command
	dst.Args = append([]string(nil), old.Args...)
	dst.AllowFrom = append([]string(nil), old.AllowFrom...)
	dst.OutputMode = old.OutputMode
	dst.Targets = append([]config.IMTargetConfig(nil), old.Targets...)
	if dst.Env == nil && old.Env != nil {
		dst.Env = copyIMEnv(old.Env)
	}
}

func copyIMEnv(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// sortedIMKeys keeps the config writes deterministic.
func sortedIMKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
