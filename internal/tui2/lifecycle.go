package tui2

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
)

// handleLifecycleSlash implements share/tunnel/webui/restart/update commands.
// /share is the mobile pairing tunnel; /et and /webui share the unified WebUI
// panel (local WebUI plus public etunnel controls).
func (s *Shell) handleLifecycleSlash(cmd, arg string) {
	// arg keeps its case: only the subcommand word is matched case-insensitively
	// below, so an /et setup token is passed through verbatim.
	arg = strings.TrimSpace(arg)
	switch cmd {
	case "/webui":
		if s.opts.OnWebUIURL == nil && s.opts.OnETunnelStatus == nil && s.opts.OnETunnelStart == nil && s.opts.OnETunnelStop == nil && s.opts.OnETunnelLogin == nil && s.opts.OnETunnelSetup == nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "WebUI is not available in this session."}, true)
			s.SetStatus("WebUI unavailable")
			return
		}
		url := ""
		if s.opts.OnWebUIURL != nil {
			url = strings.TrimSpace(s.opts.OnWebUIURL())
		}
		if url == "" {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "WebUI server is not running. Showing the WebUI panel for local and etunnel status."}, true)
			s.SetStatus("WebUI not running")
			s.OpenWebUIPanel()
			return
		}
		if s.app.CopyText(url) {
			s.toast("Copied WebUI URL", s.theme.Success)
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "WebUI: " + url}, true)
		s.SetStatus("WebUI: " + url)
		s.OpenWebUIPanel()
	case "/share", "/tunnel":
		switch strings.ToLower(arg) {
		case "stop", "off":
			_ = s.stopShare()
		case "status", "show":
			s.OpenSharePanel()
		case "on", "start":
			s.startShare()
		default:
			s.startShare()
		}
	case "/unshare":
		_ = s.stopShare()
	case "/et":
		s.handleETunnelSlash(arg)
	case "/restart":
		if s.opts.OnRestart == nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Restart is not available in this session."}, true)
			s.SetStatus("Restart unavailable")
			return
		}
		debugMode := strings.EqualFold(arg, "debug")
		msg := "Restarting ggcode..."
		if debugMode {
			msg += " (debug mode enabled)"
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: msg}, true)
		s.SetStatus("Restarting")
		s.opts.OnRestart(debugMode)
	case "/update":
		if strings.EqualFold(arg, "check") {
			if s.opts.OnUpdateCheck == nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Update checking is not available in this session."}, true)
				s.SetStatus("Update unavailable")
				return
			}
			s.SetStatus("Checking for updates")
			result, err := s.opts.OnUpdateCheck()
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Update check failed: " + err.Error()}, true)
				s.SetStatus("Update check failed")
				s.toast("Update check failed", s.theme.Danger)
				return
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
			s.SetStatus("Update check complete")
			s.toast(strings.SplitN(result, "\n", 2)[0], s.theme.Success)
			return
		}
		if arg == "" && s.opts.OnUpdateReview != nil {
			s.SetStatus("Checking for updates")
			review, err := s.opts.OnUpdateReview()
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Update check failed: " + err.Error()}, true)
				s.SetStatus("Update check failed")
				return
			}
			// The sidebar hint follows the review: a release that is gone clears
			// it, a newer finding refreshes it (S6#60).
			if review.HasUpdate {
				s.SetUpdateHint(review.CurrentVersion, review.LatestVersion)
			} else {
				s.SetUpdateHint("", "")
			}
			s.OpenUpdateReview(review)
			return
		}
		if s.opts.OnUpdateApply == nil {
			if s.opts.OnUpdateCheck == nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Update is not available in this session."}, true)
				s.SetStatus("Update unavailable")
				return
			}
			s.SetStatus("Checking for updates")
			result, err := s.opts.OnUpdateCheck()
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Update check failed: " + err.Error()}, true)
				s.SetStatus("Update check failed")
				return
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
			s.SetStatus("Update check complete")
			return
		}
		// Exact catalog keys: SetStatus translates them itself (shell.go SetStatus
		// keeps the key in statusRaw and renders trUI(key)), so no inner trUI -
		// the second lookup was a no-op at set time and left the old language's
		// text in statusRaw, which a live /lang switch re-translates (F1 NB4).
		s.SetStatus("Preparing update")
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Preparing update…")}, true)
		result, err := s.opts.OnUpdateApply()
		if err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("Update failed: %s"), err.Error())}, true)
			s.SetStatus("Update failed")
			s.toast(s.trUI("Update failed"), s.theme.Danger)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
		s.SetUpdateHint("", "")
		s.SetStatus("Update prepared")
	}
}

