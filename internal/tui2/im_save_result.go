package tui2

import (
	"fmt"
	"strings"
)

// IMSaveResult is what the host hands back from an IM form save (or the Nostr
// keygen) besides the error: a notice to show and an optional QR to open in
// the QR dialog. Notice is the English template (a zh catalog key) and
// NoticeArgs its verbs, so the shell renders it in the active language. The
// Nostr keygen's notice carries the one-time nsec, which is why it goes to a
// dialog subtitle and a toast and never to the transcript (qr_dialog.go)
// (tui2-retirement S4#9).
type IMSaveResult struct {
	Notice     string
	NoticeArgs []any
	QR         *IMQRSource
}

// notice renders the result's notice in the active language.
func (r IMSaveResult) notice(s *Shell) string {
	if r.Notice == "" {
		return ""
	}
	if len(r.NoticeArgs) == 0 {
		return s.trUI(r.Notice)
	}
	return fmt.Sprintf(s.trUI(r.Notice), r.NoticeArgs...)
}

// showIMSaveResult opens the QR a save produced - the Nostr keygen's npub, as
// "nostr:<npub>" - in the QR dialog with the notice as its status line, and
// toasts the notice. The title is the legacy "Nostr — Public Key" for nostr,
// the kind's title for anything else.
func (s *Shell) showIMSaveResult(platform string, result IMSaveResult) {
	if result.QR == nil {
		return
	}
	title := s.imQRTitle(*result.QR)
	if strings.EqualFold(strings.TrimSpace(platform), "nostr") {
		title = s.trUI("Nostr — Public Key")
	}
	notice := result.notice(s)
	s.OpenQRDialog(title, result.QR.URI, result.QR.QR, notice)
	if notice != "" {
		s.toast(notice, s.theme.Success)
	}
	s.SetStatus(title)
}

// imAdapterMissingNostrKey reports whether a configured nostr adapter has no
// private_key: the one the "Generate Nostr keys" action is for (S4#9).
func (s *Shell) imAdapterMissingNostrKey(name string) bool {
	if s.opts.IMConfigProvider == nil {
		return false
	}
	for _, cfg := range s.opts.IMConfigProvider() {
		if cfg.Name != name || !strings.EqualFold(strings.TrimSpace(cfg.Platform), "nostr") {
			continue
		}
		return strings.TrimSpace(cfg.Extra["private_key"]) == ""
	}
	return false
}

// imNostrKeygen generates a key for a nostr adapter that has none through the
// host (which persists it and restarts the adapter) and shows the result like
// a save does: npub QR, one-time nsec notice (legacy nostr_panel.go, S4#9).
func (s *Shell) imNostrKeygen(name string) {
	if s.opts.OnIMNostrKeygen == nil {
		s.toast(s.trUI("Nostr key generation is unavailable"), s.theme.Warning)
		return
	}
	if s.running {
		s.toast(s.trUI("Run in progress · IM actions are read-only while running"), s.theme.Warning)
		return
	}
	result, err := s.opts.OnIMNostrKeygen(name)
	s.imInfos = s.imWorkspaceInfos()
	if s.imPanel != nil {
		s.imPanel.refresh(true)
	}
	if err != nil {
		// The host may have persisted the key and only failed to start the
		// adapter: the nsec was generated either way and is shown once - never
		// again (the keygen button disappears once a key exists).
		s.showIMSaveResult("nostr", result)
		s.toast(fmt.Sprintf(s.trUI("Nostr key generation failed: %s"), err.Error()), s.theme.Danger)
		return
	}
	s.showIMSaveResult("nostr", result)
}
