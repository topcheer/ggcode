package peers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

// Room mode is the human's switch (/room in the TUI): the Room host runs
// beside the home agent even when it is the only other agent, and it stays
// until /room close. Without the switch the host exists only while two or
// more agents do (the spawn-driven rule in Close). The switch and the Room's
// name live in meta.json in the Room dir; a missing or malformed file means
// "off, default name".

// MetaFile is the Room's own record next to room.jsonl / agents.json.
const MetaFile = "meta.json"

// MaxRoomName bounds a Room name in runes.
const MaxRoomName = 64

// DefaultRoomName is what a header shows while nobody named the Room and
// the host offers no default.
const DefaultRoomName = "Room"

type roomMeta struct {
	On   bool   `json:"on,omitempty"`
	Name string `json:"name,omitempty"`
	// DissolvedAt is when the human last ran /room close (RFC3339): the
	// restore drops the roster entries created before it.
	DissolvedAt string `json:"dissolved_at,omitempty"`
}

// ValidateRoomName reduces and checks a Room name: surrounding space is
// dropped, inner whitespace runs collapse to one space, control characters
// are refused, and the result must not be empty or longer than MaxRoomName.
func ValidateRoomName(name string) (string, error) {
	var b strings.Builder
	space := false
	n := 0
	for _, c := range name {
		switch {
		case unicode.IsSpace(c):
			space = b.Len() > 0
		case unicode.IsControl(c):
			return "", errors.New("peers: a Room name has no control characters")
		default:
			if space {
				b.WriteByte(' ')
				n++
			}
			space = false
			b.WriteRune(c)
			n++
		}
	}
	out := b.String()
	if out == "" {
		return "", errors.New("peers: a Room name is not empty")
	}
	if n > MaxRoomName {
		return "", fmt.Errorf("peers: a Room name is at most %d characters", MaxRoomName)
	}
	return out, nil
}

// RoomOn reports whether the human switched Room mode on (/room): the Room
// host then stays even with a single worker, until CloseRoom.
func (f *Fleet) RoomOn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.roomOn
}

// RoomActive reports whether the Room host exists right now (Room mode as
// the UI sees it: the Room screen is the landing screen).
func (f *Fleet) RoomActive() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.byName[NameRoom]
	return ok
}

// RoomName is the Room's name: what the human set (SetRoomName), "" while
// it is the default (the host decides what the default shows - the LAN nick).
func (f *Fleet) RoomName() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.roomName
}

// RoomDisplay is what a header shows for the Room: the human's name, else
// def, else DefaultRoomName.
func (f *Fleet) RoomDisplay(def string) string {
	if n := f.RoomName(); n != "" {
		return n
	}
	if def == "" {
		return DefaultRoomName
	}
	return def
}

// SetRoomName names the Room (persisted in meta.json); the name is reduced
// and checked by ValidateRoomName first. An unchanged name is a no-op.
func (f *Fleet) SetRoomName(name string) error {
	name, err := ValidateRoomName(name)
	if err != nil {
		return err
	}
	f.mu.Lock()
	if f.roomName == name {
		f.mu.Unlock()
		return nil
	}
	f.roomName = name
	err = f.persistMetaLocked()
	f.mu.Unlock()
	if err != nil {
		return err
	}
	f.emitRoomMeta(false)
	f.changed()
	return nil
}

// StartRoom switches Room mode on: the Room host comes up beside the home
// agent (even as the only other agent) and stays until CloseRoom. Already
// on with a host: a no-op. A host that cannot be built rolls the switch
// back.
func (f *Fleet) StartRoom() (*Agent, error) {
	f.mu.Lock()
	f.restored = true
	if host, ok := f.byName[NameRoom]; ok && f.roomOn {
		f.mu.Unlock()
		return host, nil
	}
	if f.Build == nil {
		f.mu.Unlock()
		return nil, errors.New("peers: this host cannot build agents")
	}
	f.roomOn = true
	err := f.persistMetaLocked()
	hostWs := f.hostWorkspace
	f.mu.Unlock()
	if err != nil {
		f.clearRoomOn()
		return nil, err
	}
	roomSpec := AgentSpec{Name: NameRoom, Role: RoleRoom, Workspace: hostWs, SpawnedBy: Human, Charter: RoomAgentCharter}
	a, err := f.buildAndSpawn(roomSpec)
	if err != nil {
		f.clearRoomOn()
		return nil, err
	}
	f.notice(f.tr("Room mode is on: room + home (/room close turns it off)"))
	f.emitRoomMeta(false)
	return a, nil
}