func (s *Shell) startShare() {
	s.startShareAsync(nil)
}

// StartShareSync starts (or reuses) a mobile share from a non-UI caller such
// as the start_share tool, returning the invite after the UI has processed it.
func (s *Shell) StartShareSync() (ShareInvite, error) {
	type result struct {
		invite ShareInvite
		err    error
	}
	ch := make(chan result, 1)
	s.ui(func() {
		s.startShareAsync(func(invite ShareInvite, err error) {
			ch <- result{invite: invite, err: err}
		})
	})
	select {
	case r := <-ch:
		return r.invite, r.err
	case <-time.After(45 * time.Second):
		return ShareInvite{}, fmt.Errorf("share start timed out")
	}
}

// StopShareSync stops the active mobile share from a non-UI caller.
func (s *Shell) StopShareSync() error {
	ch := make(chan error, 1)
	s.ui(func() { ch <- s.stopShare() })
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		return fmt.Errorf("share stop timed out")
	}
}

// ShareActive reports whether a mobile share currently has an invite URL.
func (s *Shell) ShareActive() bool {
	if s == nil || s.opts.OnShareStatus == nil {
		return false
	}
	return strings.TrimSpace(s.opts.OnShareStatus()) != ""
}

func (s *Shell) startShareAsync(cb func(ShareInvite, error)) {
	if s.opts.OnShareStart == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trUI("Sharing is not available in this session.")}, true)
		s.SetStatus("Sharing unavailable")
		if cb != nil {
			cb(ShareInvite{}, fmt.Errorf("sharing unavailable"))
		}
		return
	}
	// S4#40: with a live share the host re-shows the SAME invite instead of
	// replacing the relay session (which dropped a paired phone), so the second
	// /share reads as a refresh, not a new tunnel.
	if s.ShareActive() {
		s.SetStatus("Refreshing share invite")
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Refreshing share invite…")}, true)
	} else {
		s.SetStatus("Starting share tunnel")
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Starting share tunnel…")}, true)
	}
	start := s.opts.OnShareStart
	safego.Go("tui2-share-start", func() {
		invite, err := start()
		s.ui(func() {
			if cb != nil {
				cb(invite, err)
			}
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("Share failed: %s"), err.Error())}, true)
				s.SetStatus("Share failed")
				s.toast(s.trUI("Share failed"), s.theme.Danger)
				s.refreshConnectionPanel(s.sharePanel, nil)
				return
			}
			s.lastShareInvite = invite
			if invite.URL != "" {
				s.appendEntry(&Entry{Kind: EntrySystem, Text: "Share URL: " + invite.URL}, true)
				_ = s.app.CopyText(invite.URL)
			}
			s.SetStatus("Sharing: " + invite.URL)
			s.toast(s.trUI("Share tunnel active"), s.theme.Success)
			if s.sharePanel != nil {
				s.sharePanel.setNote(s.trUI("Share active."))
			}
			s.refreshConnectionPanel(s.sharePanel, nil)
			s.refreshSidebarDashboard()
			if invite.QRCode != "" {
				// The QR dialog is the primary pairing surface. Close the
				// status panel first so the code is unambiguously in front
				// instead of stacked behind the panel the user just used.
				if s.sharePanel != nil && s.sharePanel.dlg != nil {
					s.sharePanel.dlg.Close()
				}
				s.OpenQRDialog(shareQRTitle, invite.URL, invite.QRCode, "Scan with GGCode Mobile")
			}
		})
	})
}

