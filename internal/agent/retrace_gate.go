package agent

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	retraceDiffCap    = 12000
	retraceParseLines = 6
	retraceMsgCap     = 2400

	// untrackedDiffCap bounds the per-file `git diff --no-index` subprocesses:
	// every untracked file cost one process with no cap and no timeout (a
	// scratch tree with 500 of them ran 500), and the result is truncated to
	// retraceDiffCap anyway.
	untrackedDiffCap = 200
	// retraceGitTimeout bounds each git subprocess; retraceTotalTimeout the
	// whole untracked walk, so one hung git cannot hold the gate open.
	retraceGitTimeout   = 5 * time.Second
	retraceTotalTimeout = 20 * time.Second
)

// retraceGit runs git in workingDir and returns its stdout. A var so tests can
// count the subprocesses the untracked walk spawns.
var retraceGit = func(ctx context.Context, workingDir string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "git", append([]string{"-C", workingDir}, args...)...).Output()
}

type retraceGateState struct {
	firedThisRun bool
}

func retraceShouldCheck(pv postEditVerifyState, researchMode, fired bool) bool {
	if fired || researchMode {
		return false
	}
	return pv.sourceEditsThisRun > 0 && pv.realBuildOrTestRunThisRun
}

func uncommittedDiff(workingDir string) string {
	// The harness directory is ggcode's own runtime state, never the change
	// under review; it is left out in git already, however git prints a path.
	exclude := util.HarnessStateExcludePathspecs()
	// quotePath=false: a name that is not ASCII is written as it is, not as
	// octal escapes the verifier cannot read back.
	args := append([]string{"-c", "core.quotePath=false", "diff", "HEAD", "--"}, exclude...)
	ctx, cancel := context.WithTimeout(context.Background(), retraceGitTimeout)
	defer cancel()
	out, err := retraceGit(ctx, workingDir, args...)
	if err != nil {
		debug.Log("agent", "retrace: git diff failed (%v), passing through", err)
		return ""
	}
	s := strings.TrimSpace(string(out))

	if extra := untrackedDiff(workingDir); extra != "" {
		if s == "" {
			s = extra
		} else {
			s = s + "\n" + extra
		}
	}
	if len(s) > retraceDiffCap {
		s = s[:retraceDiffCap] + "\n... (diff truncated)"
	}
	return s
}

func untrackedDiff(workingDir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), retraceTotalTimeout)
	defer cancel()
	// -z gives one real path per NUL. A newline-separated list carries a name
	// that is not ASCII C-quoted, and a quoted name neither matches the harness
	// filter nor exists on disk.
	ls, err := retraceGit(ctx, workingDir, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return ""
	}
	var sb strings.Builder
	diffed, skipped := 0, 0
	for _, f := range strings.Split(string(ls), "\x00") {
		f = strings.TrimSpace(f)
		if f == "" || util.IsHarnessStatePath(f) {
			continue
		}
		if diffed >= untrackedDiffCap || ctx.Err() != nil {
			skipped++
			continue
		}
		diffed++
		fileCtx, fileCancel := context.WithTimeout(ctx, retraceGitTimeout)
		out, derr := retraceGit(fileCtx, workingDir, "-c", "core.quotePath=false", "diff", "--no-index", "--", "/dev/null", f)
		fileCancel()

		if derr != nil {
			if ee, ok := derr.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
				continue
			}
		}
		body := strings.TrimRight(string(out), "\n")
		if body != "" {
			if sb.Len() > 0 {
				sb.WriteByte('\n')
			}
			sb.WriteString(body)
		}
	}
	if skipped > 0 {
		if sb.Len() > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "... (%d more untracked file(s) not shown: retrace diff is capped at %d files)", skipped, untrackedDiffCap)
	}
	return sb.String()
}

