package util

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// homedirLintAllow lists the only files allowed to mention os.UserHomeDir()
// without calling it, keyed by repo-relative slash path. An entry whose file
// no longer contains the text fails the test (stale).
var homedirLintAllow = map[string]string{
	"internal/agent/hardcoded_path_check.go": "message text, not a call",
}

func homedirLintRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("cannot find repo root (no go.mod above the working directory)")
		}
		dir = parent
	}
}

// TestNoDirectOsUserHomeDirOutsideUtil pins the project convention that
// home-directory lookups go through util.HomeDir() - in production code AND in
// test oracles. os.UserHomeDir() ignores $HOME on Windows, so a direct call
// escapes HOME-based test isolation: in production it reads/writes the real
// %USERPROFILE% (the browser-profile GC class), and as a test oracle it
// diverges from code that honours an isolated HOME (#6245's seven Windows-only
// oracle failures). internal/util's own tests are exempt: they exercise
// HomeDir against the real environment variables.
func TestNoDirectOsUserHomeDirOutsideUtil(t *testing.T) {
	root := homedirLintRepoRoot(t)
	seen := map[string]bool{}
	var hits []string
	skipDirs := map[string]bool{"node_modules": true, ".git": true, "dist": true}

	for _, sub := range []string{"internal", "cmd", filepath.Join("desktop", "wailskit")} {
		err := filepath.WalkDir(filepath.Join(root, sub), func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if skipDirs[d.Name()] {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "internal/util/homedir.go" || strings.HasPrefix(rel, "internal/util/") && strings.HasSuffix(rel, "_test.go") {
				return nil // the implementation; the util package's own tests
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "//") {
					continue // full-line comment
				}
				if !strings.Contains(line, "os.UserHomeDir()") {
					continue
				}
				if _, ok := homedirLintAllow[rel]; ok {
					seen[rel] = true
					continue
				}
				hits = append(hits, fmt.Sprintf("%s:%d: os.UserHomeDir() bypasses the HOME override - use util.HomeDir() (project convention) or add a justified allowlist entry", rel, i+1))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for rel := range homedirLintAllow {
		if !seen[rel] {
			t.Errorf("stale allowlist entry: %s no longer mentions os.UserHomeDir()", rel)
		}
	}
	for _, h := range hits {
		t.Error(h)
	}
}
