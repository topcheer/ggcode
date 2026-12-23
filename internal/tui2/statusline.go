package tui2

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/cost"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// statusLineDefaultTimeout caps one statusline command invocation when the
// configuration does not set timeout_ms (docs/guide/statusline.md).
const statusLineDefaultTimeout = 2 * time.Second

// statusLinePayload is the stdin JSON schema of docs/guide/statusline.md: the
// core Claude Code statusline fields plus the ggcode context/cost extensions.
type statusLinePayload struct {
	HookEventName string                  `json:"hook_event_name"`
	SessionID     string                  `json:"session_id"`
	Version       string                  `json:"version"`
	Model         statusLineModelInfo     `json:"model"`
	Workspace     statusLineWorkspaceInfo `json:"workspace"`
	Context       statusLineContextInfo   `json:"context"`
	Cost          statusLineCostInfo      `json:"cost"`
}

type statusLineModelInfo struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type statusLineWorkspaceInfo struct {
	CurrentDir string `json:"current_dir"`
	ProjectDir string `json:"project_dir"`
}

type statusLineContextInfo struct {
	UsedTokens  int     `json:"used_tokens"`
	TotalTokens int     `json:"total_tokens"`
	PercentUsed float64 `json:"percent_used"`
}

type statusLineCostInfo struct {
	SessionUSD float64 `json:"session_usd"`
}

// buildStatusLinePayload assembles the snapshot from the shell's live
// sources: the backend's session info (session id, model, working directory,
// context meter, token usage) with the configured model as the fallback.
func buildStatusLinePayload(info SessionInfo, fallbackModel string) statusLinePayload {
	p := statusLinePayload{HookEventName: "statusline", Version: "ggcode"}
	p.SessionID = info.SessionID
	model := strings.TrimSpace(info.Model)
	if model == "" {
		model = strings.TrimSpace(fallbackModel)
	}
	p.Model.ID = model
	p.Model.DisplayName = model
	dir := strings.TrimSpace(info.WorkingDir)
	if dir == "" {
		if cwd, err := os.Getwd(); err == nil {
			dir = cwd
		}
	}
	p.Workspace.CurrentDir = dir
	p.Workspace.ProjectDir = dir
	p.Context.UsedTokens = info.ContextUsed
	p.Context.TotalTokens = info.ContextWindow
	if info.ContextWindow > 0 {
		p.Context.PercentUsed = float64(info.ContextUsed) / float64(info.ContextWindow) * 100
		if p.Context.PercentUsed < 0 {
			p.Context.PercentUsed = 0
		}
	}
	p.Cost.SessionUSD = statusLineSessionCost(info)
	return p
}

// statusLineResolveRate is the pricing lookup; tests inject a metered rate to
// pin the estimate's formula.
var statusLineResolveRate = cost.ResolveRate

// statusLineSessionCost estimates the session spend from the token totals the
// backend reports, at the vendor's per-token rate when it is known and
// metered (subscription and coding-plan endpoints report 0, like the legacy
// estimateSessionCost). Input tokens exclude cached reads.
func statusLineSessionCost(info SessionInfo) float64 {
	if info.InputTokens <= 0 && info.OutputTokens <= 0 && info.CacheReadTokens <= 0 && info.CacheWriteTokens <= 0 {
		return 0
	}
	rate := statusLineResolveRate(info.Vendor, info.Endpoint, info.Model)
	if !rate.IsKnown() || !rate.IsMetered() {
		return 0
	}
	input := info.InputTokens
	if info.PromptTokensTotal > 0 && info.CacheReadTokens > 0 {
		// Mirrors provider.TokenUsage.DisplayInputTokens: the prompt total
		// minus the cached reads, never above the recorded input count.
		if normalized := info.PromptTokensTotal - info.CacheReadTokens; normalized >= 0 && normalized < input {
			input = normalized
		}
	}
	return float64(input)*rate.InputPerM/1e6 +
		float64(info.OutputTokens)*rate.OutputPerM/1e6 +
		float64(info.CacheReadTokens)*rate.CacheReadPerM/1e6 +
		float64(info.CacheWriteTokens)*rate.CacheWritePerM/1e6
}

// runStatusLineCommand runs one statusline invocation: `sh -c <command>`
// (`cmd /c` on Windows), the payload on stdin, capped at timeout with the
// process group killed on expiry. The first stdout line is the status line;
// the rest is ignored. A timeout or a non-zero exit reports ok=false.
func runStatusLineCommand(command string, payload statusLinePayload, timeout time.Duration) (string, bool) {
	input, err := json.Marshal(payload)
	if err != nil {
		debug.Log("tui2", "statusline: payload marshal: %v", err)
		return "", false
	}
	if timeout <= 0 {
		timeout = statusLineDefaultTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/c", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
	}
	cmd.SysProcAttr = statusLineProcAttr()
	cmd.Cancel = func() error { return statusLineCancelKill(cmd) }
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(input)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			debug.Log("tui2", "statusline: command timeout after %s", timeout)
		} else {
			debug.Log("tui2", "statusline: command failed: %v", err)
		}
		return "", false
	}
	first := out
	if i := bytes.IndexByte(out, '\n'); i >= 0 {
		first = out[:i]
	}
	return strings.TrimSpace(strings.TrimRight(string(first), "\r")), true
}

