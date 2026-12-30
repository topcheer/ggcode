// output regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/topcheer/ggcode/internal/agentruntime"
)

// ---- from zz_issue5527_test.go ----

// TestIssue5527WiringPins anchors the #5527 production wiring: both call
// sites that build SweepOptions must pass the config-backed dry-run fields.
// A regression that drops the wiring leaves the config flag inert (the exact
// gap the 2026-11-13 issue-review found after PR #5531 landed the mechanism).
func TestIssue5527WiringPins(t *testing.T) {
	anchors := []struct {
		file string
		need string
		what string
	}{
		{"cmd/ggcode/root.go", "cfg.MemoryCuratorSweepDryRunRounds()", "weekly ticker must wire config dry_run_rounds"},
		{"cmd/ggcode/root.go", "cfg.MemoryCuratorSweepForceDryRun()", "weekly ticker must wire config dry_run force-pin"},
		{"cmd/ggcode/memory_cmd.go", "cfg.MemoryCuratorSweepDryRunRounds()", "manual sweep must wire config dry_run_rounds"},
		{"cmd/ggcode/memory_cmd.go", "cfg.MemoryCuratorSweepForceDryRun()", "manual sweep must wire config dry_run force-pin"},
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(wd)) // cmd/ggcode -> repo root
	for _, a := range anchors {
		data, rerr := os.ReadFile(filepath.Join(root, a.file))
		if rerr != nil {
			t.Fatalf("%s: %v", a.file, rerr)
		}
		if !strings.Contains(string(data), a.need) {
			t.Errorf("%s: %s — anchor %q missing", a.file, a.what, a.need)
		}
	}
}

// TestIssue5527ManualSweepDryRunOutput pins the CLI surface: a dry round
// must say DRY-RUN loudly so operators can tell observation from apply.
func TestIssue5527ManualSweepDryRunOutput(t *testing.T) {
	rep := &agentruntime.SweepReport{DryRun: true}
	if s := dryRunSuffix(rep); !strings.Contains(s, "DRY-RUN") {
		t.Errorf("dry round suffix must carry DRY-RUN marker, got %q", s)
	}
	rep2 := &agentruntime.SweepReport{DryRun: false}
	if s := dryRunSuffix(rep2); strings.Contains(s, "DRY-RUN") {
		t.Errorf("applied round suffix must not carry DRY-RUN marker, got %q", s)
	}
	if s := dryRunSuffix(nil); strings.Contains(s, "DRY-RUN") {
		t.Errorf("nil report must not carry DRY-RUN marker, got %q", s)
	}
}

// ---- from zz_issue660_test.go ----

func TestMCPListOutputUsesLF(t *testing.T) {
	cases := []struct {
		name string
		yaml string
	}{
		{"empty", ""},
		{"populated", "mcp_servers:\n  demo:\n    type: stdio\n    command: echo\n    args: [\"hi\"]\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, "ggcode.yaml")
			if err := os.WriteFile(cfgPath, []byte(tc.yaml), 0o600); err != nil {
				t.Fatalf("write cfg: %v", err)
			}
			var out bytes.Buffer
			cmd := &cobra.Command{Use: "root"}
			cmd.SetOut(&out)
			cfgFile := cfgPath
			listCmd := newMCPCmd(&cfgFile)
			list := findSub(listCmd, "list")
			if list == nil {
				t.Fatal("mcp list subcommand not found")
			}
			list.SetOut(&out)
			if err := list.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}
			if strings.Contains(out.String(), "\r") {
				t.Fatalf("output contains CR (CRLF) — mcp list must use LF only (#660): %q", out.String())
			}
		})
	}
}

func findSub(cmd *cobra.Command, name string) *cobra.Command {
	for _, c := range cmd.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}
