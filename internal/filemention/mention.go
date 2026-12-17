// Package filemention implements @file mention detection, completion, and
// expansion shared by the legacy Bubble Tea TUI and the opentui shell.
//
// CompleteMention runs synchronously inside the UI event loop on every
// keystroke after an @ mention, so every filesystem scan in this package is
// budgeted (#5741, #5717). ExpandMentions runs off-loop, but still caps
// directory listings and file reads so a single mention cannot flood the
// prompt (or the model context).
package filemention

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
)

// Limits shared by every caller. They are part of the package contract and
// intentionally match the legacy internal/tui implementation.
const (
	// Prefix introduces a file mention.
	Prefix = "@"

	// MaxFileSize is the largest file ExpandMentions inlines, in bytes.
	MaxFileSize = 100 * 1024

	// MaxMentions is the maximum number of mentions resolved per message.
	MaxMentions = 5

	// MaxCompletionScans caps the directory entries scanned per keystroke.
	MaxCompletionScans = 20000

	// MaxCompletions caps the completions returned per keystroke.
	MaxCompletions = 100

	// MaxDirEntries caps the entries listed per mentioned directory.
	MaxDirEntries = 200
)

// Mention is one resolved @mention.
type Mention struct {
	Path  string
	IsDir bool
}

// Candidate is one completion result. Path is the workspace-relative display
// path; directories end with "/". Fuzzy-search results are file paths, so
// their IsDir is always false.
type Candidate struct {
	Path  string
	IsDir bool
}

// FuzzySearcher returns up to maxResults workspace-relative file paths that
// fuzzy-match query. Callers that own a code index supply it as a fallback
// for prefixes that match no directory entry.
type FuzzySearcher func(query string, maxResults int) []string

// FuzzyFileSearcher is the legacy name of FuzzySearcher.
type FuzzyFileSearcher = FuzzySearcher

// DetectMention reports whether the cursor sits inside an @mention and returns
// the typed prefix (the text between "@" and the cursor).
func DetectMention(value string, cursor int) (active bool, prefix string) {
	cursor = clampUTF8Cursor(value, cursor)
	if cursor <= 0 {
		return false, ""
	}

	for i := cursor - 1; i >= 0; i-- {
		if value[i] == '@' {
			if i == 0 || value[i-1] == ' ' || value[i-1] == '\t' || value[i-1] == '\n' {
				return true, value[i+1 : cursor]
			}
			break
		}
		if value[i] == ' ' || value[i] == '\t' || value[i] == '\n' {
			break
		}
	}
	return false, ""
}

func clampUTF8Cursor(value string, cursor int) int {
	if cursor < 0 {
		return 0
	}
	if cursor > len(value) {
		return len(value)
	}
	for cursor < len(value) && value[cursor]&0xC0 == 0x80 {
		cursor++
	}
	return cursor
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// ParseMentions strips @mention tokens from input and resolves them against
// workDir. Tokens that are outside the workspace, unresolvable, or beyond
// MaxMentions are left in the cleaned message untouched.
func ParseMentions(input string, workDir string) (string, []Mention, error) {
	realWorkDir := workDir
	if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
		realWorkDir = resolved
	}
	var mentions []Mention
	cleaned := input

	searchFrom := 0
	for {
		idx := strings.Index(cleaned[searchFrom:], Prefix)
		if idx < 0 {
			break
		}

		abs := searchFrom + idx
		if abs > 0 && !isSpaceByte(cleaned[abs-1]) {
			searchFrom = abs + 1
			continue
		}
		idx += searchFrom

		rest := cleaned[idx+1:]
		end := strings.IndexAny(rest, " \t\n\r")
		if end < 0 {
			end = len(rest)
		}
		token := rest[:end]
		if token == "" {
			searchFrom = idx + 1
			continue
		}

		if len(mentions) >= MaxMentions {
			searchFrom = idx + 1 + len(token)
			continue
		}

		fullPath := filepath.Join(workDir, token)
		absPath, err := filepath.Abs(fullPath)
		if err != nil {
			searchFrom = idx + 1 + len(token)
			continue
		}

		realPath := absPath
		if resolved, rerr := filepath.EvalSymlinks(absPath); rerr == nil {
			realPath = resolved
		} else {
			debug.Log("completion", "@mention path unresolvable (dangling link?): %s", token)
			searchFrom = idx + 1 + len(token)
			continue
		}
		rel, err := filepath.Rel(realWorkDir, realPath)

		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			debug.Log("completion", "@mention path traversal blocked (symlink escape): %s -> %s", token, realPath)
			searchFrom = idx + 1 + len(token)
			continue
		}

		info, err := os.Stat(absPath)
		if err != nil {
			searchFrom = idx + 1 + len(token)
			continue
		}

		removeLen := 1 + len(token)
		if end < len(rest) {
			removeLen++
		}
		cleaned = cleaned[:idx] + cleaned[idx+removeLen:]
		searchFrom = idx

		mentions = append(mentions, Mention{
			Path:  absPath,
			IsDir: info.IsDir(),
		})
	}

	cleaned = strings.TrimSpace(cleaned)
	return cleaned, mentions, nil
}

