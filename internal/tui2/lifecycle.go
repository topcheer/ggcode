package tui2

import (
	"fmt"
	"strings"
)

// handleLifecycleSlash implements share/tunnel/webui/restart/update commands.
// The actual runtime services are injected by the host so the shell stays
// testable and never needs to know about webui or exec details.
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
	case "/share", "/tunnel", "/et":
		if arg == "stop" || arg == "off" {
			s.stopShare()
			return
		}
		if arg == "status" {
			s.shareStatus()
			return
		}
		s.startShare()
	case "/unshare":
		s.stopShare()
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
	if s.opts.OnShareStart == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Sharing is not available in this session."}, true)
		s.SetStatus("Sharing unavailable")
		return
	}
	s.SetStatus("Starting share tunnel")
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Starting share tunnel…"}, true)
	start := s.opts.OnShareStart
	go func() {
		invite, err := start()
		s.ui(func() {
			if err != nil {
				s.appendEntry(&Entry{Kind: EntryError, Text: "Share failed: " + err.Error()}, true)
				s.SetStatus("Share failed")
				s.toast("Share failed", s.theme.Danger)
				return
			}
			text := "Share URL: " + invite.URL
			if strings.TrimSpace(invite.QRCode) != "" {
				text += "\n\nScan with GGCode Mobile:\n" + invite.QRCode
			}
			s.appendEntry(&Entry{Kind: EntrySystem, Text: text}, true)
			if invite.URL != "" {
				_ = s.app.CopyText(invite.URL)
			}
			s.SetStatus("Sharing: " + invite.URL)
			s.toast("Share tunnel active", s.theme.Success)
		})
	}()
}

func (s *Shell) stopShare() {
	if s.opts.OnShareStop == nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Sharing is not available in this session."}, true)
		s.SetStatus("Sharing unavailable")
		return
	}
	if err := s.opts.OnShareStop(); err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Stop share failed: " + err.Error()}, true)
		s.SetStatus("Stop share failed")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Share tunnel stopped."}, true)
	s.SetStatus("Sharing stopped")
	s.toast("Share tunnel stopped", s.theme.Success)
}

func (s *Shell) shareStatus() {
	if s.opts.OnShareStatus == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Sharing status is unavailable in this session."}, true)
		return
	}
	status := strings.TrimSpace(s.opts.OnShareStatus())
	if status == "" {
		status = "not active"
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Share status: " + status}, true)
	s.SetStatus("Share status")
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
