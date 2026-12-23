package tui2

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/util"
)

// workspacePathMaxLen is the usable width of the sidebar's workspace line
// (sidebar width minus its padding and a one-cell margin).
const workspacePathMaxLen = sidebarWidth - 4

// displayWorkspacePath replaces the user's home prefix with ~ so the sidebar
// stays readable without hiding which project is active.
func displayWorkspacePath(dir string) string {
	display := dir
	if home := util.HomeDir(); home != "" {
		if dir == home {
			display = "~"
		} else if strings.HasPrefix(dir, home+string(filepath.Separator)) {
			display = "~" + strings.TrimPrefix(dir, home)
		}
	}
	// The sidebar is only sidebarWidth cells wide; a long absolute path would truncate to
	// an unreadable prefix. Keep the project name instead.
	if len(display) > workspacePathMaxLen {
		return "\u2026" + filepath.Base(dir)
	}
	return display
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
