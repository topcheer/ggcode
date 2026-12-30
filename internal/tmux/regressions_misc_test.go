// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tmux

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ---- from zz_issue3107_test.go ----

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return ctx
}

func TestIssue3107_ExtractPaneID(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"clean", "%3\n", "%3"},
		{"warning before id", "warning: server first start probe\n%12\n", "%12"},
		{"anchored: surrounding spaces rejected", "  %7  \n", ""},
		{"only warning", "warning: config diagnostic\n", ""},
		{"numeric-only garbage", "12345\n", ""},
		{"percent-only", "%\n", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		got, err := extractPaneID(c.in)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: expected error, got %q", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error: %v", c.name, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIssue3107_ExtractPaneIDRejectsSuffixNoise(t *testing.T) {
	for _, in := range []string{"%3 extra\n", "id=%3\n", "%3%4\n"} {
		if m, err := extractPaneID(in); err == nil {
			t.Errorf("noise line %q accepted as pane id %q", in, m)
		}
	}
}

func TestIssue3107_OutputSeparatesStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake-tmux")
	script := "#!/bin/sh\n" +
		"echo 'warning: benign server probe' >&2\n" +
		"echo '%42'\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	c := &Client{bin: fake}
	out, err := c.output(testContext(t), "split-window", "-P", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("output: %v", err)
	}
	if out != "%42\n" {
		t.Fatalf("stdout polluted by stderr: %q", out)
	}
}

func TestIssue3107_SplitWindowIDStaysClean(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake-tmux")
	script := "#!/bin/sh\n" +
		"echo 'no server running on /tmp/tmux-501/default, creating' >&2\n" +
		"echo '%17'\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	c := &Client{bin: fake}
	pane, err := c.Split(testContext(t), SplitRequest{Workspace: dir})
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if pane.ID != "%17" {
		t.Fatalf("pane id polluted: %q (pane uncontrollable)", pane.ID)
	}
}

func TestIssue3107_FailureKeepsDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake binary")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake-tmux")
	script := "#!/bin/sh\n" +
		"echo 'stdout detail'\n" +
		"echo 'stderr detail' >&2\n" +
		"exit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	c := &Client{bin: fake}
	_, err := c.output(testContext(t), "kill-pane", "-t", "%9")
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "stdout detail") || !strings.Contains(msg, "stderr detail") {
		t.Fatalf("error lost diagnostics: %q", msg)
	}
}

// ---- from zz_issue4680_test.go ----

func TestIssue4680_ShellCommandSingleQuoted(t *testing.T) {
	t.Setenv("SHELL", "/bin/zsh")
	got := shellCommand(`echo $(date +%s) '$HOME'`)

	want := `/bin/zsh -lc 'echo $(date +%s) '"'"'$HOME'"'"''`
	if got != want {
		t.Fatalf("shellCommand = %q, want %q (#4680)", got, want)
	}

	if strings.Contains(got, `"echo`) {
		t.Fatalf("must not use Go strconv double quoting: %q (#4680)", got)
	}
}

func TestIssue4680_PlainCommandQuoted(t *testing.T) {
	t.Setenv("SHELL", "/bin/bash")
	got := shellCommand("make test")
	if got != `/bin/bash -lc 'make test'` {
		t.Fatalf("plain command rendering = %q (#4680)", got)
	}
}

// ---- from zz_issue4681_test.go ----

func TestIssue4681_CorruptStoreQuarantinedAndRebuilt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tmux-panes.json")
	if err := os.WriteFile(path, []byte("{{{ not json"), 0600); err != nil {
		t.Fatal(err)
	}

	store, err := readPaneStore(path)
	if err != nil {
		t.Fatalf("corrupt store must quarantine+rebuild, got error: %v (#4681)", err)
	}
	if store.Workspaces == nil || len(store.Workspaces) != 0 {
		t.Fatalf("rebuilt store must be empty, got %+v (#4681)", store.Workspaces)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	quarantined := false
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "tmux-panes.json.corrupt-") {
			data, rerr := os.ReadFile(filepath.Join(dir, e.Name()))
			if rerr == nil && strings.Contains(string(data), "not json") {
				quarantined = true
			}
		}
	}
	if !quarantined {
		t.Fatalf("corrupt store must be preserved as .corrupt-* for manual recovery, dir=%v (#4681)", entries)
	}

	if _, err := readPaneStore(path); err != nil {
		t.Fatalf("post-quarantine reads must succeed: %v", err)
	}
	var probe paneStoreFile
	if err := json.Unmarshal([]byte(`{"workspaces":{}}`), &probe); err != nil {
		t.Fatal(err)
	}
}
