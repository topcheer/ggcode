package tui2

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

// draftDebounce is how long to wait after the last keystroke before writing the
// unsent composer draft to disk. Keeping the write off the key path avoids
// blocking the UI while still preserving a draft quickly enough for a crash.
const draftDebounce = 300 * time.Millisecond

const (
	draftDirPerm  = 0o700
	draftFilePerm = 0o600
)

// DefaultDraftsDir returns the per-user directory used for unsent composer
// drafts. An empty result means drafts are unavailable (no home directory).
func DefaultDraftsDir() string {
	home := util.HomeDir()
	if strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".ggcode", "drafts")
}

// draftsEnabled reports whether a draft directory was configured.
func (s *Shell) draftsEnabled() bool {
	return s != nil && strings.TrimSpace(s.draftsDir) != ""
}

// draftPathForSession maps a session ID to a stable, filesystem-safe draft
// path. Hashing keeps arbitrary session IDs (including paths or long titles)
// from escaping the drafts directory.
func (s *Shell) draftPathForSession(sessionID string) (string, error) {
	if !s.draftsEnabled() {
		return "", errors.New("draft persistence is disabled")
	}
	if strings.TrimSpace(sessionID) == "" {
		return "", errors.New("session id is empty")
	}
	sum := sha1.Sum([]byte(sessionID))
	return filepath.Join(s.draftsDir, hex.EncodeToString(sum[:])+".txt"), nil
}

// saveSessionDraft writes the draft for sessionID. An empty/whitespace-only
// draft removes the file instead of leaving a stub behind.
func (s *Shell) saveSessionDraft(sessionID, text string) error {
	path, err := s.draftPathForSession(sessionID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(text) == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), draftDirPerm); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), draftFilePerm)
}

// loadSessionDraft returns the saved draft for sessionID, or "" when none
// exists. Read errors are treated as "no draft" so a broken or unreadable file
// never prevents the shell from starting.
func (s *Shell) loadSessionDraft(sessionID string) string {
	path, err := s.draftPathForSession(sessionID)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// scheduleDraftSave records the latest composer text for the active session and
// debounces the disk write. Call this from the UI goroutine on every composer
// change; the actual write happens on the timer goroutine.
func (s *Shell) scheduleDraftSave(text string) {
	if s == nil || !s.draftsEnabled() {
		return
	}
	id := s.activeSess
	if id == "" {
		return
	}
	s.draftMu.Lock()
	s.draftText = text
	s.draftSession = id
	s.draftPending = true
	if s.draftTimer != nil {
		s.draftTimer.Stop()
		s.draftTimer = nil
	}
	s.draftTimer = time.AfterFunc(draftDebounce, s.flushPendingDraft)
	s.draftMu.Unlock()
}

// flushPendingDraft writes any pending draft immediately. It is safe to call
// from the UI goroutine (session switch, submit, shutdown) and from the
// debounce timer.
func (s *Shell) flushPendingDraft() {
	if s == nil {
		return
	}
	s.draftMu.Lock()
	if s.draftTimer != nil {
		s.draftTimer.Stop()
		s.draftTimer = nil
	}
	if !s.draftPending {
		s.draftMu.Unlock()
		return
	}
	text, id := s.draftText, s.draftSession
	s.draftText = ""
	s.draftSession = ""
	s.draftPending = false
	s.draftMu.Unlock()
	if id == "" {
		return
	}
	_ = s.saveSessionDraft(id, text)
}

// clearDraftForSession cancels any pending write for sessionID and removes its
// stored draft. Used when a prompt is submitted (the draft is no longer
// unsent).
func (s *Shell) clearDraftForSession(sessionID string) {
	if s == nil || !s.draftsEnabled() {
		return
	}
	s.draftMu.Lock()
	if s.draftTimer != nil {
		s.draftTimer.Stop()
		s.draftTimer = nil
	}
	if s.draftSession == sessionID {
		s.draftText = ""
		s.draftSession = ""
		s.draftPending = false
	}
	s.draftMu.Unlock()
	if sessionID == "" {
		return
	}
	_ = s.saveSessionDraft(sessionID, "")
}

// restoreDraftForSession puts the saved draft for sessionID into the composer
// and schedules a save so the restored text remains durable. Call this on the
// UI goroutine after switching sessions or during startup.
func (s *Shell) restoreDraftForSession(sessionID string) {
	if s == nil || s.composer == nil || !s.draftsEnabled() {
		return
	}
	draft := s.loadSessionDraft(sessionID)
	s.composer.SetValue(draft)
	s.scheduleDraftSave(draft)
}
