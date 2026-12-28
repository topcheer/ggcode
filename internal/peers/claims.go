package peers

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

// Claim TTL bounds (peer-agents design 3.6): a claim lasts DefaultClaimTTL
// unless the caller asks for another duration, never longer than MaxClaimTTL
// (a longer request is clamped, a non-positive one means the default).
const (
	DefaultClaimTTL = 30 * time.Minute
	MaxClaimTTL     = 4 * time.Hour
)

// ClaimsFile is the name of the claims store in the Room dir.
const ClaimsFile = "claims.json"

// ErrClaimsRevMismatch is returned to a stale writer: another process wrote
// claims.json since this store loaded it. The store reloaded the file, so the
// next attempt runs against the current claims.
var ErrClaimsRevMismatch = errors.New("claims: rev mismatch, retry")

// Claim is one claim of a snapshot: its holder, the paths it covers (a
// directory covers everything below it), when it expires and whether it was
// live at the time of the snapshot. Paths claimed together with the same
// expiry share one entry.
type Claim struct {
	Holder    string    `json:"holder"`
	Paths     []string  `json:"paths"`
	ExpiresAt time.Time `json:"expires_at"`
	Live      bool      `json:"live"`
}

// ClaimsSnapshot is a copy of the claims as the store last saw them, with the
// revision of claims.json they belong to. Expired claims stay listed (live =
// false) until the next write prunes them.
type ClaimsSnapshot struct {
	Rev    int     `json:"rev"`
	Claims []Claim `json:"claims"`
}

// claimRec is one persisted record of claims.json: the holder's claim on one
// absolute, clean path until ExpiresAt.
type claimRec struct {
	Holder    string    `json:"holder"`
	Path      string    `json:"path"`
	ExpiresAt time.Time `json:"expires_at"`
}

// claimsFile is the persisted shape of claims.json. Rev is the file revision
// every write bumps; a writer whose in-memory rev no longer matches it has
// gone stale and must reload (compare-and-swap).
type claimsFile struct {
	Rev    int        `json:"rev"`
	Claims []claimRec `json:"claims"`
}

// Claims is the file-claim store of a Room (claims.json under the Room dir):
// the advisory locks of the agents that work in the same directory. A live
// claim of another holder makes Claim fail; the edit tools only warn on it.
// Every write re-reads the file and refuses on a revision it did not see
// (ErrClaimsRevMismatch), so two agents - also across processes - never
// silently overwrite each other's claims.
type Claims struct {
	mu   sync.Mutex
	path string
	rev  int
	recs []claimRec
	now  func() time.Time
}

// OpenClaims opens the claims store of roomDir. The file is created on the
// first write; a malformed file is an error.
func OpenClaims(roomDir string) (*Claims, error) {
	c := &Claims{path: filepath.Join(roomDir, ClaimsFile), now: time.Now}
	if err := c.reload(); err != nil {
		return nil, err
	}
	return c, nil
}

// Claim records that agent works on paths for ttl (default 30m, at most 4h).
// It is all-or-nothing: a live claim of another holder on any of the paths -
// or on a directory above it, or below it - fails the whole call with an
// error naming that holder. Claiming again as the holder extends the claim
// (never shortens it). Returns the snapshot after the claim.
func (c *Claims) Claim(agent string, paths []string, ttl time.Duration) (ClaimsSnapshot, error) {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return ClaimsSnapshot{}, errors.New("claims: claim needs an agent")
	}
	abs, err := NormalizeClaimPaths(paths)
	if err != nil {
		return ClaimsSnapshot{}, err
	}
	ttl = boundClaimTTL(ttl)
	return c.update(func(now time.Time, recs []claimRec) ([]claimRec, error) {
		for _, p := range abs {
			for _, r := range recs {
				if r.Holder != agent && r.ExpiresAt.After(now) && overlaps(r.Path, p) {
					return nil, fmt.Errorf("claims: %s claimed by %s until %s", p, r.Holder, FormatClaimExpiry(r.ExpiresAt))
				}
			}
		}
		for _, p := range abs {
			exp := now.Add(ttl)
			found := false
			for i := range recs {
				if recs[i].Holder == agent && recs[i].Path == p {
					if exp.After(recs[i].ExpiresAt) {
						recs[i].ExpiresAt = exp
					}
					found = true
					break
				}
			}
			if !found {
				recs = append(recs, claimRec{Holder: agent, Path: p, ExpiresAt: exp})
			}
		}
		sortClaimRecs(recs)
		return recs, nil
	})
}