// ExpandMentions inlines the content of every @mention in input. Files larger
// than MaxFileSize are skipped, directory listings are capped at
// MaxDirEntries, and file reads are bounded so a file that grows after the
// size check cannot push an unbounded payload into the prompt.
func ExpandMentions(input string, workDir string) (string, error) {
	cleaned, mentions, err := ParseMentions(input, workDir)
	if err != nil {
		return input, err
	}

	if len(mentions) == 0 {
		return input, nil
	}

	var expanded strings.Builder
	expanded.WriteString(cleaned)
	expanded.WriteString("\n\n[Referenced files]\n")

	for _, m := range mentions {
		if m.IsDir {
			entries, truncated, err := ReadDirBudgeted(m.Path, MaxDirEntries)
			if err != nil {
				expanded.WriteString(fmt.Sprintf("\n@%s (error reading directory: %v)\n", m.Path, err))
				continue
			}
			relPath, _ := filepath.Rel(workDir, m.Path)
			expanded.WriteString(fmt.Sprintf("\n@%s/ (directory):\n", relPath))
			for _, e := range entries {
				expanded.WriteString(fmt.Sprintf("  %s\n", e.Name()))
			}
			if truncated {
				expanded.WriteString(fmt.Sprintf("  ... listing capped at %d entries\n", MaxDirEntries))
			}
		} else {
			info, err := os.Stat(m.Path)
			if err != nil {
				expanded.WriteString(fmt.Sprintf("\n@%s (error: %v)\n", m.Path, err))
				continue
			}
			if info.Size() > MaxFileSize {
				expanded.WriteString(fmt.Sprintf("\n@%s (skipped: file exceeds %d bytes)\n", m.Path, MaxFileSize))
				continue
			}
			// Bounded read: the Stat above already skips oversized files, but
			// the file can grow between Stat and read, so cap the read itself
			// too (#5741).
			data, overLimit, err := ReadFileCapped(m.Path, MaxFileSize)
			if err != nil {
				expanded.WriteString(fmt.Sprintf("\n@%s (error reading: %v)\n", m.Path, err))
				continue
			}
			if overLimit {
				expanded.WriteString(fmt.Sprintf("\n@%s (skipped: file exceeds %d bytes)\n", m.Path, MaxFileSize))
				continue
			}
			relPath, _ := filepath.Rel(workDir, m.Path)
			expanded.WriteString(fmt.Sprintf("\n@%s:\n%s\n", relPath, string(data)))
		}
	}

	return expanded.String(), nil
}

// CompleteMention returns workspace-relative completion paths for the typed
// mention prefix. Directories end with "/". When the prefix contains no "/"
// and matches no entry in the target directory, fuzzyFallback (if any) runs,
// followed by a budgeted recursive search.
func CompleteMention(prefix string, workDir string, fuzzyFallback FuzzySearcher) []string {
	candidates := CompleteCandidates(prefix, workDir, fuzzyFallback)
	if len(candidates) == 0 {
		return nil
	}
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.Path)
	}
	return out
}

// CompleteCandidates is CompleteMention with structured results, for pickers
// that need to know whether an entry is a directory.
func CompleteCandidates(prefix string, workDir string, fuzzyFallback FuzzySearcher) []Candidate {
	if resolved, err := filepath.EvalSymlinks(workDir); err == nil {
		workDir = resolved
	}
	var dir string
	var partial string

	if prefix == "" {
		dir = workDir
		partial = ""
	} else if strings.HasSuffix(prefix, "/") {
		dir = filepath.Join(workDir, prefix)
		partial = ""
	} else {
		fullPath := filepath.Join(workDir, prefix)
		dir = filepath.Dir(fullPath)
		partial = filepath.Base(fullPath)
	}

	realDir := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		realDir = resolved
	} else {
		return nil
	}
	if rel, err := filepath.Rel(workDir, realDir); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}

	// Budgeted scan (#5741): this runs synchronously inside the UI event loop
	// on every keystroke; os.ReadDir would slurp a huge directory whole.
	// ReadDirBudgeted bounds both the syscalls and the result.
	entries, _, err := ReadDirBudgeted(dir, MaxCompletionScans)
	if err != nil {
		return nil
	}

	var candidates []Candidate
	for _, e := range entries {
		if len(candidates) >= MaxCompletions {
			break
		}
		name := e.Name()
		if partial != "" && !strings.HasPrefix(name, partial) {
			continue
		}
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(partial, ".") {
			continue
		}
		var displayPath string
		if prefix == "" {
			displayPath = name
		} else {
			displayPath = filepath.Join(filepath.Dir(prefix), name)
		}
		if e.IsDir() {
			displayPath += "/"
		}
		candidates = append(candidates, Candidate{Path: displayPath, IsDir: e.IsDir()})
	}

	if len(candidates) == 0 && prefix != "" && !strings.Contains(prefix, "/") {
		if fuzzyFallback != nil {
			for _, r := range fuzzyFallback(prefix, 30) {
				candidates = append(candidates, Candidate{Path: r})
			}
		}

		if len(candidates) == 0 {
			for _, r := range RecursiveFuzzySearch(workDir, prefix, 4, 30) {
				candidates = append(candidates, Candidate{Path: r})
			}
		}
	}

	return candidates
}
