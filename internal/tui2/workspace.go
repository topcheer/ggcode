package tui2

import (
	"os"
	"path/filepath"
	"strings"
)

// workspaceLabel renders the active working directory in the space-limited
// sidebar. It shortens the home prefix, appends the current git branch, and
// falls back to the directory basename when the full path would crowd out the
// branch name.
func workspaceLabel(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	display := displayWorkspacePath(dir)
	branch := gitBranchForDir(dir)
	if branch == "" {
		return display
	}
	if len(display)+len(branch)+3 > 26 {
		display = filepath.Base(dir)
	}
	return display + " \u00b7 " + branch
}

// displayWorkspacePath replaces the user's home prefix with ~ so the sidebar
// stays readable without hiding which project is active.
func displayWorkspacePath(dir string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return dir
	}
	if dir == home {
		return "~"
	}
	if strings.HasPrefix(dir, home+string(filepath.Separator)) {
		return "~" + strings.TrimPrefix(dir, home)
	}
	return dir
}

// gitBranchForDir reads the current branch without invoking git, so the shell
// never blocks on a repository hook or a slow filesystem. Linked worktrees use
// a .git file pointing at the real gitdir; both layouts are handled.
func gitBranchForDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	for {
		gitPath := filepath.Join(dir, ".git")
		info, err := os.Stat(gitPath)
		if err == nil {
			if info.IsDir() {
				return readGitBranch(filepath.Join(gitPath, "HEAD"))
			}
			raw, err := os.ReadFile(gitPath)
			if err == nil {
				line := strings.TrimSpace(string(raw))
				if strings.HasPrefix(line, "gitdir:") {
					gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
					if gitDir != "" {
						if !filepath.IsAbs(gitDir) {
							gitDir = filepath.Join(dir, gitDir)
						}
						return readGitBranch(filepath.Join(gitDir, "HEAD"))
					}
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func readGitBranch(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(raw))
	if line == "" {
		return ""
	}
	if ref, ok := strings.CutPrefix(line, "ref: "); ok {
		ref = strings.TrimSpace(ref)
		if branch, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			return branch
		}
		return ref
	}
	if len(line) >= 7 {
		return line[:7]
	}
	return line
}