// Release drops the agent's claims on paths - every claim of the agent that
// overlaps one of them, so releasing a directory also frees what it covers
// and releasing a file frees the directory claim that covered it. Claims of
// other holders are untouched; nothing matching is not an error.
func (c *Claims) Release(agent string, paths []string) error {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return errors.New("claims: release needs an agent")
	}
	abs, err := NormalizeClaimPaths(paths)
	if err != nil {
		return err
	}
	_, err = c.update(func(_ time.Time, recs []claimRec) ([]claimRec, error) {
		return dropClaimRecs(recs, func(r claimRec) bool {
			if r.Holder != agent {
				return false
			}
			for _, p := range abs {
				if overlaps(r.Path, p) {
					return true
				}
			}
			return false
		}), nil
	})
	return err
}

// ReleaseAll drops every claim of the agent (the fleet calls it when the
// agent closes). A stale view is retried once: nobody is left to retry it.
func (c *Claims) ReleaseAll(agent string) error {
	agent = strings.TrimSpace(agent)
	if agent == "" {
		return errors.New("claims: release needs an agent")
	}
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		_, err = c.update(func(_ time.Time, recs []claimRec) ([]claimRec, error) {
			return dropClaimRecs(recs, func(r claimRec) bool { return r.Holder == agent }), nil
		})
		if !errors.Is(err, ErrClaimsRevMismatch) {
			break
		}
	}
	return err
}

// Holder returns the agent whose claim covers path and whether that claim is
// live. A relative path resolves against the working directory. An expired
// claim (not pruned yet) names its holder with live = false; no claim at all
// returns ("", false). In-memory only: no file IO.
func (c *Claims) Holder(path string) (string, bool) {
	p := NormalizeClaimPath(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	var expired string
	for _, r := range c.recs {
		if !Covers(r.Path, p) {
			continue
		}
		if r.ExpiresAt.After(now) {
			return r.Holder, true
		}
		if expired == "" {
			expired = r.Holder
		}
	}
	return expired, false
}

// Snapshot returns the claims as the store last saw them. In-memory only: no
// file IO (a write reloads the file first).
func (c *Claims) Snapshot() ClaimsSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked(c.now())
}

// snapshotLocked groups the records by holder and expiry; the caller holds c.mu.
func (c *Claims) snapshotLocked(now time.Time) ClaimsSnapshot {
	snap := ClaimsSnapshot{Rev: c.rev, Claims: []Claim{}}
	for i := range c.recs {
		r := &c.recs[i]
		last := len(snap.Claims) - 1
		if last >= 0 && snap.Claims[last].Holder == r.Holder && snap.Claims[last].ExpiresAt.Equal(r.ExpiresAt) {
			snap.Claims[last].Paths = append(snap.Claims[last].Paths, r.Path)
			continue
		}
		snap.Claims = append(snap.Claims, Claim{Holder: r.Holder, Paths: []string{r.Path}, ExpiresAt: r.ExpiresAt, Live: r.ExpiresAt.After(now)})
	}
	return snap
}

// update runs fn on the current records under the lock, with the file checked
// first (compare-and-swap on rev), expired records pruned, and the result
// persisted when it differs from what the file holds.
func (c *Claims) update(fn func(now time.Time, recs []claimRec) ([]claimRec, error)) (ClaimsSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.checkRevLocked(); err != nil {
		return ClaimsSnapshot{}, err
	}
	now := c.now()
	next := pruneExpired(c.recs, now)
	next, err := fn(now, next)
	if err != nil {
		return ClaimsSnapshot{}, err
	}
	if !sameClaimRecs(c.recs, next) {
		beforeRev, beforeRecs := c.rev, c.recs
		c.recs, c.rev = next, c.rev+1
		if err := c.persistLocked(); err != nil {
			c.rev, c.recs = beforeRev, beforeRecs
			return ClaimsSnapshot{}, err
		}
	}
	return c.snapshotLocked(now), nil
}

// checkRevLocked re-reads claims.json before a write. The file moved on (its
// rev differs from the one this store loaded): the current state is taken
// over and the caller is told to retry on it.
func (c *Claims) checkRevLocked() error {
	fileRev, recs, err := c.readFile()
	if err != nil {
		return err
	}
	if fileRev != c.rev {
		stale := c.rev
		c.rev, c.recs = fileRev, recs
		return fmt.Errorf("%w (had rev %d, file has rev %d)", ErrClaimsRevMismatch, stale, fileRev)
	}
	return nil
}

// reload loads the file into memory; the caller holds c.mu.
func (c *Claims) reload() error {
	rev, recs, err := c.readFile()
	if err != nil {
		return err
	}
	c.rev, c.recs = rev, recs
	return nil
}

