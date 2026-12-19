package agent

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	diffSummaryMaxFiles = 15

	diffSummaryMinFiles = 2
)

type diffSummaryState struct {
	fired bool
}

func newDiffSummaryState() *diffSummaryState {
	return &diffSummaryState{}
}

func (d *diffSummaryState) reset() {
	d.fired = false
}

func (a *Agent) checkDiffSummaryGate(runStats *RunStats) string {
	if a.diffSummary == nil || a.diffSummary.fired {
		return ""
	}
	a.diffSummary.fired = true

	workingDir := a.WorkingDir()
	if workingDir == "" {
		return ""
	}

	if !codeChangedInRun(runStats) {
		return ""
	}

	// Scope the stat to the files this run edited (RunStats.FilesEdited), the
	// same per-agent scoping the adversarial evaluator applies (#5018): on a
	// shared tree a whole-tree `git diff --stat HEAD` presents other agents'
	// in-flight changes as "your changes". Empty = no per-file tracking: the
	// historical whole-tree stat is kept.
	paths := util.FilterHarnessStatePaths(runStats.FilesEdited)
	stat, err := gitDiffStat(workingDir, paths)
	if err != nil && len(paths) > 0 {
		// A path git will not take as a pathspec must not silence the gate.
		debug.Log("diff-summary", "scoped git diff --stat failed: %v (falling back to the whole tree)", err)
		stat, err = gitDiffStat(workingDir, nil)
		paths = nil
	}
	if err != nil {
		debug.Log("diff-summary", "git diff --stat failed: %v", err)
		return ""
	}

	lines := strings.Split(strings.TrimSpace(stat), "\n")
	var fileLines []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		if strings.Contains(line, "files changed") || strings.Contains(line, "file changed") {
			continue
		}
		fileLines = append(fileLines, line)
	}

	// Drop harness state and git-ignored paths BEFORE the min-files check:
	// they are not the agent's task changes, and listing them only adds noise.
	fileLines = filterDiffSummaryNoise(workingDir, fileLines)

	if len(fileLines) < diffSummaryMinFiles {
		return ""
	}

	shown := fileLines
	suffix := ""
	if len(shown) > diffSummaryMaxFiles {
		shown = shown[:diffSummaryMaxFiles]
		suffix = fmt.Sprintf("\n  ... and %d more", len(fileLines)-diffSummaryMaxFiles)
	}

	scopeNote := "git diff --stat"
	if len(paths) > 0 {
		scopeNote = "git diff --stat of the files edited this run"
	}
	var sb strings.Builder
	sb.WriteString("[Self-review: you are about to finish. Here is a summary of your changes (" + scopeNote + "; .ggcode/ and git-ignored paths excluded). ")
	sb.WriteString("Review this list, verify each change is intentional, complete, and matches the user's request.]\n")
	for _, line := range shown {

		line = shortenPathForDisplay(workingDir, line)
		sb.WriteString("  ")
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if suffix != "" {
		sb.WriteString(suffix)
		sb.WriteByte('\n')
	}

	debug.Log("diff-summary", "injected self-review summary: %d files", len(fileLines))
	return strings.TrimRight(sb.String(), "\n")
}

func isHarnessStatePath(path string) bool {
	return util.IsHarnessStatePath(path)
}

// filterDiffSummaryNoise drops diff-stat lines whose path is harness state
// or matches a .gitignore rule. git diff lists TRACKED files, which gitignore
// does not cover, so a previously committed .ggcode/ or build/ file would
// otherwise show up as "your change" on every turn.
func filterDiffSummaryNoise(workingDir string, lines []string) []string {
	kept := make([]string, 0, len(lines))
	var candidates []string
	for _, line := range lines {
		if isHarnessStateStatLine(line) {
			continue
		}
		kept = append(kept, line)
		candidates = append(candidates, diffStatPath(line))
	}
	ignored := gitIgnoredPaths(workingDir, candidates)
	if len(ignored) == 0 {
		return kept
	}
	out := kept[:0]
	for _, line := range kept {
		if ignored[diffStatPath(line)] {
			continue
		}
		out = append(out, line)
	}
	return out
}