func (f *Fleet) buildAndSpawn(spec AgentSpec) (*Agent, error) {
	r, err := f.Build(spec)
	if err != nil {
		return nil, err
	}
	return f.Spawn(spec, r, "")
}

// clearRoomOn rolls the switch back when the host could not come up.
func (f *Fleet) clearRoomOn() {
	f.mu.Lock()
	f.roomOn = false
	_ = f.persistMetaLocked()
	f.mu.Unlock()
}

// CloseRoom switches Room mode off and deletes the Room's persisted state:
// every agent but home leaves (a working one is cancelled - the human
// asked), the log, the board's plans and the claims go, the roster keeps the
// home agent only, and meta.json records when the Room was dissolved (the
// restore drops roster entries older than that). The next start is a plain
// single-agent session.
func (f *Fleet) CloseRoom() error {
	// Ends the pre-restore window (roster.go) and aborts a restore that is
	// still building runtimes: nothing the human just deleted comes back.
	f.mu.Lock()
	f.restored = true
	f.removals++
	f.roomOn, f.roomName = false, ""
	// The dissolve is recorded (meta.json dissolved_at): a roster file that
	// still carries the removed agents - an older build's restore running on
	// past the close, another process writing the same file - brings none of
	// them back at the next start.
	f.dissolvedAt = time.Now()
	var runners []Runner
	var left []string
	// A snapshot: removeLocked shifts f.agents in place, so ranging over the
	// live slice skipped every second agent (owner report 2026-12-30: a
	// 30-agent Room kept 14 after the dissolve).
	leaving := make([]*Agent, 0, len(f.agents))
	for _, a := range f.agents {
		if !a.Home {
			leaving = append(leaving, a)
		}
	}
	for _, a := range leaving {
		if a.runner != nil {
			_ = a.runner.Cancel()
			runners = append(runners, a.runner)
		}
		f.removeLocked(a)
		left = append(left, a.Name)
	}
	err := errors.Join(f.persistLocked(), f.persistMetaLocked())
	if r := f.lan.Load(); r != nil {
		r.reset()
	}
	dir := f.roomDir
	f.claims, f.claimsErr = nil, nil
	f.mu.Unlock()

	if f.room != nil {
		// Every ask that waited on a leaving agent ends with the reason before
		// the log goes (reply.go): home stays and may be the asker.
		for _, name := range left {
			f.room.MemberLeft(name, f.tr("the Room was closed"))
		}
		err = errors.Join(err, f.room.Reset())
	}
	if f.board != nil {
		err = errors.Join(err, f.board.Reset())
	}
	if dir != "" {
		err = errors.Join(err, removeQuietly(filepath.Join(dir, ClaimsFile)))
	}
	for _, r := range runners {
		_ = r.Close()
	}
	if f.OnRetired != nil {
		for _, name := range left {
			f.OnRetired(name)
		}
	}
	// The reset event goes before the closing notice: every client drops
	// the old stream, then the notice arrives as the first room_post of the
	// new log.
	f.emitRoomMeta(true)
	f.notice(f.tr("Room mode is off: the Room, the board and the roster's persisted data are deleted; only home is left"))
	f.changed()
	return err
}

func removeQuietly(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// loadMetaLocked reads meta.json; anything wrong with it is "off, default".
func (f *Fleet) loadMetaLocked() {
	f.roomOn, f.roomName, f.dissolvedAt = false, "", time.Time{}
	if f.roomDir == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(f.roomDir, MetaFile))
	if err != nil {
		return
	}
	var m roomMeta
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	f.roomOn = m.On
	if name, verr := ValidateRoomName(m.Name); verr == nil {
		f.roomName = name
	}
	if at, perr := time.Parse(time.RFC3339Nano, m.DissolvedAt); perr == nil {
		f.dissolvedAt = at
	}
}

// persistMetaLocked writes meta.json atomically; nothing is written when the
// Room is off, unnamed and never dissolved (the file is removed instead).
func (f *Fleet) persistMetaLocked() error {
	if f.roomDir == "" {
		return nil
	}
	path := filepath.Join(f.roomDir, MetaFile)
	if !f.roomOn && f.roomName == "" && f.dissolvedAt.IsZero() {
		return removeQuietly(path)
	}
	m := roomMeta{On: f.roomOn, Name: f.roomName}
	if !f.dissolvedAt.IsZero() {
		m.DissolvedAt = f.dissolvedAt.Format(time.RFC3339Nano)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