// readFile parses claims.json (rev 0 and no records when it does not exist
// yet). The records come back sorted.
func (c *Claims) readFile() (int, []claimRec, error) {
	raw, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("claims: reading %s: %w", c.path, err)
	}
	var f claimsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return 0, nil, fmt.Errorf("claims: parsing %s: %w", c.path, err)
	}
	recs := make([]claimRec, 0, len(f.Claims))
	for _, r := range f.Claims {
		r.Holder, r.Path = strings.TrimSpace(r.Holder), CleanClaimPath(r.Path)
		if r.Holder == "" || r.Path == "" || r.ExpiresAt.IsZero() {
			continue
		}
		recs = append(recs, r)
	}
	sortClaimRecs(recs)
	return f.Rev, recs, nil
}

// persistLocked writes the records with rev+1 atomically; the caller holds c.mu.
func (c *Claims) persistLocked() error {
	raw, err := json.MarshalIndent(claimsFile{Rev: c.rev, Claims: c.recs}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0o700); err != nil {
		return fmt.Errorf("claims: creating %s: %w", filepath.Dir(c.path), err)
	}
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("claims: writing %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return fmt.Errorf("claims: replacing %s: %w", c.path, err)
	}
	return nil
}

// Covers reports whether the claim on claimPath covers path: the path itself
// or everything below it when claimPath is a directory. Both are absolute,
// clean paths.
func Covers(claimPath, path string) bool {
	if path == claimPath {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(claimPath, sep) {
		return strings.HasPrefix(path, claimPath)
	}
	return strings.HasPrefix(path, claimPath+sep)
}

// overlaps reports whether a claim on a and one on b would cover each other's
// path (a directory and anything below it, or the same path).
func overlaps(a, b string) bool { return Covers(a, b) || Covers(b, a) }

// CleanClaimPath trims and cleans path (absolute paths stay absolute).
func CleanClaimPath(path string) string {
	return filepath.Clean(strings.TrimSpace(path))
}

// NormalizeClaimPath is CleanClaimPath for one path, resolved against the
// working directory when it is relative (the edit tools hand over absolute
// paths, so the usual call never asks the OS for anything).
func NormalizeClaimPath(path string) string {
	p := CleanClaimPath(path)
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// NormalizeClaimPaths returns the absolute, clean, deduplicated forms of
// paths (relative ones resolve against the working directory; the claim
// tools resolve theirs first). Blank entries are dropped; an empty list and
// a path that cannot be made absolute are errors.
func NormalizeClaimPaths(paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		p = expandClaimPath(p)
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("claims: resolving %s: %w", p, err)
		}
		abs = filepath.Clean(abs)
		if !seen[abs] {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("claims: at least one path is needed")
	}
	return out, nil
}

// expandClaimPath resolves a leading ~ against the home directory, like the
// edit tools do for their paths.
func expandClaimPath(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~"+string(filepath.Separator)) {
		return path
	}
	// util.HomeDir honours the HOME override (the direct call is linted).
	home := util.HomeDir()
	if home == "" {
		return path
	}
	if path == "~" {
		return home
	}
	return filepath.Join(home, path[2:])
}

// boundClaimTTL maps a non-positive ttl to the default and clamps the rest
// at MaxClaimTTL.
func boundClaimTTL(ttl time.Duration) time.Duration {
	switch {
	case ttl <= 0:
		return DefaultClaimTTL
	case ttl > MaxClaimTTL:
		return MaxClaimTTL
	}
	return ttl
}

// FormatClaimExpiry renders a claim's expiry for error and warning texts.
func FormatClaimExpiry(t time.Time) string { return t.Format(time.RFC3339) }

// pruneExpired returns a copy of recs without the claims expired at now.
func pruneExpired(recs []claimRec, now time.Time) []claimRec {
	out := make([]claimRec, 0, len(recs))
	for _, r := range recs {
		if r.ExpiresAt.After(now) {
			out = append(out, r)
		}
	}
	return out
}

// dropClaimRecs returns a copy of recs without the records drop selects.
func dropClaimRecs(recs []claimRec, drop func(claimRec) bool) []claimRec {
	out := make([]claimRec, 0, len(recs))
	for _, r := range recs {
		if !drop(r) {
			out = append(out, r)
		}
	}
	return out
}

// sortClaimRecs orders the records by holder, expiry and path, so the file
// and the snapshot stay deterministic and records sharing a holder and an
// expiry sit next to each other (snapshotLocked groups them).
func sortClaimRecs(recs []claimRec) {
	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].Holder != recs[j].Holder {
			return recs[i].Holder < recs[j].Holder
		}
		if !recs[i].ExpiresAt.Equal(recs[j].ExpiresAt) {
			return recs[i].ExpiresAt.Before(recs[j].ExpiresAt)
		}
		return recs[i].Path < recs[j].Path
	})
}

func sameClaimRecs(a, b []claimRec) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