// diffStatPath is the path of a `git diff --stat` line: what stands before the
// last " | ", with git's quoting undone. A rename reads "old => new".
func diffStatPath(line string) string {
	path := strings.TrimSpace(line)
	if i := strings.LastIndex(line, " | "); i >= 0 {
		path = strings.TrimSpace(line[:i])
	}
	return util.UnquoteGitPath(path)
}

// isHarnessStateStatLine reports whether a diff-stat line is about the harness
// directory, whichever side of a rename it is on: "old => new" and
// "{old => new}/rest" both read as paths once the notation is cut apart.
func isHarnessStateStatLine(line string) bool {
	path := strings.NewReplacer(" => ", "/", "{", "/", "}", "/").Replace(diffStatPath(line))
	return isHarnessStatePath(path)
}

// gitIgnoredPaths returns the subset of paths matched by any .gitignore rule
// (--no-index: applies to tracked files too). Best effort: on any git error
// nothing is filtered.
func gitIgnoredPaths(workingDir string, paths []string) map[string]bool {
	if len(paths) == 0 {
		return nil
	}
	cmd := gitCommand(workingDir, "check-ignore", "--no-index", "--stdin")
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\n") + "\n")
	out, err := runGitCommandWithTimeout(cmd, gitDiffTimeout)
	if err != nil {
		// exit status 1 = no path ignored; anything else is not worth failing on
		return nil
	}
	ignored := make(map[string]bool)
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			ignored[l] = true
		}
	}
	return ignored
}

// gitDiffStat returns `git diff --stat` for the working tree plus one line per
// untracked file. paths scopes both to the given files (see
// collectAdversarialDiff, #5018); empty keeps the whole tree.
func gitDiffStat(workingDir string, paths []string) (string, error) {
	// The harness directory is left out in git already. git diff would list it
	// otherwise however it prints a path - quoted, cut to ".../tail.go" when
	// long, "old => new" for a rename - and the line filter can only catch
	// what still reads as a .ggcode path.
	exclude := util.HarnessStateExcludePathspecs()
	// Paths go after the exclude pathspecs, as plain includes: git applies the
	// excludes on top of the included set.
	specs := append(append([]string{}, exclude...), paths...)
	stat := func(args ...string) (string, error) {
		return runGitCommandWithTimeout(
			gitCommand(workingDir, append(append(args, "--"), specs...)...),
			gitDiffTimeout,
		)
	}
	output, err := stat("diff", "--stat", "HEAD")
	if err != nil {
		if output, err = stat("diff", "--stat"); err != nil {
			return "", err
		}
	}

	st, err := stat("status", "--porcelain")
	if err != nil {
		return output, nil
	}
	for _, line := range strings.Split(st, "\n") {
		if !strings.HasPrefix(line, "??") || util.IsHarnessStatePorcelainLine(line) {
			continue
		}
		if len(paths) > 0 && !untrackedLineInPaths(workingDir, line, paths) {
			continue // another agent's untracked leftovers are not this run's output
		}
		path := util.UnquoteGitPath(strings.TrimSpace(line[2:]))
		output += "\n" + path + " | 0 +"
	}
	return output, nil
}

func shortenPathForDisplay(workingDir, line string) string {

	parts := strings.SplitN(line, "|", 2)
	if len(parts) < 2 {
		return line
	}
	filePath := strings.TrimSpace(parts[0])
	if abs, err := filepath.Abs(filepath.Join(workingDir, filePath)); err == nil {

		if strings.HasPrefix(filePath, workingDir) {
			rel, err := filepath.Rel(workingDir, abs)
			if err == nil {
				return rel + " |" + parts[1]
			}
		}
	}
	return line
}

func gitCommand(workingDir string, args ...string) *exec.Cmd {
	return exec.Command("git", append([]string{"-C", workingDir}, args...)...)
}
