package task

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// Workspace fingerprint captured next to a task-board snapshot, so a resume
// can tell the user (and the agent) that the workspace changed after the
// claims were made. Ported from the legacy TUI (resume_reconciliation.go)
// into this neutral package so tui2 can use it without importing internal/tui.

// envFingerprintDirtyCap bounds the stored dirty-file list.
const envFingerprintDirtyCap = 64

// EnvFingerprint is the branch/HEAD/dirty state at snapshot time.
type EnvFingerprint struct {
	CapturedAt time.Time `json:"captured_at"`
	Branch     string    `json:"branch,omitempty"`
	Head       string    `json:"head,omitempty"`
	DirtyFiles []string  `json:"dirty_files,omitempty"`
	DirtyTotal int       `json:"dirty_total,omitempty"`
}

// CaptureEnvFingerprint records the git state of dir; nil when dir is not a
// git work tree or git is unavailable.
func CaptureEnvFingerprint(dir string) *EnvFingerprint {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if out, err := runGitCapture(ctx, dir, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		return nil
	}
	fp := &EnvFingerprint{CapturedAt: time.Now()}
	// Fails on an unborn branch (no commits yet): branch stays "".
	if out, err := runGitCapture(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		fp.Branch = strings.TrimSpace(out)
	}
	if out, err := runGitCapture(ctx, dir, "rev-parse", "HEAD"); err == nil {
		fp.Head = strings.TrimSpace(out)
	}
	if out, err := runGitCapture(ctx, dir, "status", "--porcelain", "-z"); err == nil {
		files := ParsePorcelainPaths(out)
		fp.DirtyTotal = len(files)
		if len(files) > envFingerprintDirtyCap {
			files = files[:envFingerprintDirtyCap]
		}
		fp.DirtyFiles = files
	}
	return fp
}

// DecodeEnvFingerprint parses a stored fingerprint; nil when empty or invalid.
func DecodeEnvFingerprint(data []byte) *EnvFingerprint {
	if len(data) == 0 {
		return nil
	}
	var fp EnvFingerprint
	if err := json.Unmarshal(data, &fp); err != nil {
		return nil
	}
	if fp.Branch == "" && fp.Head == "" && fp.DirtyTotal == 0 && len(fp.DirtyFiles) == 0 {
		return nil
	}
	return &fp
}

// DiffEnvFingerprints lists what changed between the snapshot and now.
func DiffEnvFingerprints(prev, cur *EnvFingerprint) []string {
	if prev == nil || cur == nil {
		return nil
	}
	var findings []string
	if prev.Branch != cur.Branch {
		findings = append(findings, fmt.Sprintf("branch switched: %s → %s", DisplayBranchName(prev.Branch), DisplayBranchName(cur.Branch)))
	}
	if prev.Head != "" && cur.Head != "" && prev.Head != cur.Head {
		findings = append(findings, fmt.Sprintf("HEAD moved: %s → %s", ShortSHA(prev.Head), ShortSHA(cur.Head)))
	}
	prevSet := make(map[string]struct{}, len(prev.DirtyFiles))
	for _, f := range prev.DirtyFiles {
		prevSet[f] = struct{}{}
	}
	curSet := make(map[string]struct{}, len(cur.DirtyFiles))
	for _, f := range cur.DirtyFiles {
		curSet[f] = struct{}{}
	}
	var resolved, added []string
	for f := range prevSet {
		if _, ok := curSet[f]; !ok {
			resolved = append(resolved, f)
		}
	}
	for f := range curSet {
		if _, ok := prevSet[f]; !ok {
			added = append(added, f)
		}
	}
	sort.Strings(resolved)
	sort.Strings(added)
	if len(resolved) > 0 {
		findings = append(findings, fmt.Sprintf("dirty at snapshot, clean now (committed, reverted, or changed externally): %s", JoinCapPaths(resolved, 8)))
	}
	if len(added) > 0 {
		findings = append(findings, fmt.Sprintf("newly modified since snapshot: %s", JoinCapPaths(added, 8)))
	}
	return findings
}

// ReconciliationNote is the system note shown when the board was restored
// into a workspace that changed since the snapshot.
func ReconciliationNote(stats string, findings []string) string {
	if len(findings) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**Resume reconciliation** — task board restored (%s), but the workspace changed since the snapshot:\n", stats)
	for _, f := range findings {
		fmt.Fprintf(&b, "- %s\n", f)
	}
	b.WriteString("Completed/in-progress claims may be stale. Re-verify affected outputs against the live workspace (re-read files, re-run checks) before building on them; reclassify stale tasks, and mark work that already exists as done.")
	return b.String()
}

// BoardReconciliationNote restores nothing itself: it builds the note for a
// stored snapshot, or "" when there is nothing to flag (empty board, no
// stored fingerprint, or an unchanged workspace).
func BoardReconciliationNote(tasksJSON, envJSON []byte, dir string) string {
	return BoardReconciliationNoteWith(tasksJSON, envJSON, CaptureEnvFingerprint(dir))
}

// BoardReconciliationNoteWith is BoardReconciliationNote for a caller that
// captured the workspace fingerprint a moment earlier (the session switch
// snapshots the board of the session it leaves and then reconciles the one it
// enters: one git probe instead of two on the UI thread, L4). cur is the
// current fingerprint, nil when the directory is not a work tree.
func BoardReconciliationNoteWith(tasksJSON, envJSON []byte, cur *EnvFingerprint) string {
	completed, inProgress, pending, ok := BoardStats(tasksJSON)
	if !ok || completed+inProgress+pending == 0 {
		return ""
	}
	prev := DecodeEnvFingerprint(envJSON)
	if prev == nil {
		return ""
	}
	if cur == nil {
		return ""
	}
	findings := DiffEnvFingerprints(prev, cur)
	if len(findings) == 0 {
		return ""
	}
	stats := fmt.Sprintf("%d completed, %d in progress, %d pending", completed, inProgress, pending)
	return ReconciliationNote(stats, findings)
}

// EncodeEnvFingerprint marshals a fingerprint for session storage.
func EncodeEnvFingerprint(fp *EnvFingerprint) []byte {
	if fp == nil {
		return nil
	}
	data, err := json.Marshal(fp)
	if err != nil {
		return nil
	}
	return data
}

func runGitCapture(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.Output()
	return string(out), err
}

// ParsePorcelainPaths extracts the paths from `git status --porcelain -z`.
func ParsePorcelainPaths(out string) []string {
	var files []string
	for _, e := range strings.Split(out, "\x00") {
		if len(e) > 3 && e[2] == ' ' {
			e = e[3:]
		}
		e = strings.TrimSpace(e)
		if e != "" {
			files = append(files, e)
		}
	}
	return files
}

// DisplayBranchName renders "(detached)" for a detached HEAD: git reports
// the symbolic name as "HEAD" on a detached checkout (and the capture leaves
// it "" on an unborn branch), both of which are no branch (L5).
func DisplayBranchName(b string) string {
	if b == "" || b == "HEAD" {
		return "(detached)"
	}
	return b
}

// ShortSHA shortens a commit id for display.
func ShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// JoinCapPaths joins up to cap paths and summarises the rest.
func JoinCapPaths(paths []string, cap int) string {
	shown := paths
	if len(shown) > cap {
		shown = shown[:cap]
	}
	out := strings.Join(shown, ", ")
	if rest := len(paths) - len(shown); rest > 0 {
		out += fmt.Sprintf(" (+%d more)", rest)
	}
	return out
}