func (s *Shell) stopShare() error {
	if s.opts.OnShareStop == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: s.trUI("Sharing is not available in this session.")}, true)
		s.SetStatus("Sharing unavailable")
		if s.sharePanel != nil {
			s.sharePanel.setNote(s.trUI("Sharing is not available."))
			s.refreshConnectionPanel(s.sharePanel, nil)
		}
		return fmt.Errorf("sharing unavailable")
	}
	if err := s.opts.OnShareStop(); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("Stop share failed: %s"), err.Error())}, true)
		s.SetStatus("Stop share failed")
		return err
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Share tunnel stopped.")}, true)
	s.SetStatus("Sharing stopped")
	s.toast(s.trUI("Share tunnel stopped"), s.theme.Success)
	if s.sharePanel != nil {
		s.sharePanel.setNote(s.trUI("Share stopped."))
	}
	s.refreshConnectionPanel(s.sharePanel, nil)
	s.refreshSidebarDashboard()
	return nil
}

// handleETunnelSlash implements /et [on|off|show|setup|login]. It manages
// the public WebUI tunnel inside the unified WebUI panel; mobile pairing lives
// under /share.
func (s *Shell) handleETunnelSlash(arg string) {
	fields := strings.Fields(arg)
	sub := ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	switch sub {
	case "on", "start":
		s.startETunnel()
	case "off", "stop":
		_ = s.stopETunnel()
	case "setup":
		s.handleETunnelSetup(fields[1:])
	case "login":
		s.startETunnelLogin()
	case "show", "status", "":
		s.OpenETPanel()
	default:
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Usage: /et [on|off|show|setup <subdomain> <token>|login]"}, true)
		s.SetStatus("etunnel usage")
	}
}

func (s *Shell) startETunnel() {
	if s.opts.OnETunnelStart == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel is not available in this session."}, true)
		s.SetStatus("etunnel unavailable")
		if s.webuiPanel != nil {
			s.webuiPanel.setNote("etunnel is not available.")
			s.refreshConnectionPanel(s.webuiPanel, nil)
		}
		return
	}
	s.startETunnelAsync(func(invite ETunnelInvite, err error) {
		if err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel failed: " + err.Error()}, true)
			s.SetStatus("etunnel failed")
			s.toast("etunnel failed", s.theme.Danger)
			s.refreshConnectionPanel(s.webuiPanel, nil)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel active: " + invite.URL}, true)
		s.SetStatus("etunnel: " + invite.URL)
		s.toast("etunnel active", s.theme.Success)
		if s.webuiPanel != nil {
			s.webuiPanel.setNote("etunnel active.")
		}
		s.refreshConnectionPanel(s.webuiPanel, nil)
		s.refreshSidebarDashboard()
		if invite.QRCode != "" {
			// Keep the QR inside the unified WebUI overlay. Esc returns to the
			// panel and a second Esc closes it to the main chat.
			if s.webuiPanel == nil && invite.URL != "" {
				s.OpenETPanel()
			}
			if s.webuiPanel != nil {
				s.showConnectionPanelQR(s.webuiPanel, invite.URL, invite.QRCode, "Scan to open the public WebUI")
			} else {
				s.OpenQRDialog("etunnel QR", invite.URL, invite.QRCode, "Scan to open the public WebUI")
			}
		}
	})
}

func (s *Shell) startETunnelAsync(cb func(ETunnelInvite, error)) {
	if s.opts.OnETunnelStart == nil {
		if cb != nil {
			cb(ETunnelInvite{}, fmt.Errorf("etunnel unavailable"))
		}
		return
	}
	s.SetStatus("Starting etunnel")
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Starting etunnel…"}, true)
	start := s.opts.OnETunnelStart
	safego.Go("tui2-etunnel-start", func() {
		invite, err := start()
		s.ui(func() {
			if err == nil {
				s.lastETInvite = invite
			}
			if cb != nil {
				cb(invite, err)
			}
		})
	})
}

