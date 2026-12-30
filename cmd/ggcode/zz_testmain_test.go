package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain gives the package's tests a HOME without the developer's
// ~/.ggcode. Two things used to go wrong with that (homeops, 2026-12-29:
// 4,982 leftover dirs, 64G):
//   - the Go caches default to $HOME, and the web journey runs `go test` as
//     a child process, so every run filled its throwaway HOME with 2.8G of
//     build + module cache. The caches are pinned to where the developer
//     already has them before HOME changes.
//   - `defer os.RemoveAll(home)` never ran past os.Exit. The removal is
//     explicit now.
func TestMain(m *testing.M) {
	// A helper-process child (tests that re-exec the test binary with
	// -test.run=…HelperProcess / …Child / …Subprocess) runs TestMain again and
	// is killed by signal: a home of its own would never be removed (that is
	// where the thousands of empty shells came from). It reuses the parent's
	// home; a child whose env stripped HOME (the pty child sets its own)
	// makes none - `go test -run` itself always runs with a HOME set.
	if h := os.Getenv("HOME"); strings.Contains(filepath.Base(h), "ggcode-cmd-test-home-") || (h == "" && hasTestRunFlag()) {
		os.Exit(m.Run())
	}
	for _, name := range []string{"GOCACHE", "GOMODCACHE"} {
		if os.Getenv(name) != "" {
			continue
		}
		if out, err := exec.Command("go", "env", name).Output(); err == nil {
			if v := strings.TrimSpace(string(out)); v != "" && v != "(none)" {
				os.Setenv(name, v)
			}
		}
	}
	home := ""
	if h, err := os.MkdirTemp("", "ggcode-cmd-test-home-"); err == nil {
		home = h
		os.Setenv("HOME", home)
	}
	code := m.Run()
	if home != "" {
		_ = os.RemoveAll(home)
	}
	os.Exit(code)
}

// hasTestRunFlag reports whether the binary was started with -test.run=.
func hasTestRunFlag() bool {
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "-test.run=") {
			return true
		}
	}
	return false
}
