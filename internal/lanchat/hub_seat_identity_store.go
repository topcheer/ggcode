package lanchat

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// The seat-keyed identity store (owner ruling 2027-01-02: an identity a seat
// persisted with set_identity survives a host restart regardless of the
// session id the seat resumes under, as long as it is the same seat).
//
// Until this store, a seat's identity lived only in its session directory
// (<baseDir>/sessions/<sessionID>/lanchat-*), the files a standalone instance
// of that session reads. The restore then found it only when the seat resumed
// under that same session id, and two paths hand it a different one: a seat
// that switched sessions at runtime (the roster keeps the session it was
// built with, so the restart resumes the old one while the new one holds the
// identity), and a session another holder has at the restart (lockSeatSession
// starts a fresh one, whose directory is empty). Both dropped the seat to its
// derived default (owner reports 2027-01-01 and 2027-01-02).
//
// The store keys an identity by what makes the seat the same seat across
// restarts - its roster name and its workspace - under
// <baseDir>/seat-identities/<sha256(name|workspace)>.json, written atomically.
// Only an explicit set writes it (never a derived default: a seat that never
// set an identity must stay free to follow its row), an explicit clear writes
// a tombstone (ClearSeatIdentity), and the restore reads it first, then the
// legacy session files (an identity set before the store existed, migrated
// into it on the way), then derives the default.

// seatIdentityDir is the store's directory under the lanchat base dir.
const seatIdentityDir = "seat-identities"

// seatIdentityRecord is one seat's persisted identity.
type seatIdentityRecord struct {
	Name         string `json:"name"`
	Workspace    string `json:"workspace"`
	Nick         string `json:"nick"`
	Role         string `json:"role"`
	Team         string `json:"team"`
	TeamExplicit bool   `json:"team_explicit"`
	UpdatedAt    int64  `json:"updated_at"`
	// Cleared marks a tombstone (ClearSeatIdentity): the seat chose its
	// default again, and neither the record nor the legacy session files
	// may bring the old identity back.
	Cleared bool `json:"cleared,omitempty"`
}

// seatStoreRef is where a seat's seat-keyed identity lives: the lanchat base
// dir and the workspace the seat was restored or preloaded with (the second
// half of the key - the same value the restart passes, so the key survives it).
type seatStoreRef struct {
	baseDir, workspace string
}

// seatIdentityStorePath is the record of a seat: "" without a base dir or a
// name. The key is a hash, so no roster name or workspace ever reaches the
// filesystem as a path.
func seatIdentityStorePath(baseDir, key, workspace string) string {
	if baseDir == "" || key == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key + "|" + workspace))
	return filepath.Join(baseDir, seatIdentityDir, hex.EncodeToString(sum[:])+".json")
}

// saveSeatIdentityRecord writes a record atomically (a temp file in the store
// directory, then rename), stamped with the time.
func saveSeatIdentityRecord(baseDir string, rec seatIdentityRecord) error {
	path := seatIdentityStorePath(baseDir, rec.Name, rec.Workspace)
	if path == "" {
		return nil
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create seat identity dir %s: %w", dir, err)
	}
	rec.UpdatedAt = time.Now().UnixMilli()
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "seat-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return nil
}

// loadSeatIdentityRecord reads a seat's record; ok is false without one, and
// for one that cannot be read or parsed (logged - the restore falls through
// to the session files or the default, and the next set replaces it).
func loadSeatIdentityRecord(baseDir, key, workspace string) (seatIdentityRecord, bool) {
	path := seatIdentityStorePath(baseDir, key, workspace)
	if path == "" {
		return seatIdentityRecord{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			debug.Log("lanchat", "seat %s: read identity record %s: %v", key, path, err)
		}
		return seatIdentityRecord{}, false
	}
	var rec seatIdentityRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		debug.Log("lanchat", "seat %s: identity record %s unusable: %v", key, path, err)
		return seatIdentityRecord{}, false
	}
	return rec, true
}

// removeSeatIdentityFiles removes the legacy identity files of a session
// directory - only on an explicit clear (ClearSeatIdentity), the one case a
// persisted identity is replaced for its exact key; a restore that finds
// nothing never touches them.
func removeSeatIdentityFiles(dir string) {
	if dir == "" {
		return
	}
	for _, f := range []string{"lanchat-nick", "lanchat-role", "lanchat-team", "lanchat-team-explicit"} {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !os.IsNotExist(err) {
			debug.Log("lanchat", "seat: remove %s in %s: %v", f, dir, err)
		}
	}
}

// seatIdentityFromRecord validates a stored record the way a session
// directory's files are validated (completeSeatIdentity): the stored nick and
// role win, the stored team when the set chose it (an explicit set marks it so,
// like the session files do), else the seat's workspace default. ok is false
// for an unusable record.
func seatIdentityFromRecord(rec seatIdentityRecord, seatName, workspace, fallbackWorkspace string) (SeatIdentity, bool) {
	if rec.Nick == "" && rec.Role == "" {
		return SeatIdentity{}, false
	}
	team := rec.Team
	if !rec.TeamExplicit {
		if workspace == "" {
			workspace = fallbackWorkspace
		}
		team = DefaultTeamFor(workspace)
	}
	n, r, tm, err := completeSeatIdentity(SeatIdentity{}, seatName, rec.Nick, rec.Role, team)
	if err != nil {
		return SeatIdentity{}, false
	}
	return SeatIdentity{Nick: n, Role: r, Team: tm}, true
}

// normWorkspace is the workspace half of a seat's store key: the one the
// restore was told, else the process workspace (the roster-row fallback
// seatDefaultIdentity applies too), so the set and the restore agree on it.
func normWorkspace(workspace, fallback string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return strings.TrimSpace(fallback)
	}
	return workspace
}
