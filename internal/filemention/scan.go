package filemention

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// readDirChunkSize is the os.File.ReadDir batch size used by ReadDirBudgeted.
const readDirChunkSize = 128

// ReadDirBudgeted reads at most maxEntries entries from dir using chunked
// os.File.ReadDir, so neither the per-call syscall batches nor the returned
// slice can grow unbounded on huge directories (#5741). The returned entries
// are sorted by name, matching os.ReadDir semantics within the scanned
// prefix. truncated reports whether the directory had more entries than the
// cap.
func ReadDirBudgeted(dir string, maxEntries int) (entries []os.DirEntry, truncated bool, err error) {
	if maxEntries <= 0 {
		return nil, false, nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
loop:
	for len(entries) < maxEntries {
		want := min(maxEntries-len(entries), readDirChunkSize)
		batch, rerr := f.ReadDir(want)
		if len(batch) > 0 {
			entries = append(entries, batch...)
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				if len(entries) == 0 {
					return nil, false, rerr
				}
				return entries, false, rerr
			}
			break loop
		}
		if len(batch) == 0 {
			break loop
		}
	}
	if len(entries) >= maxEntries {
		// The cap was reached; probe one more entry to learn whether the
		// directory is actually exhausted.
		if one, perr := f.ReadDir(1); perr == nil && len(one) > 0 {
			truncated = true
		}
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int {
		return strings.Compare(a.Name(), b.Name())
	})
	return entries, truncated, nil
}

// ReadFileCapped reads at most limit+1 bytes from path. overLimit reports
// whether the file contains more than limit bytes, so a file that grew after
// a size check cannot push an unbounded payload into the prompt (#5741).
func ReadFileCapped(path string, limit int64) (data []byte, overLimit bool, err error) {
	if limit < 0 {
		return nil, true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(buf)) > limit {
		return nil, true, nil
	}
	return buf, false, nil
}

// RecursiveFuzzySearch returns up to maxResults workspace-relative paths whose
// base name fuzzy-matches query, walking at most maxDepth levels below root.
func RecursiveFuzzySearch(root, query string, maxDepth, maxResults int) []string {
	// Budget guards: this runs synchronously inside the UI event loop
	// (updateAutoComplete), so an unbounded WalkDir over a huge tree (e.g. the
	// user's home directory) freezes the whole TUI including Ctrl-C handling.
	// Cap both wall time and visited entries.
	return RecursiveFuzzySearchBudgeted(root, query, maxDepth, maxResults, 200*time.Millisecond, 20000)
}

// RecursiveFuzzySearchBudgeted is RecursiveFuzzySearch with explicit wall-time
// and visited-entry budgets. It is the seam that keeps picker search bounded
// on large trees; prefer it in tests and in callers that already know their
// own budget.
func RecursiveFuzzySearchBudgeted(root, query string, maxDepth, maxResults int, budget time.Duration, maxVisits int) []string {
	query = strings.ToLower(query)
	var results []string
	count := 0

	deadline := time.Now().Add(budget)
	visits := 0

	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		visits++
		if err != nil || count >= maxResults || visits > maxVisits || time.Now().After(deadline) {
			return filepath.SkipAll
		}

		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}

		base := d.Name()
		if d.IsDir() {
			if base == ".git" || base == "node_modules" || base == "vendor" ||
				base == ".ggcode" || base == "dist" || base == "build" ||
				base == "target" || base == ".next" || base == "__pycache__" {
				return filepath.SkipDir
			}

			depth := strings.Count(rel, string(filepath.Separator))
			if depth >= maxDepth {
				return filepath.SkipDir
			}
			return nil
		}

		if fuzzySubsequenceMatch(strings.ToLower(base), query) {
			results = append(results, rel)
			count++
		}
		return nil
	})

	return results
}

func fuzzySubsequenceMatch(s, query string) bool {
	if query == "" {
		return true
	}
	si, qi := 0, 0
	for si < len(s) && qi < len(query) {
		if s[si] == query[qi] {
			qi++
		}
		si++
	}
	return qi == len(query)
}
