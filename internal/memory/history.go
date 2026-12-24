package memory

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

const (
	historyDirName = ".history"

	historyTSFormat = "20060102T150405.000000000"
)

func (am *AutoMemory) archiveVersion(safe, path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	hdir := filepath.Join(am.dir, historyDirName)
	if err := os.MkdirAll(hdir, 0755); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format(historyTSFormat)
	dst := filepath.Join(hdir, safe+"."+stamp+".md")

	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(hdir, fmt.Sprintf("%s.%s.%d.md", safe, stamp, os.Getpid()))
	}
	if err := os.Rename(path, dst); err != nil {
		return "", err
	}
	return dst, nil
}

// archiveCopy snapshots the live file into .history and leaves the live file
// in place. save_memory uses it instead of archiveVersion: the rename-based
// archive moved the live file away until the new version was renamed in, so a
// concurrent LoadKey / ReadMemoryAsOf saw ENOENT in that window and reported a
// saved key as absent ("", nil).
func (am *AutoMemory) archiveCopy(safe, path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	hdir := filepath.Join(am.dir, historyDirName)
	if err := os.MkdirAll(hdir, 0755); err != nil {
		return "", err
	}
	stamp := time.Now().UTC().Format(historyTSFormat)
	dst := filepath.Join(hdir, safe+"."+stamp+".md")
	if _, err := os.Stat(dst); err == nil {
		dst = filepath.Join(hdir, fmt.Sprintf("%s.%s.%d.md", safe, stamp, os.Getpid()))
	}
	// Write through a temp file + rename so readers never see a half-written
	// version in .history, then carry the version's own mtime over (rename
	// preserved it; a plain copy would stamp "now", breaking as_of ordering).
	tmp, err := os.CreateTemp(hdir, safe+".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := os.Chmod(tmpName, 0644); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if info, statErr := os.Stat(path); statErr == nil {
		_ = os.Chtimes(dst, info.ModTime(), info.ModTime())
	}
	return dst, nil
}

type MemoryVersion struct {
	ModTime time.Time

	Path string

	Size int64
}

func (am *AutoMemory) historyVersions(safe string) []MemoryVersion {
	entries, err := os.ReadDir(filepath.Join(am.dir, historyDirName))
	if err != nil {
		return nil
	}
	prefix := safe + "."
	suffix := ".md"
	var out []MemoryVersion
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, MemoryVersion{
			ModTime: info.ModTime(),
			Path:    filepath.Join(am.dir, historyDirName, name),
			Size:    info.Size(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModTime.Before(out[j].ModTime) })
	return out
}

// archiveStamp parses the nanosecond archive stamp out of an archived
// version's filename: "<safe>.<stamp>.md", or the same-second collision
// variant "<safe>.<stamp>.<pid>.md". The stamp is written when the NEXT
// version supersedes this one, atomically with the copy into .history, so it
// is the version's end boundary even on filesystems whose mtimes have only
// second granularity. ok is false for names without a parseable stamp.
func archiveStamp(name string) (time.Time, bool) {
	base := strings.TrimSuffix(name, ".md")
	parts := strings.Split(base, ".")
	if len(parts) < 3 {
		return time.Time{}, false
	}
	// Collision variant: a trailing all-digit pid after the stamp.
	if len(parts) >= 4 {
		if _, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
			if ts, err := time.Parse(historyTSFormat, strings.Join(parts[len(parts)-3:len(parts)-1], ".")); err == nil {
				return ts, true
			}
		}
	}
	ts, err := time.Parse(historyTSFormat, strings.Join(parts[len(parts)-2:], "."))
	if err != nil {
		return time.Time{}, false
	}
	return ts, true
}

func (am *AutoMemory) HistoryVersions(key string) []MemoryVersion {
	return am.historyVersions(disambiguateKey(key, sanitizeKey(key)))
}

