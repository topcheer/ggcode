package lanchat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// The seat identity log: every event that gives a seat of this process its
// LAN identity - a restore from the session directory (the seat's build or
// activation), a preload (the spawn path, before the roster row), a reload
// (a publish that lists the seat again after one that left it out), a
// set_identity, and the stamp a session switch writes (SetSessionID copies
// the process identity into a session directory that holds none - the
// writer that put derived values like `<workspace>_dev` into old sessions'
// directories before Rooms existed) - is appended to
// <lanchat dir>/identity.log, one line each.
// The debug ring is small and rolls within the hour on a loaded host (owner
// report 2027-01-02: a seat came back after a restart as a derived identity
// and the restore lines that would have said why were gone), so the file is
// what forensics read: it names the session directory the identity came
// from and whether that directory held a persisted identity or the seat
// fell back to its default. The file is bounded (rotated to identity.log.1
// at 1 MiB) and never blocks the hub: a failed append is a debug line.

const (
	seatIdentityLogName     = "identity.log"
	seatIdentityLogMaxBytes = 1 << 20
)

// seatIdentityEvent is one line of the log. kind is set / restore / preload
// / reload / stamp; source says where the identity came from - persisted (the
// session directory's files), default (nothing persisted, the row's default),
// pending (the restore waits for the seat to join the roster), none (the seat
// takes no identity: the home agent, the Room host, a name outside the
// roster), process (the stamp copied the process identity in). stamped lists
// the parts a stamp wrote (nick-role-team, hyphen-joined: the log line's
// values are sanitized like every peer field and a comma does not survive).
type seatIdentityEvent struct {
	kind    string
	seat    string
	dir     string
	id      SeatIdentity
	ok      bool
	source  string
	stamped string
	prev    SeatIdentity
}

// line renders the event as one key=value line (no newline in any value).
func (e seatIdentityEvent) line(now time.Time) string {
	return now.Format(time.RFC3339Nano) + " " + e.fields()
}

// fields is the line without its timestamp - what tells two events of the
// same seat apart.
func (e seatIdentityEvent) fields() string {
	clean := func(s string) string {
		return strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(sanitizePeerMeta(s, peerPathMaxRunes))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "kind=%s seat=%s dir=%s nick=%s role=%s team=%s ok=%t source=%s",
		e.kind, clean(e.seat), clean(e.dir),
		clean(e.id.Nick), clean(e.id.Role), clean(e.id.Team), e.ok, e.source)
	if e.kind == "set" {
		fmt.Fprintf(&b, " prev_nick=%s prev_role=%s prev_team=%s", clean(e.prev.Nick), clean(e.prev.Role), clean(e.prev.Team))
	}
	if e.kind == "stamp" {
		fmt.Fprintf(&b, " stamped=%s", clean(e.stamped))
	}
	return b.String()
}

// seatIdentityLogPath is the log file of this hub: the lanchat base dir it
// was built with (archiveDir), never the store - SetSessionID re-points the
// store at the current session directory, and the log must not move with it
// ("" without a base dir).
func (h *Hub) seatIdentityLogPath() string {
	if h == nil {
		return ""
	}
	dir := h.archiveDir
	if dir == "" && h.store != nil {
		dir = h.store.dir
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, seatIdentityLogName)
}

// logSeatIdentity appends one event; called outside h.mu where the caller can
// (the event is copied under the lock) - SetSessionID is the one caller that
// logs under its lock, beside the Save* calls it already makes there. A
// missing directory, a failed write or a rotation that fails is a debug
// line, never an error to the caller.
func (h *Hub) logSeatIdentity(ev seatIdentityEvent) {
	h.logSeatIdentityEvents([]seatIdentityEvent{ev})
}

// logSeatIdentityEvents appends events in order. A reload that reads word
// for word like the last one logged for its seat is dropped: a seat whose
// store holds no identity is re-loaded by every roster publish (every few
// seconds with 35 seats), and the same `source=none` line per publish
// buried the events that matter (owner report 2026-01-02 18:2x: 204 of 268
// lines since a restart were two seats' repeats). The first line still
// lands - it is the record that the seat has no persisted identity - and a
// changed outcome (a set_identity persisted since) lands again.
func (h *Hub) logSeatIdentityEvents(events []seatIdentityEvent) {
	path := h.seatIdentityLogPath()
	if path == "" || len(events) == 0 {
		return
	}
	filtered := make([]seatIdentityEvent, 0, len(events))
	h.identityLogMu.Lock()
	for _, ev := range events {
		if ev.kind == "reload" {
			key := strings.ToLower(ev.seat)
			if sig := ev.fields(); h.seatIdentityLogged[key] == sig {
				continue
			} else if h.seatIdentityLogged != nil {
				h.seatIdentityLogged[key] = sig
			} else {
				h.seatIdentityLogged = map[string]string{key: sig}
			}
		}
		filtered = append(filtered, ev)
	}
	h.identityLogMu.Unlock()
	if len(filtered) == 0 {
		return
	}
	now := time.Now()
	var b strings.Builder
	for _, ev := range filtered {
		b.WriteString(ev.line(now))
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		debug.Log("lanchat", "seat identity log: mkdir %s: %v", filepath.Dir(path), err)
		return
	}
	if fi, err := os.Stat(path); err == nil && fi.Size() >= seatIdentityLogMaxBytes {
		if err := os.Rename(path, path+".1"); err != nil {
			debug.Log("lanchat", "seat identity log: rotate %s: %v", path, err)
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		debug.Log("lanchat", "seat identity log: open %s: %v", path, err)
		return
	}
	defer f.Close()
	if _, err := f.WriteString(b.String()); err != nil {
		debug.Log("lanchat", "seat identity log: append %s: %v", path, err)
	}
}