// statusLineRunner is the refresh state machine of docs/guide/statusline.md:
// refreshes are requested at run boundaries only; while an invocation is in
// flight further requests are coalesced - at most one follow-up runs after
// the in-flight one completes. A timeout or non-zero exit keeps the last good
// output; nothing is rendered until the first successful refresh.
type statusLineRunner struct {
	command string
	timeout time.Duration

	// run is the process seam; tests replace it to drive the state machine
	// without spawning.
	run func(command string, payload statusLinePayload, timeout time.Duration) (string, bool)
	// deliver receives each finished invocation's outcome on the runner's
	// goroutine. Production posts to the UI thread.
	deliver func(text string, ok bool)

	mu      sync.Mutex
	running bool
	// stopped is set by stop() at shell exit: a follow-up still pending is
	// dropped (stop clears it under mu) and later requests are ignored; the
	// invocation in flight finishes and delivers (#6215 review).
	stopped bool
	// pending is the latest request that arrived while an invocation was
	// in flight; it becomes the single follow-up once that one completes.
	pending *statusLinePayload
	text    string
	spawns  int
}

func newStatusLineRunner(command string, timeout time.Duration, deliver func(text string, ok bool)) *statusLineRunner {
	if timeout <= 0 {
		timeout = statusLineDefaultTimeout
	}
	r := &statusLineRunner{command: command, timeout: timeout, deliver: deliver}
	r.run = runStatusLineCommand
	return r
}

// stop ends the runner at shell exit: a follow-up coalesced while the last
// invocation was in flight is dropped instead of spawning after the TUI is
// gone, and request becomes a no-op. The invocation in flight still delivers
// its outcome (production posts to a closed UI, which drops it). stop clears
// pending under the same mutex loop dequeues it with, so the loop needs no
// stopped check: whichever side holds mu first decides whether the follow-up
// had already started.
func (r *statusLineRunner) stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.stopped = true
	r.pending = nil
	r.mu.Unlock()
}

// request starts one invocation unless one is in flight, in which case only
// the latest payload is remembered and becomes the single follow-up once the
// in-flight one completes (the protocol's coalescing rule). After stop() it
// is a no-op.
func (r *statusLineRunner) request(payload statusLinePayload) {
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		return
	}
	if r.running {
		r.pending = &payload
		r.mu.Unlock()
		return
	}
	r.running = true
	r.spawns++
	r.mu.Unlock()

	safego.Go("tui2.statusline", func() { r.loop(payload) })
}

// loop runs the invocation and its coalesced follow-ups on the runner's
// goroutine until no request arrived during the last one.
func (r *statusLineRunner) loop(payload statusLinePayload) {
	for {
		text, ok := r.run(r.command, payload, r.timeout)
		r.mu.Lock()
		if ok {
			r.text = text
		}
		next := r.pending
		r.pending = nil
		if next == nil {
			r.running = false
		} else {
			r.spawns++
		}
		r.mu.Unlock()
		if r.deliver != nil {
			r.deliver(text, ok)
		}
		if next == nil {
			return
		}
		payload = *next
	}
}

// snapshot reports the last good output and whether an invocation is in
// flight (plus how many were ever started).
func (r *statusLineRunner) snapshot() (text string, running bool, spawns int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text, r.running, r.spawns
}

// buildStatusLineBar creates the persistent one-line status bar above the
// composer. It stays out of the layout (height 0, invisible) until the first
// successful refresh; the widget truncates to its bounds, so it follows the
// terminal width like every other root-level row.
func (s *Shell) buildStatusLineBar(root *core.Node) {
	if s.statusLine == nil {
		return
	}
	th := s.theme
	s.statusLineBar = widgets.NewText("tui2.statusline", widgets.TextOptions{
		Style:    core.Style{Fg: th.Muted, Bg: th.Bg},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.statusLineBar.Node.Style.Height = core.Px(0)
	s.statusLineBar.Node.Style.FlexShrink = 0
	s.statusLineBar.Node.Visible = false
	root.AddChild(s.statusLineBar.Node)
}

// statusLineDelivered applies a finished refresh on the UI thread: a success
// renders the line (the first one reveals the bar), a failure keeps the last
// good line. A success whose first stdout line is empty (or whitespace) hides
// the bar instead of revealing a blank row - legacy parity (#6215 review);
// the next non-empty line reveals it again. Coalesced follow-ups are the
// runner's own loop, not a UI request.
func (s *Shell) statusLineDelivered(text string, ok bool) {
	s.ui(func() {
		if !ok || s.statusLineBar == nil {
			return
		}
		if strings.TrimSpace(text) == "" {
			s.statusLineBar.Node.Style.Height = core.Px(0)
			s.statusLineBar.Node.Visible = false
			s.statusLineBar.Node.MarkDirty()
			return
		}
		s.statusLineBar.SetText(" " + text)
		if !s.statusLineBar.Node.Visible {
			s.statusLineBar.Node.Style.Height = core.Px(1)
			s.statusLineBar.Node.Visible = true
		}
		s.statusLineBar.Node.MarkDirty()
	})
}

// refreshStatusLine requests one statusline refresh. It is called at run
// boundaries only (run start, run complete including cancel), never per
// render frame; the runner coalesces requests that arrive while one is in
// flight.
func (s *Shell) refreshStatusLine() {
	if s == nil || s.statusLine == nil {
		return
	}
	s.statusLine.request(s.statusLinePayload())
}

// statusLinePayload snapshots the shell's live sources for the script.
func (s *Shell) statusLinePayload() statusLinePayload {
	return buildStatusLinePayload(s.info(), s.opts.Model)
}
