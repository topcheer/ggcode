package tui2

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
)

// Mobile projection of system lines (D4 / U10 multi-surface consistency,
// S4#54). A phone sharing the session used to see the agent stream but none
// of the terminal's system rows: the share URL, "/cron firing", mode changes,
// or the "/model switched" / "Switched to <session>" notices that exist only
// as toasts. The shell hands those lines to a sink the host installs; the
// host turns them into tunnel system_message frames. Nothing here imports
// tunnel - tui2 stays projection-agnostic.

// projectionSecretRe matches a share credential embedded in a URL: the key
// plus everything up to the next whitespace, so the value and any query that
// follows it are cut. share_protocol.go buildShareURL writes auth_ticket= /
// renew_token= / kx_pub= into the share URL (lifecycle.go appends it as the
// "Share URL:" row); the hosted WebUI row carries #token=.
var projectionSecretRe = regexp.MustCompile(`(?:auth_ticket|renew_token|kx_pub|#token)=[^\s]*`)

// RedactProjection removes share credentials from a line before it leaves the
// TUI for a phone. The transcript keeps the real URL - the operator copies
// it from the screen - while a phone only needs to know that a share exists;
// a relay credential must not travel to a second device. Exported for the
// host wiring, which applies the same rule to the sub-agent / teammate
// summaries it projects (D4, S4#43 S4#54).
func RedactProjection(text string) string {
	return projectionSecretRe.ReplaceAllString(text, "<redacted>")
}

// SetSystemRowSink installs the mobile projection sink (D4, S4#54): every
// durable EntrySystem row appended after this call reaches fn with its share
// credentials redacted. Transient notices (appendSystemNotice) are not rows
// and never reach fn. A nil fn clears the sink, leaving a TUI-only session
// untouched.
func (s *Shell) SetSystemRowSink(fn func(text string)) {
	if s == nil {
		return
	}
	s.systemRowMu.Lock()
	s.systemRowSink = fn
	s.systemRowMu.Unlock()
}

// SetConsoleMirror installs the host's local mirror of the same funnel: the
// line arrives unredacted, so it is for surfaces inside this process only
// (the fleet UI's Room stream shows what a Room-issued command made the
// hidden home shell say). A nil fn clears it.
func (s *Shell) SetConsoleMirror(fn func(text string)) {
	if s == nil {
		return
	}
	s.systemRowMu.Lock()
	s.systemRowMirror = fn
	s.systemRowMu.Unlock()
}

// consoleMirror is one additional local-only subscriber. The pointer identity
// is what its remove function uses to delete exactly itself.
type consoleMirror struct {
	fn func(text string)
}

// AddConsoleMirror adds a second local-only mirror beside SetConsoleMirror's
// Room mirror: a seat panel that forwarded a process command to the home shell
// uses it to show home's answer in its own transcript (seat LAN surface audit
// 2026-12-31, G11). It never replaces the Room mirror, and the line stays
// unredacted because it does not leave the process. A repeated key replaces
// that subscriber, so a seat's next command does not stack a second mirror.
// The returned remove is idempotent.
func (s *Shell) AddConsoleMirror(key string, fn func(text string)) (remove func()) {
	if s == nil || fn == nil {
		return func() {}
	}
	if key == "" {
		key = "_default"
	}
	m := &consoleMirror{fn: fn}
	s.systemRowMu.Lock()
	if s.systemRowMirrors == nil {
		s.systemRowMirrors = make(map[string]*consoleMirror)
	}
	s.systemRowMirrors[key] = m
	s.systemRowMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			s.systemRowMu.Lock()
			if s.systemRowMirrors[key] == m {
				delete(s.systemRowMirrors, key)
			}
			s.systemRowMu.Unlock()
		})
	}
}

// consoleMirrors copies the current local mirror set under the lock. The
// callbacks run outside it: a mirror may install or remove another mirror.
func (s *Shell) consoleMirrors() (mirror func(text string), extras []*consoleMirror) {
	s.systemRowMu.Lock()
	mirror = s.systemRowMirror
	extras = make([]*consoleMirror, 0, len(s.systemRowMirrors))
	for _, m := range s.systemRowMirrors {
		extras = append(extras, m)
	}
	s.systemRowMu.Unlock()
	return mirror, extras
}

func runConsoleMirrors(mirror func(text string), extras []*consoleMirror, text string) {
	if mirror != nil {
		mirror(text)
	}
	for _, m := range extras {
		if m != nil && m.fn != nil {
			m.fn(text)
		}
	}
}

// mirrorConsoleRow hands one line to the console mirror only (not to the
// mobile sink): the host's local twin of a row the share must not carry, such
// as an error entry.
func (s *Shell) mirrorConsoleRow(text string) {
	if s == nil || text == "" {
		return
	}
	mirror, extras := s.consoleMirrors()
	runConsoleMirrors(mirror, extras, text)
}

// ProjectSystemLine sends one system line to the mobile projection through the
// same sink and redaction as transcript system rows, but writes no transcript
// row. It is for host notices that exist only as toasts or status text - the
// model picker's "Switched model to", the "Switched to" vendor/profile/
// workspace toasts, the session activation - so the phone learns what the
// terminal user saw without the transcript changing. Call from the UI
// goroutine, beside the toast, with the same translated text.
func (s *Shell) ProjectSystemLine(text string) {
	if s == nil || strings.TrimSpace(text) == "" {
		return
	}
	s.projectSystemRow(text, true)
}

// ProjectSwitchedTo projects the "Switched to <label>" notice the sidebar,
// profile and workspace toasts show, translated the same way (trUI), without
// a transcript row.
func (s *Shell) ProjectSwitchedTo(label string) {
	if s == nil || strings.TrimSpace(label) == "" {
		return
	}
	s.ProjectSystemLine(fmt.Sprintf(s.trUI("Switched to %s"), label))
}

// projectSystemRow is the single funnel: the console mirrors first (the
// host's local Room stream, unredacted), then the redacted line to the
// installed sink. mirror is false for a row that is the panel's own (a
// panelOnly entry). Called on the UI goroutine (appendEntry / toast sites).
func (s *Shell) projectSystemRow(text string, mirror bool) {
	if s == nil || text == "" {
		return
	}
	if mirror {
		m, extras := s.consoleMirrors()
		runConsoleMirrors(m, extras, text)
	}
	s.systemRowMu.Lock()
	sink := s.systemRowSink
	s.systemRowMu.Unlock()
	if sink == nil {
		return
	}
	sink(RedactProjection(text))
}