func buildBackwardMessages(diff string) []provider.Message {
	prompt := "You are verifying a coding agent's finished work WITHOUT seeing its task.\n\n" +
		"Below is the uncommitted diff of the changes. Infer, from the diff alone:\n" +
		"1. PROBLEM: the problem these changes appear to solve (one paragraph, as if writing the issue report they answer).\n" +
		"2. SCOPE: what is in vs deliberately out of the change.\n" +
		"3. SIDE_EFFECTS: behavior that may change beyond the stated problem.\n\n" +
		"Output those three labeled sections, nothing else.\n\nDIFF:\n" + diff
	return []provider.Message{{
		Role: "user",
		Content: []provider.ContentBlock{{
			Type: "text",
			Text: prompt,
		}},
	}}
}

func buildReconcileMessages(task, backwardOut, diff string) []provider.Message {
	prompt := "A coding agent finished a task. An independent verifier reconstructed - from the diff ALONE, without seeing the task - what problem the changes address.\n\n" +
		"Compare that reconstruction against the actual task and decide whether the implemented change really solves the asked problem (not a related one, not part of it).\n\n" +
		"=== ORIGINAL TASK ===\n" + task + "\n\n" +
		"=== BACKWARD RECONSTRUCTION (made without the task) ===\n" + backwardOut + "\n\n" +
		"=== DIFF (excerpt) ===\n" + diff + "\n\n" +
		"End with exactly one line:\nRETRACE: aligned   (or: partial, misaligned)\n" +
		"Before it, name any mismatch (wrong problem / partial implementation / scope spread) and, unless aligned, give one concrete revision instruction."
	return []provider.Message{{
		Role: "user",
		Content: []provider.ContentBlock{{
			Type: "text",
			Text: prompt,
		}},
	}}
}

func parseRetraceVerdict(out string) (string, string) {
	lines := strings.Split(strings.TrimRight(out, "\n "), "\n")
	start := len(lines) - retraceParseLines
	if start < 0 {
		start = 0
	}
	for i := len(lines) - 1; i >= start; i-- {
		l := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(l, "RETRACE:") {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(l, "RETRACE:")))

		switch {
		case strings.HasPrefix(v, "aligned"):
			return "aligned", out
		case strings.HasPrefix(v, "partial"):
			return "partial", out
		case strings.HasPrefix(v, "misaligned"):
			return "misaligned", out
		}
	}
	return "", ""
}

func retraceInjectMessage(verdict, guidance string) string {
	header := map[string]string{
		"partial":    "partially addresses",
		"misaligned": "does NOT address",
	}[verdict]
	if header == "" {
		header = "may not address"
	}
	msg := fmt.Sprintf("[retrace-gate] An independent backward reconstruction of your uncommitted diff suggests the change %s the original task.\n"+
		"Reviewer analysis:\n%s\n\n"+
		"Apply the revision instruction above (or justify why the verdict is wrong), then finish.\n"+
		"This bidirectional check fires at most once per run.", header, strings.TrimSpace(guidance))
	if len(msg) > retraceMsgCap {
		msg = msg[:retraceMsgCap] + "\n... (truncated)"
	}
	return msg
}

func (a *Agent) runRetraceVerification(ctx context.Context, task, diff string) (msg string) {

	defer func() {
		if r := recover(); r != nil {
			debug.Log("agent", "retrace: recovered from panic in verification stream (%v), passing through", r)
			msg = ""
		}
	}()

	_, backward, _, _, _, _, err := a.streamChatResponse(ctx, buildBackwardMessages(diff), nil, nil)
	if err != nil || strings.TrimSpace(backward) == "" {
		debug.Log("agent", "retrace: backward stage failed (%v), passing through", err)
		return ""
	}
	_, recon, _, _, _, _, err2 := a.streamChatResponse(ctx, buildReconcileMessages(task, backward, diff), nil, nil)
	if err2 != nil || strings.TrimSpace(recon) == "" {
		debug.Log("agent", "retrace: reconcile stage failed (%v), passing through", err2)
		return ""
	}
	verdict, guidance := parseRetraceVerdict(recon)
	if verdict == "" || verdict == "aligned" {
		debug.Log("agent", "retrace: verdict=%q, passing through", verdict)
		return ""
	}
	return retraceInjectMessage(verdict, guidance)
}