// tombstoneTimes returns the deletion instants recorded for safe. Stamped
// tombstones ("<safe>.tombstone.<UnixNano>") carry the exact instant in
// their name; the mtime is only a fallback, since on a second-granularity
// filesystem it truncates below the archive stamp written just before it.
func (am *AutoMemory) tombstoneTimes(safe string) []time.Time {
	var times []time.Time
	if matches, gErr := filepath.Glob(filepath.Join(am.dir, historyDirName, safe+".tombstone.*")); gErr == nil {
		for _, m := range matches {
			if ns, pErr := strconv.ParseInt(strings.TrimPrefix(filepath.Base(m), safe+".tombstone."), 10, 64); pErr == nil {
				times = append(times, time.Unix(0, ns))
				continue
			}
			if info, statErr := os.Stat(m); statErr == nil {
				times = append(times, info.ModTime())
			}
		}
	}
	if info, statErr := os.Stat(filepath.Join(am.dir, historyDirName, safe+".tombstone")); statErr == nil {
		times = append(times, info.ModTime())
	}
	return times
}

func (am *AutoMemory) ReadMemoryAsOf(key string, asOf time.Time) (content string, held time.Time, found bool, err error) {
	safe := disambiguateKey(key, sanitizeKey(key))
	path := filepath.Join(am.dir, safe+".md")

	// A version holds from its own write (mtime) until the next version's
	// archive stamp; the live file holds from the newest archive stamp on.
	// Ordering by mtime alone cannot tell a same-second rewrite apart on a
	// second-granularity filesystem, where both versions share an mtime.
	type snap struct {
		modTime      time.Time
		path         string
		live         bool
		supersededAt time.Time
		superseded   bool
	}
	var versions []snap
	var newestSuperseded time.Time
	for _, v := range am.historyVersions(safe) {
		sup, ok := archiveStamp(filepath.Base(v.Path))
		if ok && sup.After(newestSuperseded) {
			newestSuperseded = sup
		}
		versions = append(versions, snap{modTime: v.ModTime, path: v.Path, supersededAt: sup, superseded: ok})
	}
	if info, statErr := os.Stat(path); statErr == nil {
		versions = append(versions, snap{modTime: info.ModTime(), path: path, live: true})
	}

	tombTimes := am.tombstoneTimes(safe)
	if len(versions) == 0 {
		return "", time.Time{}, false, nil
	}
	// A tombstone at or after the newest archive stamp marks a deletion, not
	// a supersede: the live file is then a later recreate that holds from its
	// own write, not from the deletion's stamp.
	liveFrom := newestSuperseded
	for _, t := range tombTimes {
		if !t.Before(newestSuperseded) {
			liveFrom = time.Time{}
			break
		}
	}
	sort.SliceStable(versions, func(i, j int) bool {
		if !versions[i].modTime.Equal(versions[j].modTime) {
			return versions[i].modTime.Before(versions[j].modTime)
		}
		// Equal mtimes: the archived copy sorts before the live file.
		return !versions[i].live && versions[j].live
	})

	holdsAt := func(v snap) bool {
		from := v.modTime
		if v.live && !liveFrom.IsZero() {
			from = liveFrom
		}
		if from.After(asOf) {
			return false
		}
		if !v.live && v.superseded && !asOf.Before(v.supersededAt) {
			return false
		}
		return true
	}

	chosen := -1
	for i, v := range versions {
		if holdsAt(v) {
			chosen = i
		}
	}
	if chosen < 0 {
		debug.Log("memory", "as_of %s predates first version of %q", asOf.Format(time.RFC3339), key)
		return "", time.Time{}, false, nil
	}
	data, readErr := os.ReadFile(versions[chosen].path)
	if readErr != nil {
		return "", time.Time{}, false, readErr
	}

	if versions[chosen].live {
		// The live file exists now, so every recorded deletion predates its
		// write. Its mtime cannot prove that on a second-granularity
		// filesystem: a delete + recreate inside one second leaves the live
		// mtime at floor(T_recreate), below the tombstone's nanosecond
		// filename stamp, which must not read as "written before the
		// deletion" (an as_of after the recreate would then never find it).
		return string(data), versions[chosen].modTime, true, nil
	}
	for _, t := range tombTimes {
		if versions[chosen].modTime.Before(t) && !asOf.Before(t) {
			debug.Log("memory", "as_of %s falls in the deleted gap of %q", asOf.Format(time.RFC3339), key)
			return "", time.Time{}, false, nil
		}
	}
	return string(data), versions[chosen].modTime, true, nil
}