func (s *Shell) stopETunnel() error {
	if s.opts.OnETunnelStop == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel is not available in this session."}, true)
		s.SetStatus("etunnel unavailable")
		if s.webuiPanel != nil {
			s.webuiPanel.setNote("etunnel is not available.")
			s.refreshConnectionPanel(s.webuiPanel, nil)
		}
		return fmt.Errorf("etunnel unavailable")
	}
	if err := s.opts.OnETunnelStop(); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel stop failed: " + err.Error()}, true)
		s.SetStatus("etunnel stop failed")
		return err
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel stopped."}, true)
	s.SetStatus("etunnel stopped")
	s.toast("etunnel stopped", s.theme.Success)
	if s.webuiPanel != nil {
		s.webuiPanel.setNote("etunnel stopped.")
	}
	s.refreshConnectionPanel(s.webuiPanel, nil)
	s.refreshSidebarDashboard()
	return nil
}

func (s *Shell) handleETunnelSetup(args []string) {
	if s.opts.OnETunnelSetup == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel setup is not available in this session."}, true)
		s.SetStatus("etunnel setup unavailable")
		return
	}
	if len(args) < 2 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Usage: /et setup <subdomain> <token>"}, true)
		s.SetStatus("etunnel setup usage")
		return
	}
	// The subdomain is DNS (lower-cased); the token is an opaque credential and
	// travels verbatim, like the connection panel's GUI path.
	if err := s.opts.OnETunnelSetup(strings.ToLower(strings.TrimSpace(args[0])), strings.TrimSpace(args[1])); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel setup failed: " + err.Error()}, true)
		s.SetStatus("etunnel setup failed")
		s.toast("etunnel setup failed", s.theme.Danger)
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel setup saved. Run /et on to start."}, true)
	s.SetStatus("etunnel setup saved")
	s.toast("etunnel setup saved", s.theme.Success)
	s.OpenETPanel()
}

func (s *Shell) startETunnelLogin() {
	if s.opts.OnETunnelLogin == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel login is not available in this session."}, true)
		s.SetStatus("etunnel login unavailable")
		return
	}
	s.OpenETPanel()
	ch, err := s.opts.OnETunnelLogin(func(authURL string) {
		s.ui(func() {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel authorization URL:\n" + authURL}, true)
			s.SetStatus("etunnel: waiting for browser authorization")
			if s.webuiPanel != nil {
				s.webuiPanel.setNote("Open this URL to authorize:\n" + authURL)
			}
			s.refreshConnectionPanel(s.webuiPanel, nil)
		})
	})
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel login failed: " + err.Error()}, true)
		s.SetStatus("etunnel login failed")
		if s.webuiPanel != nil {
			s.webuiPanel.setNote("Login failed: " + err.Error())
			s.refreshConnectionPanel(s.webuiPanel, nil)
		}
		return
	}
	safego.Go("tui2-etunnel-login-wait", func() {
		res, ok := <-ch
		if !ok {
			return
		}
		s.ui(func() {
			if res.Err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel login failed: " + res.Err.Error()}, true)
				s.SetStatus("etunnel login failed")
				if s.webuiPanel != nil {
					s.webuiPanel.setNote("Login failed: " + res.Err.Error())
				}
				s.refreshConnectionPanel(s.webuiPanel, nil)
				return
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel login complete. Run /et on to use the new plan."}, true)
			s.SetStatus("etunnel login complete")
			s.toast("etunnel login complete", s.theme.Success)
			if s.webuiPanel != nil {
				s.webuiPanel.setNote("Login complete. Start the tunnel (s) to use the new plan.")
			}
			s.refreshConnectionPanel(s.webuiPanel, nil)
		})
	})
}

// formatUpdateCheck renders an update check result for /update.
func formatUpdateCheck(current, latest string, hasUpdate bool) string {
	current = strings.TrimSpace(current)
	latest = strings.TrimSpace(latest)
	if latest == "" {
		return "Update check: latest version unavailable (current " + current + ")"
	}
	if !hasUpdate {
		return fmt.Sprintf("ggcode is up to date (%s)", current)
	}
	return fmt.Sprintf("Update available: %s -> %s\nRun /update force or reinstall to upgrade.", current, latest)
}
