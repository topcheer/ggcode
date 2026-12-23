package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

// imQRDeps builds the tui2 QR resolver's view of the IM runtime. Every
// platform hands out its QR differently and tui2 only used to know the
// contact link, which QQ, WhatsApp and Signal never publish (#6168).
func imQRDeps(mgr *im.Manager, cfg *config.Config, workingDir string) tui2.IMQRDeps {
	return tui2.IMQRDeps{
		State: func(name string) (string, string) {
			for _, st := range mgr.Snapshot().Adapters {
				if st.Name == name {
					return st.QRCode, st.ContactURI
				}
			}
			return "", ""
		},
		Platform: func(name string) string {
			adapterCfg, ok := cfg.GetIMAdapter(name)
			if !ok {
				return ""
			}
			return adapterCfg.Platform
		},
		Extra: func(name, key string) string {
			adapterCfg, ok := cfg.GetIMAdapter(name)
			if !ok {
				return ""
			}
			v, _ := adapterCfg.Extra[key].(string)
			return strings.TrimSpace(v)
		},
		ShareLink: func(ctx context.Context, name, callbackData string) (string, error) {
			if err := ensureQQShareBinding(ctx, mgr, cfg, name, workingDir); err != nil {
				return "", err
			}
			return mgr.GenerateShareLink(ctx, name, callbackData)
		},
		SignalQR:  func(baseURL string) ([]byte, error) { return im.FetchSignalQRCode(baseURL, "ggcode") },
		Workspace: workingDir,
	}
}

// imQROpenTUI is the shell's OnIMQR: the provider-aware QR of a configured
// adapter (QQ share link, WhatsApp login QR, Signal device-link QR or the
// bot's contact link, #6168). The resolver's "not yet" answer is returned
// as is, so the post-create auto-open (tui2 showIMQRWhenReady) sees it typed
// and retries instead of reporting a failure.
func imQROpenTUI(cfg *config.Config, mgr *im.Manager, workingDir, name string) (tui2.IMQRSource, error) {
	if mgr == nil {
		return tui2.IMQRSource{}, fmt.Errorf("IM runtime unavailable")
	}
	return tui2.ResolveIMQR(context.Background(), imQRDeps(mgr, cfg, workingDir), name)
}

// ensureQQShareBinding mirrors the legacy QQ panel's ensureQQBotBinding: only
// a running bot can mint a share link, and the chat the link opens has to
// land on this workspace, so a configured adapter is started and the
// workspace's QQ channel is bound when it has none yet.
func ensureQQShareBinding(ctx context.Context, mgr *im.Manager, cfg *config.Config, name, workingDir string) error {
	if !qqAdapterRunning(mgr, name) {
		if err := startQQAdapterForShareLink(ctx, mgr, cfg, name, workingDir); err != nil {
			return err
		}
	}
	for _, b := range mgr.CurrentBindings() {
		if b.Platform == im.PlatformQQ && b.Adapter == name && strings.TrimSpace(b.Workspace) == strings.TrimSpace(workingDir) {
			return nil
		}
	}
	// No Workspace on the pre-binding, exactly like the legacy panel: the
	// channel belongs to this workspace only once the chat completes
	// pairing, which is what writes Workspace.
	_, err := mgr.BindChannel(im.ChannelBinding{
		Platform: im.PlatformQQ,
		Adapter:  name,
		TargetID: tui2.QQDefaultTargetID(workingDir),
	})
	return err
}

// startQQAdapterForShareLink starts a configured QQ adapter that is not
// running in this seat yet. The IM config is global, so the panel also lists
// adapters bound in other workspaces; starting one of those here would put
// two seats on the same bot, so its QR stays with the owning session.
func startQQAdapterForShareLink(ctx context.Context, mgr *im.Manager, cfg *config.Config, name, workingDir string) error {
	adapterCfg, ok := cfg.GetIMAdapter(name)
	if !ok {
		return fmt.Errorf("adapter %q is not configured", name)
	}
	if !adapterCfg.Enabled {
		return fmt.Errorf("adapter %q is disabled - enable it first", name)
	}
	if !strings.EqualFold(adapterCfg.Platform, string(im.PlatformQQ)) {
		return fmt.Errorf("adapter %q is not a QQ adapter", name)
	}
	if owner, elsewhere := qqBindingOwnedElsewhere(mgr.CurrentBindings(), name, workingDir); elsewhere {
		return fmt.Errorf("adapter %q is bound to another workspace (%s); show its QR from that workspace's session", name, owner)
	}
	return im.StartNamedAdapter(ctx, cfg.IMSnapshot(), name, mgr)
}

func qqAdapterRunning(mgr *im.Manager, name string) bool {
	for _, st := range mgr.Snapshot().Adapters {
		if st.Name == name {
			return true
		}
	}
	return false
}

// qqBindingOwnedElsewhere reports whether a current binding already ties the
// adapter to a workspace other than workingDir (a pre-binding has no
// Workspace yet and does not count).
func qqBindingOwnedElsewhere(bindings []im.ChannelBinding, name, workingDir string) (string, bool) {
	workingDir = filepath.Clean(strings.TrimSpace(workingDir))
	for _, b := range bindings {
		owner := strings.TrimSpace(b.Workspace)
		if b.Adapter != name || owner == "" || filepath.Clean(owner) == workingDir {
			continue
		}
		return owner, true
	}
	return "", false
}
