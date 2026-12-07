package agentruntime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var overviewSkipDirs = map[string]bool{
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"out":          true,
	"target":       true,
	"__pycache__":  true,
	"coverage":     true,
	"bin":          true,
}

var overviewSkipFileExts = map[string]bool{
	".exe": true, ".test": true, ".out": true,
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
	".webp": true, ".bmp": true, ".ico": true, ".svg": true,
	".pdf": true, ".zip": true, ".gz": true, ".dmg": true,
	".msi": true, ".pkg": true, ".deb": true, ".rpm": true,
	".mp4": true, ".mov": true, ".pen": true, ".html": true,
}

const (
	overviewMaxDepth   = 2
	overviewMaxEntries = 60
)

func BuildProjectOverview(root string) string {
	if _, err := os.ReadDir(root); err != nil {
		return ""
	}

	trackedFiles, trackedDirs := trackedLayout(root)

	var sb strings.Builder
	remaining := overviewMaxEntries
	truncated := false

	var walk func(dir string, depth int, rel string)
	walk = func(dir string, depth int, rel string) {
		if remaining <= 0 {
			truncated = true
			return
		}
		items, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		names := make([]os.DirEntry, 0, len(items))
		for _, item := range items {
			name := item.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if item.IsDir() && overviewSkipDirs[name] {
				continue
			}
			relPath := name
			if rel != "" {
				relPath = rel + "/" + name
			}
			// In a git work tree the layout lists tracked paths only, so a new
			// untracked file does not rewrite the cached system head. Untracked
			// files are reported by the per-turn repo-state context instead.
			if trackedFiles != nil {
				if item.IsDir() {
					if !trackedDirs[relPath] {
						continue
					}
				} else if !trackedFiles[relPath] {
					continue
				}
			}

			if !item.IsDir() {
				if depth > 0 || overviewSkipFileExts[strings.ToLower(filepath.Ext(name))] {
					continue
				}

				if filepath.Ext(name) == "" {
					if info, err := item.Info(); err == nil && info.Mode()&0o111 != 0 {
						continue
					}
				}
			}
			names = append(names, item)
		}
		sort.Slice(names, func(i, j int) bool {
			if names[i].IsDir() != names[j].IsDir() {

				if depth == 0 {
					return !names[i].IsDir()
				}
				return names[i].IsDir()
			}
			return names[i].Name() < names[j].Name()
		})
		for _, item := range names {
			if remaining <= 0 {
				truncated = true
				return
			}
			name := item.Name()
			relPath := name
			if rel != "" {
				relPath = rel + "/" + name
			}
			if item.IsDir() {
				name += "/"
			}
			sb.WriteString(strings.Repeat("  ", depth) + name + "\n")
			remaining--
			if item.IsDir() && depth+1 < overviewMaxDepth {
				walk(filepath.Join(dir, item.Name()), depth+1, relPath)
			}
		}
	}
	walk(root, 0, "")

	out := strings.TrimRight(sb.String(), "\n")
	if out == "" {
		return ""
	}
	if truncated {
		out += "\n... (truncated; use glob/list_directory to explore deeper)"
	}
	return out
}

// overviewTrackedTimeout bounds the git ls-files call behind the layout.
const overviewTrackedTimeout = 2 * time.Second

// trackedLayout reports which paths of a git work tree are tracked. It
// returns nil maps when root is not a git work tree, git fails, or nothing is
// tracked yet (a fresh repository): the layout then falls back to the disk
// listing, so a brand-new project still gets an overview.
func trackedLayout(root string) (files, dirs map[string]bool) {
	ctx, cancel := context.WithTimeout(context.Background(), overviewTrackedTimeout)
	defer cancel()
	// -z emits raw names, so no path is ever quoted or escaped.
	out, err := exec.CommandContext(ctx, "git", "-C", root, "ls-files", "-z", "--cached").Output()
	if err != nil || len(out) == 0 {
		return nil, nil
	}
	files, dirs = map[string]bool{}, map[string]bool{}
	for _, p := range strings.Split(string(out), "\x00") {
		p = strings.TrimPrefix(filepath.ToSlash(p), "./")
		if p == "" {
			continue
		}
		files[p] = true
		for d := path.Dir(p); d != "." && d != "/" && d != ""; d = path.Dir(d) {
			dirs[d] = true
		}
	}
	return files, dirs
}

func projectOverviewSection(workingDir string) string {
	if strings.TrimSpace(workingDir) == "" {
		return ""
	}
	overview := BuildProjectOverview(workingDir)
	if overview == "" {
		return ""
	}
	return fmt.Sprintf("\n\n## Project layout\nWorkspace directory structure (depth-limited, noise directories omitted, files shown at root only). Use glob, search_files, or list_directory to explore deeper.\n```\n%s\n```", overview)
}
