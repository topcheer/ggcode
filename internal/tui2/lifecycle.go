package tui2

import (
	"fmt"
	"strings"
)

// handleLifecycleSlash implements share/tunnel/webui/restart/update commands.
// /share is the mobile pairing tunnel; /et is the public WebUI tunnel. They are
// separate surfaces with separate panels and must never alias each other.
func (s *Shell) handleLifecycleSlash(cmd, arg string) {
	arg = strings.TrimSpace(strings.ToLower(arg))
	switch cmd {
	case "/webui":
		if s.opts.OnWebUIURL == nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "WebUI is not available in this session."}, true)
			s.SetStatus("WebUI unavailable")
			return
		}
		url := strings.TrimSpace(s.opts.OnWebUIURL())
		if url == "" {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "WebUI server is not running. Start ggcode without --no-webui (or use /share to start it)."}, true)
			s.SetStatus("WebUI not running")
			return
		}
		if s.app.CopyText(url) {
			s.toast("Copied WebUI URL", s.theme.Success)
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "WebUI: " + url}, true)
		s.SetStatus("WebUI: " + url)
		s.OpenWebUIPanel()
	case "/share", "/tunnel":
		switch arg {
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
		debugMode := arg == "debug"
		msg := "Restarting ggcode..."
		if debugMode {
			msg += " (debug mode enabled)"
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: msg}, true)
		s.SetStatus("Restarting")
		s.opts.OnRestart(debugMode)
	case "/update":
		if arg == "check" {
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
		s.SetStatus("Preparing update")
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Preparing update…"}, true)
		result, err := s.opts.OnUpdateApply()
		if err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Update failed: " + err.Error()}, true)
			s.SetStatus("Update failed")
			s.toast("Update failed", s.theme.Danger)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: result}, true)
		s.SetStatus("Update prepared")
	}
}

func (s *Shell) startShare() {
	s.startShareAsync(nil)
}

func (s *Shell) startShareAsync(cb func(ShareInvite, error)) {
	if s.opts.OnShareStart == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Sharing is not available in this session."}, true)
		s.SetStatus("Sharing unavailable")
		if cb != nil {
			cb(ShareInvite{}, fmt.Errorf("sharing unavailable"))
		}
		return
	}
	s.SetStatus("Starting share tunnel")
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Starting share tunnel…"}, true)
	start := s.opts.OnShareStart
	go func() {
		invite, err := start()
		s.ui(func() {
			if cb != nil {
				cb(invite, err)
			}
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Share failed: " + err.Error()}, true)
				s.SetStatus("Share failed")
				s.toast("Share failed", s.theme.Danger)
				return
			}
			s.lastShareInvite = invite
			if invite.URL != "" {
				s.appendEntry(&Entry{Kind: EntrySystem, Text: "Share URL: " + invite.URL}, true)
				_ = s.app.CopyText(invite.URL)
			}
			s.SetStatus("Sharing: " + invite.URL)
			s.toast("Share tunnel active", s.theme.Success)
			if s.sharePanel != nil {
				s.sharePanel.setNote("Share active.")
			}
			s.refreshSidebarDashboard()
			if invite.QRCode != "" {
				// The QR dialog is the primary pairing surface. Close the
				// status panel first so the code is unambiguously in front
				// instead of stacked behind the panel the user just used.
				if s.sharePanel != nil {
					s.nav.Pop()
				}
				s.OpenQRDialog("Mobile share QR", invite.URL, invite.QRCode, "Scan with GGCode Mobile")
			}
		})
	}()
}

func (s *Shell) stopShare() error {
	if s.opts.OnShareStop == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Sharing is not available in this session."}, true)
		s.SetStatus("Sharing unavailable")
		return fmt.Errorf("sharing unavailable")
	}
	if err := s.opts.OnShareStop(); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Stop share failed: " + err.Error()}, true)
		s.SetStatus("Stop share failed")
		return err
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Share tunnel stopped."}, true)
	s.SetStatus("Sharing stopped")
	s.toast("Share tunnel stopped", s.theme.Success)
	if s.sharePanel != nil {
		s.sharePanel.setNote("Share stopped.")
	}
	s.refreshSidebarDashboard()
	return nil
}

// handleETunnelSlash implements /et [on|off|show|setup|login]. It is strictly
// the public WebUI tunnel; mobile pairing lives under /share.
func (s *Shell) handleETunnelSlash(arg string) {
	fields := strings.Fields(arg)
	sub := ""
	if len(fields) > 0 {
		sub = fields[0]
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
		return
	}
	s.startETunnelAsync(func(invite ETunnelInvite, err error) {
		if err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel failed: " + err.Error()}, true)
			s.SetStatus("etunnel failed")
			s.toast("etunnel failed", s.theme.Danger)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel active: " + invite.URL}, true)
		s.SetStatus("etunnel: " + invite.URL)
		s.toast("etunnel active", s.theme.Success)
		if s.etPanel != nil {
			s.etPanel.setNote("etunnel active.")
		}
		s.refreshSidebarDashboard()
		if invite.QRCode != "" {
			// Keep the QR inside the etunnel overlay. Esc returns to the panel
			// and a second Esc closes it to the main chat.
			if s.etPanel == nil && invite.URL != "" {
				s.OpenETPanel()
			}
			if s.etPanel != nil {
				s.showConnectionPanelQR(s.etPanel, invite.URL, invite.QRCode, "Scan to open the public WebUI")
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
	go func() {
		invite, err := start()
		s.ui(func() {
			if err == nil {
				s.lastETInvite = invite
			}
			if cb != nil {
				cb(invite, err)
			}
		})
	}()
}

func (s *Shell) stopETunnel() error {
	if s.opts.OnETunnelStop == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel is not available in this session."}, true)
		s.SetStatus("etunnel unavailable")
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
	if s.etPanel != nil {
		s.etPanel.setNote("etunnel stopped.")
	}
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
	if err := s.opts.OnETunnelSetup(strings.TrimSpace(args[0]), strings.TrimSpace(args[1])); err != nil {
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
			if s.etPanel != nil {
				s.etPanel.setNote("Open this URL to authorize:\n" + authURL)
			}
		})
	})
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel login failed: " + err.Error()}, true)
		s.SetStatus("etunnel login failed")
		return
	}
	go func() {
		res, ok := <-ch
		if !ok {
			return
		}
		s.ui(func() {
			if res.Err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "etunnel login failed: " + res.Err.Error()}, true)
				s.SetStatus("etunnel login failed")
				if s.etPanel != nil {
					s.etPanel.setNote("Login failed: " + res.Err.Error())
				}
				return
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "etunnel login complete. Run /et on to use the new plan."}, true)
			s.SetStatus("etunnel login complete")
			s.toast("etunnel login complete", s.theme.Success)
			if s.etPanel != nil {
				s.etPanel.setNote("Login complete. Start the tunnel (s) to use the new plan.")
			}
		})
	}()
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
