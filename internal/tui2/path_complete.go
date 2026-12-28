package tui2

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/go-opentui/core"
)

// pathCycle remembers the directory completion in progress so a second Tab
// cycles through the matches of the same typed word instead of restarting.
type pathCycle struct {
	// word is the word the human typed when the cycle started; matches are
	// its candidates (recomputed from a completed word they would differ).
	word    string
	matches []string
	idx     int
}

// handlePathCompleteKey completes a directory argument on Tab: the word after
// "--workspace " (or "-w ") that starts with "./", "../", "/" or "~" is
// completed against the host workspace - the only match, the common prefix of
// several, or the next candidate when cycling (the candidates are shown in
// the slash bar). It reports whether the key was consumed.
func (s *Shell) handlePathCompleteKey(ev *core.KeyEvent) bool {
	if ev.Key != core.KeyTab || ev.Mods != 0 || s.composer == nil {
		return false
	}
	text := s.composer.Value()
	sp := strings.LastIndexAny(text, " \t")
	if sp < 0 {
		return false
	}
	head, word := text[:sp+1], text[sp+1:]
	if !strings.Contains(head, "--workspace ") && !strings.Contains(head, "-w ") {
		return false
	}
	if !strings.HasPrefix(word, "./") && !strings.HasPrefix(word, "../") &&
		!strings.HasPrefix(word, "/") && !strings.HasPrefix(word, "~") {
		return false
	}
	// Continuing a cycle: the composer still holds the word the cycle started
	// from, or one of its completions.
	var matches []string
	cycling := s.pathCycle.word != "" && len(s.pathCycle.matches) > 0 &&
		(word == s.pathCycle.word || containsString(s.pathCycle.matches, word))
	if cycling {
		matches = s.pathCycle.matches
	} else {
		m, ok := completeWorkspaceDir(s.Workspace(), word)
		if !ok || len(m) == 0 {
			return false
		}
		matches = m
	}
	cycleWord := s.pathCycle.word
	if !cycling {
		cycleWord = word
	}
	var next string
	switch {
	case len(matches) == 1:
		next = matches[0]
		s.pathCycle = pathCycle{}
	case !cycling:
		if common := commonPrefix(matches); len(common) > len(word) {
			next = common
			s.pathCycle = pathCycle{}
		} else {
			s.pathCycle = pathCycle{word: cycleWord, matches: matches, idx: -1}
			cycling = true
		}
	}
	if next == "" && cycling {
		s.pathCycle.idx = (s.pathCycle.idx + 1) % len(matches)
		next = matches[s.pathCycle.idx]
	}
	if next == "" {
		return false
	}
	s.composer.SetValue(head + next)
	s.composer.Node.MarkDirty()
	if s.slashBar != nil {
		if len(matches) > 1 {
			s.slashBar.SetText("▸ " + strings.Join(matches, "  ") + "  (tab cycle)")
			s.slashBar.Node.Visible = true
		} else {
			s.slashBar.Node.Visible = false
		}
		s.slashBar.Node.MarkDirty()
	}
	if s.app != nil {
		s.app.RequestRender()
	}
	return true
}

// completeWorkspaceDir lists the directories that continue word, resolved
// against base (or the home directory for "~", absolute for "/"). Each match
// is the word's directory part plus the entry name plus "/". ok is false when
// the directory part cannot be listed.
func completeWorkspaceDir(base, word string) ([]string, bool) {
	dirPart, prefix := splitPathWord(word)
	abs := dirPart
	switch {
	case strings.HasPrefix(dirPart, "~/"):
		// util.HomeDir honours the HOME override (the direct call is linted).
		if home := util.HomeDir(); home != "" {
			abs = filepath.Join(home, dirPart[2:])
		}
	case strings.HasPrefix(dirPart, "/"):
	case strings.HasPrefix(dirPart, "~"):
		return nil, false
	default:
		abs = filepath.Join(base, dirPart)
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		return nil, false
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		if e.Name() == ".git" {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	matches := make([]string, 0, len(names))
	for _, n := range names {
		matches = append(matches, dirPart+n+"/")
	}
	return matches, true
}

// splitPathWord splits a typed path into its directory part and the partial
// entry name ("../sr" -> "../", "sr"; "../" -> "../", "").
func splitPathWord(word string) (dirPart, prefix string) {
	if i := strings.LastIndexAny(word, "/"); i >= 0 {
		return word[:i+1], word[i+1:]
	}
	return "", word
}

// commonPrefix returns the longest common prefix of matches ("" for none).
func commonPrefix(matches []string) string {
	if len(matches) == 0 {
		return ""
	}
	p := matches[0]
	for _, m := range matches[1:] {
		for !strings.HasPrefix(m, p) && p != "" {
			p = p[:len(p)-1]
		}
	}
	return p
}

func indexOfString(list []string, s string) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return -1
}
