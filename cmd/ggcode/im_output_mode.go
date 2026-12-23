package main

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
)

// imAdapterOutputModes collects the per-adapter output_mode overrides from
// the config for the IM runtime's delivery filter (tui2-retirement S4#18).
// Adapters without an override inherit and are left out.
func imAdapterOutputModes(imCfg config.IMConfig) map[string]string {
	modes := make(map[string]string, len(imCfg.Adapters))
	for name, acfg := range imCfg.Adapters {
		if mode := strings.TrimSpace(acfg.OutputMode); mode != "" {
			modes[name] = mode
		}
	}
	return modes
}

// applyOpenTUIIMOutputModes re-reads the per-adapter output modes from the
// config into the runtime; called at startup and after every panel change.
func applyOpenTUIIMOutputModes(cfg *config.Config, mgr *im.Manager) {
	if cfg == nil || mgr == nil {
		return
	}
	mgr.ApplyAdapterOutputModes(imAdapterOutputModes(cfg.IMSnapshot()))
}

// setOpenTUIIMOutputMode is the /im panel's o key: persist the global
// im.output_mode, then switch the emitter (it forwards the mode to the
// runtime's delivery filter). A rejected mode leaves the emitter untouched.
func setOpenTUIIMOutputMode(cfg *config.Config, emitter *im.IMEmitter, mode string) error {
	if cfg == nil {
		return fmt.Errorf("config unavailable")
	}
	if err := cfg.SetIMOutputMode(mode); err != nil {
		return err
	}
	emitter.SetOutputMode(mode)
	return nil
}

// setOpenTUIIMAdapterOutputMode is the /im panel's O key: persist the
// adapter's own output_mode override ("" = inherit), then reload the
// per-adapter modes the runtime filters delivery by.
func setOpenTUIIMAdapterOutputMode(cfg *config.Config, mgr *im.Manager, name, mode string) error {
	if cfg == nil {
		return fmt.Errorf("config unavailable")
	}
	if err := cfg.SetIMAdapterOutputMode(name, mode); err != nil {
		return err
	}
	applyOpenTUIIMOutputModes(cfg, mgr)
	return nil
}
