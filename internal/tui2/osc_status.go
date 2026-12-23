package tui2

import (
	"encoding/base64"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/topcheer/ggcode/internal/debug"
)

// OSC 7501 program-status records (docs/guide/statusline.md): terminal
// multiplexers surface the agent state from these escape sequences. The
// record shape is `ESC ] 7501 ; state=<s>[:kind=<k>]:app=ggcode[:msg=<base64>] ST`;
// msg is a short human-readable hint, base64-encoded and truncated to
// oscMsgMax runes. Records are only written when stdout is a TTY, so piping
// output to a file stays clean; write errors are logged, never surfaced.
const (
	oscApp            = "ggcode"
	oscStateIdle      = "idle"
	oscStateWorking   = "working"
	oscStateDone      = "done"
	oscStateBlocked   = "blocked"
	oscStateError     = "error"
	oscKindQuestion   = "question"
	oscKindPermission = "permission"

	oscMsgMax = 120
)

// oscStatus emits the OSC 7501 records at the shell's state transitions.
// Disabled (statusline.osc_7501 unset) it is a no-op.
type oscStatus struct {
	enabled bool
	// writes counts the records actually written (tests read it on the UI
	// thread).
	writes int
}

var (
	// oscOut and oscIsTTY are the write seam: production writes to stdout
	// when it is a terminal, so piping output to a file stays clean; tests
	// capture the records and exercise both TTY paths.
	oscOut   io.Writer = os.Stdout
	oscIsTTY           = func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }
)

func newOSCStatus(enabled bool) *oscStatus {
	return &oscStatus{enabled: enabled}
}

// oscRecord renders one record (pure, so tests can assert the exact bytes).
func oscRecord(state, kind, msg string) string {
	var b strings.Builder
	b.WriteString("\x1b]7501;state=")
	b.WriteString(state)
	if state == oscStateBlocked && kind != "" {
		b.WriteString(":kind=")
		b.WriteString(kind)
	}
	b.WriteString(":app=")
	b.WriteString(oscApp)
	if trimmed := strings.TrimSpace(oscTruncateUTF8(msg, oscMsgMax)); trimmed != "" {
		b.WriteString(":msg=")
		b.WriteString(base64.StdEncoding.EncodeToString([]byte(trimmed)))
	}
	b.WriteString("\x1b\\")
	return b.String()
}

// emit writes one record to stdout synchronously and without a lock, by
// design (legacy-identical): every caller is the UI goroutine - the shell's
// state transitions (run start / turn end / approval, question and diff
// dialogs) - so records stay in event order and never interleave. A
// flow-controlled terminal (a stopped multiplexer pane, a full pipe) stalls
// the UI loop until the write drains, exactly as the legacy TUI did. Never
// call emit (or the idle/working/done/failed/blocked helpers) from another
// goroutine: that is what would introduce interleaved records and the race
// on writes (#6215 review).
func (o *oscStatus) emit(state, kind, msg string) {
	if o == nil || !o.enabled || oscIsTTY == nil || !oscIsTTY() {
		return
	}
	if _, err := io.WriteString(oscOut, oscRecord(state, kind, msg)); err != nil {
		debug.Log("tui2", "osc7501: write: %v", err)
	}
	o.writes++
}

func (o *oscStatus) idle()    { o.emit(oscStateIdle, "", "") }
func (o *oscStatus) working() { o.emit(oscStateWorking, "", "") }
func (o *oscStatus) done()    { o.emit(oscStateDone, "", "Run finished") }
func (o *oscStatus) failed()  { o.emit(oscStateError, "", "Run failed") }
func (o *oscStatus) blocked(kind, msg string) {
	o.emit(oscStateBlocked, kind, msg)
}

// outcome is the turn-end record: error for a failed run, idle for a
// cancelled one, done otherwise.
func (o *oscStatus) outcome(failed, canceled bool) {
	switch {
	case failed:
		o.failed()
	case canceled:
		o.idle()
	default:
		o.done()
	}
}

// oscTruncateUTF8 bounds msg to max runes without splitting a rune.
func oscTruncateUTF8(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	count := 0
	for i := range s {
		if count == max {
			return s[:i]
		}
		count++
	}
	return s
}
