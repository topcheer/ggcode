package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

// openTUIIMPanelDeps is what the IM panel's callbacks close over. The
// manager is the process's, but everything else is the AGENT's own: its
// config (the adapters it configures and saves), its workspace (where a
// binding lands - BindAdapterToWorkspace - and the "here" of the listing),
// its chat emitter (output modes) and its session store. Home's panel
// binds home's workspace, a seat's panel binds that seat's, the Room
// host's panel binds the Room host's: in Room mode home is just the seat
// the process was started with, so no binding belongs to "the process"
// (owner rule, 2027-01-01).
type openTUIIMPanelDeps struct {
	cfg        *config.Config
	imMgr      *im.Manager
	imEmitter  *im.IMEmitter
	workingDir string
	storeDir   string
}

// wireOpenTUIIMPanel sets the IM panel's callbacks on opts over the given
// agent's own config, workspace, emitter and store (see openTUIIMPanelDeps).
// A nil config leaves opts untouched; a nil manager makes the actions
// answer "IM runtime unavailable", as before.
func wireOpenTUIIMPanel(opts *tui2.Options, d openTUIIMPanelDeps) {
	if opts == nil || d.cfg == nil {
		return
	}
	opts.IMProvider = func() []tui2.IMAdapterInfo { return openTUIIMInfos(d.cfg, d.imMgr, d.workingDir, d.storeDir) }
	opts.OnIMAction = func(action, name string) (int, error) {
		return openTUIIMAction(d.cfg, d.imMgr, action, name, d.workingDir)
	}
	opts.IMConfigProvider = func() []tui2.IMAdapterConfigInfo {
		out := make([]tui2.IMAdapterConfigInfo, 0, len(d.cfg.IM.Adapters))
		for name, acfg := range d.cfg.IM.Adapters {
			extra := make(map[string]string, len(acfg.Extra))
			for k, v := range acfg.Extra {
				if s, ok := v.(string); ok {
					extra[k] = s
				} else {
					extra[k] = fmt.Sprint(v)
				}
			}
			workspace := extra["workspace"]
			env := make(map[string]string, len(acfg.Env))
			for k, v := range acfg.Env {
				env[k] = v
			}
			out = append(out, tui2.IMAdapterConfigInfo{
				Name: name, Platform: acfg.Platform, Enabled: acfg.Enabled,
				Workspace: workspace, OutputMode: strings.TrimSpace(acfg.OutputMode), Extra: extra, Env: env,
			})
		}
		return out
	}
	opts.OnIMSave = func(original string, in tui2.IMAdapterConfigInfo) (tui2.IMSaveResult, error) {
		return saveOpenTUIIMAdapter(openTUIIMSaveDeps(d.cfg, d.imMgr, d.workingDir), original, in)
	}
	opts.OnIMNostrKeygen = func(name string) (tui2.IMSaveResult, error) {
		return nostrKeygenOpenTUIIMAdapter(openTUIIMSaveDeps(d.cfg, d.imMgr, d.workingDir), name)
	}
	opts.OnIMWechatConfirm = func(name, botToken string) (string, error) {
		return confirmOpenTUIWechatLogin(openTUIIMSaveDeps(d.cfg, d.imMgr, d.workingDir), name, botToken)
	}
	opts.OnIMDelete = func(name string) error {
		if d.imMgr != nil {
			_ = d.imMgr.UnbindAdapter(name)
		}
		if err := d.cfg.RemoveIMAdapter(name); err != nil {
			return err
		}
		return nil
	}
	opts.OnIMBind = func(name string) error {
		if d.imMgr == nil {
			return fmt.Errorf("IM runtime unavailable")
		}
		acfg, ok := d.cfg.IM.Adapters[name]
		if !ok {
			return fmt.Errorf("IM adapter %q is not configured", name)
		}
		if !acfg.Enabled {
			if err := d.cfg.SetIMAdapterEnabled(name, true); err != nil {
				return err
			}
		}
		if err := d.imMgr.BindAdapterToWorkspace(name, d.workingDir); err != nil {
			return err
		}
		if d.imMgr.IsMuted(name) {
			if err := d.imMgr.UnmuteBinding(name); err != nil {
				return err
			}
		}
		return im.StartNamedAdapter(context.Background(), d.cfg.IMSnapshot(), name, d.imMgr)
	}
	opts.OnIMRebind = func(name string) error {
		if d.imMgr == nil {
			return fmt.Errorf("IM runtime unavailable")
		}
		acfg, ok := d.cfg.IM.Adapters[name]
		if !ok {
			return fmt.Errorf("IM adapter %q is not configured", name)
		}
		if !acfg.Enabled {
			if err := d.cfg.SetIMAdapterEnabled(name, true); err != nil {
				return err
			}
		}
		if err := d.imMgr.ClearChannelByAdapter(name); err != nil && !errors.Is(err, im.ErrNoChannelBound) {
			return err
		}
		if err := d.imMgr.BindAdapterToWorkspace(name, d.workingDir); err != nil {
			return err
		}
		if d.imMgr.IsMuted(name) {
			if err := d.imMgr.UnmuteBinding(name); err != nil {
				return err
			}
		}
		return im.StartNamedAdapter(context.Background(), d.cfg.IMSnapshot(), name, d.imMgr)
	}
	opts.OnIMPairingReject = func() error {
		if d.imMgr == nil {
			return fmt.Errorf("IM runtime unavailable")
		}
		// The challenge is not needed here: the manager sends the
		// pairing-rejected receipt to the peer itself (tui2-retirement
		// S4#22), so every caller of RejectPendingPairing delivers it.
		_, _, err := d.imMgr.RejectPendingPairing()
		if err != nil && !errors.Is(err, im.ErrNoPendingPairing) {
			return err
		}
		return nil
	}
	// /im output modes (tui2-retirement S4#18): o persists the global
	// im.output_mode and switches the emitter (which forwards it to the
	// runtime); O persists the adapter's own output_mode and reloads the
	// per-adapter modes the delivery filter runs under.
	opts.IMOutputModeProvider = func() string { return d.imEmitter.OutputMode() }
	opts.OnIMOutputMode = func(mode string) error { return setOpenTUIIMOutputMode(d.cfg, d.imEmitter, mode) }
	opts.OnIMAdapterOutputMode = func(name, mode string) error {
		return setOpenTUIIMAdapterOutputMode(d.cfg, d.imMgr, name, mode)
	}
	opts.IMPairingProvider = func() *tui2.IMPairingInfo {
		if d.imMgr == nil {
			return nil
		}
		return imPairingInfoFromSnapshot(d.imMgr.Snapshot())
	}
	opts.OnIMUnbind = func(name string) error {
		if d.imMgr == nil {
			return fmt.Errorf("IM runtime unavailable")
		}
		return d.imMgr.UnbindAdapter(name)
	}
	opts.OnIMClearChannel = func(name string) error {
		if d.imMgr == nil {
			return fmt.Errorf("IM runtime unavailable")
		}
		return d.imMgr.ClearChannelByAdapter(name)
	}
	opts.OnIMQR = func(name string) (tui2.IMQRSource, error) {
		return imQROpenTUI(d.cfg, d.imMgr, d.workingDir, name)
	}
	// WeChat QR login (S4#12): iLink's QR + status polls; the base URL is the
	// selected adapter's, or the public host when there is none yet.
	opts.OnIMWechatQR = func(name string) (string, string, error) {
		return wechatQRRequestOpenTUI(d.cfg, name)
	}
	opts.OnIMWechatPoll = func(name, token string) (string, string, error) {
		return wechatPollOpenTUI(d.cfg, name, token)
	}
	// Signal daemon step (S4#10): the form's status line probes the entered
	// base_url, docker on PATH gates the install offer, and d runs the
	// legacy Docker command off the UI goroutine.
	opts.OnIMSignalDaemonCheck = signalDaemonCheckOpenTUI
	opts.OnIMSignalDockerAvailable = signalDaemonDockerAvailableOpenTUI
	opts.OnIMSignalDaemonInstall = signalDaemonInstallOpenTUI
}
