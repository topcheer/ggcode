package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/cron"
	"github.com/topcheer/ggcode/internal/memory"
	"github.com/topcheer/ggcode/internal/plugin"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/version"
)

// tui2SessionHooks are the shell's per-session host callbacks, built from the
// pieces one session owns: its store, backend, config and the managers its
// runtime holds. runOpenTUI (the home shell) and peerHost.buildPeerSeat
// (every Room seat) both hand the shell these hooks, so a seat's /tasks,
// /cron, /mcp, /plugins, /tag, /pin, /commit, /review, /init ... drive its own
// runtime exactly like the home's. Before the hooks were shared the seats left
// the fields unset and their panels answered "... is unavailable in this
// session" while the model used the very tools those panels drive (tui2
// wiring audit, 2026-12-31).
type tui2SessionHooks struct {
	cfg       *config.Config
	wd        string
	store     session.Store
	ag        *agent.Agent
	backend   *tui2.AgentBackend
	taskMgr   *task.Manager
	cron      *cron.Scheduler
	mcpMgr    *plugin.MCPManager
	pluginMgr *plugin.Manager
}

// tui2CronHooks carry the /cron panel's callbacks.
type tui2CronHooks struct {
	Provider func() []tui2.CronInfo
	Create   func(schedule, prompt string, recurring, queueIfBusy bool) error
	Update   func(id, schedule, prompt string, queueIfBusy bool) error
	Validate func(schedule string) (string, error)
	Action   func(action, id string) error
}

// tui2MCPHooks carry the /mcp panel's callbacks (list, actions, config form,
// OAuth login/reset/uninstall and token health).
type tui2MCPHooks struct {
	Provider       func() []tui2.MCPInfo
	Action         func(action, name string) error
	ConfigProvider func() []tui2.MCPServerConfigInfo
	Save           func(tui2.MCPServerConfigInfo) error
	OAuthLogin     func(ctx context.Context, server string, prompt func(tui2.MCPOAuthPrompt)) error
	OAuthReset     func(server string) error
	Delete         func(server string) error
	OAuthHealth    func(server string) tui2.MCPOAuthHealth
}

// SessionTags adds and removes tags on a stored session (the /tag and
// /untag commands) and keeps the active session's in-memory copy in step.
func (h tui2SessionHooks) SessionTags() func(id string, add, remove []string) ([]string, error) {
	return func(id string, add, remove []string) ([]string, error) {
		if h.store == nil {
			return nil, fmt.Errorf("session store unavailable")
		}
		target, err := h.store.Load(id)
		if err != nil {
			return nil, err
		}
		if target == nil {
			return nil, fmt.Errorf("session not found")
		}
		tags := append([]string(nil), target.Tags...)
		if len(add) > 0 {
			tags = append(tags, add...)
		}
		if len(remove) > 0 {
			rm := make(map[string]bool, len(remove))
			for _, r := range remove {
				rm[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(r), "#"))] = true
			}
			kept := tags[:0]
			for _, t := range tags {
				if !rm[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(t), "#"))] {
					kept = append(kept, t)
				}
			}
			tags = kept
		}
		setter, ok := h.store.(interface {
			SetTags(ses *session.Session, tags []string) error
		})
		if !ok {
			return nil, fmt.Errorf("session store does not support tags")
		}
		if err := setter.SetTags(target, tags); err != nil {
			return nil, err
		}
		if h.backend != nil {
			if cur := h.backend.Session(); cur != nil && cur.ID == id {
				cur.Tags = append([]string(nil), target.Tags...)
			}
		}
		return append([]string(nil), target.Tags...), nil
	}
}

// SessionPin persists a sidebar pin (/pin, /unpin). refresh reloads the
// shell's session list afterwards; it receives the active id and title.
func (h tui2SessionHooks) SessionPin(refresh func(activeID, activeTitle string)) func(id string, pinned bool) error {
	return func(id string, pinned bool) error {
		if h.store == nil {
			return fmt.Errorf("session store unavailable")
		}
		target, err := h.store.Load(id)
		if err != nil {
			return err
		}
		if target == nil {
			return fmt.Errorf("session not found")
		}
		if err := h.store.SetPinned(target, pinned); err != nil {
			return err
		}
		activeID, activeTitle := "", ""
		if h.backend != nil {
			if cur := h.backend.Session(); cur != nil {
				activeID, activeTitle = cur.ID, cur.Title
			}
		}
		if refresh != nil {
			refresh(activeID, activeTitle)
		}
		return nil
	}
}

// TaskProviders return the /tasks panel's list and status callbacks over the
// session's own task board.
func (h tui2SessionHooks) TaskProviders() (func() []tui2.TaskInfo, func(id, status string) error) {
	provider := func() []tui2.TaskInfo {
		if h.taskMgr == nil {
			return nil
		}
		list := h.taskMgr.List()
		out := make([]tui2.TaskInfo, 0, len(list))
		for _, tk := range list {
			out = append(out, tui2.TaskInfo{
				ID: tk.ID, Subject: tk.Subject, Description: tk.Description,
				ActiveForm: tk.ActiveForm, Status: string(tk.Status), Owner: tk.Owner,
				BlockedBy: append([]string(nil), tk.BlockedBy...),
			})
		}
		return out
	}
	status := func(id, status string) error {
		if h.taskMgr == nil {
			return fmt.Errorf("task manager unavailable")
		}
		st := task.TaskStatus(status)
		_, err := h.taskMgr.Update(id, task.UpdateOptions{Status: &st})
		return err
	}
	return provider, status
}

// CronHooks return the /cron panel's callbacks over the session's own
// scheduler (the one its cron_* tools act on).
func (h tui2SessionHooks) CronHooks() tui2CronHooks {
	return tui2CronHooks{
		Provider: func() []tui2.CronInfo {
			if h.cron == nil {
				return nil
			}
			jobs := h.cron.List()
			out := make([]tui2.CronInfo, 0, len(jobs))
			for _, j := range jobs {
				out = append(out, tui2.CronInfo{
					ID: j.ID, CronExpr: j.CronExpr, Prompt: j.Prompt, Recurring: j.Recurring,
					QueueIfBusy: j.QueueIfBusy, Paused: j.Paused, NextFire: j.NextFire,
					LastFire: j.LastFire, FireCount: j.FireCount, MissedCount: j.MissedCount,
					PausedReason: j.PausedReason,
				})
			}
			return out
		},
		Create: func(schedule, prompt string, recurring, queueIfBusy bool) error {
			if h.cron == nil {
				return fmt.Errorf("cron scheduler unavailable")
			}
			_, err := h.cron.Create(schedule, prompt, recurring, queueIfBusy)
			return err
		},
		Update: func(id, schedule, prompt string, queueIfBusy bool) error {
			if h.cron == nil {
				return fmt.Errorf("cron scheduler unavailable")
			}
			_, err := h.cron.Update(id, &schedule, &prompt, &queueIfBusy)
			return err
		},
		Validate: func(schedule string) (string, error) {
			next, err := cron.NextTime(schedule, time.Now())
			if err != nil {
				return "", err
			}
			second, _ := cron.NextTime(schedule, next)
			if interval := second.Sub(next); interval > 0 && interval < time.Minute {
				return "", fmt.Errorf("interval too short: %v (minimum 1 minute)", interval)
			}
			return next.Local().Format("2006-01-02 15:04:05 MST"), nil
		},
		Action: func(action, id string) error {
			if h.cron == nil {
				return fmt.Errorf("cron scheduler unavailable")
			}
			switch action {
			case "pause":
				return h.cron.Pause(id)
			case "resume":
				return h.cron.Resume(id)
			case "delete":
				found, err := h.cron.DeleteWithError(id)
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("job not found: %s", id)
				}
				return nil
			}
			return fmt.Errorf("unknown cron action %q", action)
		},
	}
}

// MCPHooks return the /mcp panel's callbacks over the session's own MCP
// manager and the process config (server definitions are shared, like the
// connect form's API keys).
func (h tui2SessionHooks) MCPHooks() tui2MCPHooks {
	return tui2MCPHooks{
		Provider: func() []tui2.MCPInfo { return openTUIMCPInfos(h.mcpMgr) },
		Action: func(action, name string) error {
			return openTUIMCPAction(h.mcpMgr, h.wd, action, name)
		},
		ConfigProvider: func() []tui2.MCPServerConfigInfo {
			out := make([]tui2.MCPServerConfigInfo, 0, len(h.cfg.MCPServers))
			for _, c := range h.cfg.MCPServers {
				out = append(out, tui2.MCPServerConfigInfo{
					Name: c.Name, Type: c.Type, Command: c.Command, URL: c.URL,
					Args: append([]string(nil), c.Args...), Env: c.Env, Headers: c.Headers,
				})
			}
			return out
		},
		Save: func(in tui2.MCPServerConfigInfo) error {
			h.cfg.UpsertMCPServer(config.MCPServerConfig{
				Name: in.Name, Type: in.Type, Command: in.Command, URL: in.URL,
				Args: in.Args, Env: in.Env, Headers: in.Headers,
			})
			if err := h.cfg.SaveMCPServers(); err != nil {
				return err
			}
			if h.mcpMgr != nil {
				h.mcpMgr.Reload(context.Background(), h.cfg.MCPServers)
			}
			return nil
		},
		// MCP OAuth lives in the host like on desktop/daemon: the login blocks
		// on the panel's goroutine (ctx-cancelled on close); reset and the
		// confirm-gated uninstall are synchronous. The panel only ever sees
		// the verification URL, the user code and token health - never a token.
		OAuthLogin: func(ctx context.Context, server string, prompt func(tui2.MCPOAuthPrompt)) error {
			return openTUIMCPOAuthLogin(ctx, h.mcpMgr, server, prompt)
		},
		OAuthReset: func(server string) error {
			return openTUIMCPOAuthReset(h.mcpMgr, h.cfg, auth.DefaultStore(), server)
		},
		Delete: func(server string) error {
			return openTUIMCPDelete(context.Background(), h.mcpMgr, h.cfg, auth.DefaultStore(), server)
		},
		OAuthHealth: func(server string) tui2.MCPOAuthHealth {
			return openTUIMCPOAuthHealth(auth.DefaultStore(), server)
		},
	}
}

// CommitPrompt is /commit: the git prompt over the session's workspace.
func (h tui2SessionHooks) CommitPrompt() func(amend bool, custom string) (string, error) {
	return func(amend bool, custom string) (string, error) {
		return openTUICommitPrompt(h.wd, amend, custom)
	}
}

// ReviewPrompt is /review: the working-tree review prompt.
func (h tui2SessionHooks) ReviewPrompt() func() (string, error) {
	return func() (string, error) { return openTUIReviewPrompt(h.wd) }
}

// BugReport describes the session the human is looking at.
func (h tui2SessionHooks) BugReport() func() string {
	return func() string {
		info := h.backend.Info()
		report := fmt.Sprintf("ggcode bug report\nVersion: %s\nOS: %s/%s\nGo: %s\nProvider: %s\nModel: %s\nSession: %s (%d messages)\n",
			version.Display(), runtime.GOOS, runtime.GOARCH, runtime.Version(), info.Vendor, info.Model, info.SessionID, h.backend.SessionMessageCount())
		report += "\nOpen an issue at https://github.com/topcheer/ggcode/issues with this report and reproduction steps."
		return report
	}
}

// Reflect shows the project's reflection memory (/reflect).
func (h tui2SessionHooks) Reflect() func() (string, error) {
	return func() (string, error) { return openTUIReflect(h.wd) }
}

// Guidance reports the session's own agent runtime (/guidance).
func (h tui2SessionHooks) Guidance() func(arg string) string {
	return func(arg string) string {
		stats := h.ag.RuntimeStats()
		return fmt.Sprintf("Guidance stats\nIterations: %d\nTokens in/out: %d/%d\nContext: %.1f%%\nStrategist calls: %d\nNo-progress streak: %d\nGoal: %s",
			stats.Iterations, stats.TokensIn, stats.TokensOut, stats.ContextPct, stats.StrategistCalls, stats.NoProgressStreak, stats.Goal)
	}
}

// InitProject is /init: the AGENTS.md generation prompt.
func (h tui2SessionHooks) InitProject() func() (string, error) {
	return func() (string, error) { return openTUIInitProjectPrompt(h.wd) }
}

// PluginProvider lists the plugins the session's plugin manager loaded.
func (h tui2SessionHooks) PluginProvider() func() []tui2.PluginInfo {
	return func() []tui2.PluginInfo { return openTUIPluginInfos(h.pluginMgr) }
}

// Branches lists the active session's branches (/branches).
func (h tui2SessionHooks) Branches() []tui2.BranchInfo {
	return openTUIBranchList(h.backend, h.store)
}

// openTUIVendorLogin is the model picker's login: DevEco Code takes a login
// instead of a key (the page opens in the browser; the switch applies once
// it is done). Process-level, so every shell shares it.
func openTUIVendorLogin(vendor string, onOpen func(url string, openErr error)) (string, error) {
	if vendor != auth.ProviderDevEco {
		return "", fmt.Errorf("vendor %q takes no login", vendor)
	}
	return devEcoLogin(context.Background(), onOpen)
}

// openTUIVendorLogout drops ggcode's own login (ctrl+x in the picker); the
// DevEco Code CLI's, when present, keeps working and the picker says so.
func openTUIVendorLogout(vendor string) (bool, error) {
	if vendor != auth.ProviderDevEco {
		return false, fmt.Errorf("vendor %q takes no login", vendor)
	}
	if err := devEcoLogout(); err != nil {
		return false, err
	}
	return auth.HasDevEcoLogin(), nil
}

// openTUICommitPrompt builds the /commit prompt from the workspace's git
// state: it refuses outside a repository or with nothing to commit.
func openTUICommitPrompt(workingDir string, amend bool, custom string) (string, error) {
	rev := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	rev.Dir = workingDir
	if out, err := rev.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "true" {
		return "", fmt.Errorf("not a git repository")
	}
	staged := exec.Command("git", "diff", "--cached", "--stat")
	staged.Dir = workingDir
	stagedStat, _ := staged.CombinedOutput()
	status := exec.Command("git", "status", "--porcelain")
	status.Dir = workingDir
	statusOut, _ := status.CombinedOutput()
	if strings.TrimSpace(string(stagedStat)) == "" && strings.TrimSpace(string(statusOut)) == "" {
		return "", fmt.Errorf("nothing to commit: working tree clean")
	}
	fullDiff := exec.Command("git", "diff", "--cached")
	fullDiff.Dir = workingDir
	fullDiffOut, _ := fullDiff.CombinedOutput()
	var b strings.Builder
	b.WriteString("Create a git commit for the current changes. Follow these steps:\n\n")
	b.WriteString("1. Review the staged and unstaged changes below\n")
	b.WriteString("2. Use git_add for unstaged files that belong in this commit\n")
	b.WriteString("3. Generate a conventional commit message (type(scope): description)\n")
	b.WriteString("4. Use git_commit with the generated message\n")
	if amend {
		b.WriteString("5. This is an --amend: update the previous commit\n")
	}
	if custom != "" {
		b.WriteString("\nUser-specified commit message:\n" + custom + "\n")
	}
	b.WriteString("\nStatus:\n```\n" + strings.TrimSpace(string(statusOut)) + "\n```\n")
	if s := strings.TrimSpace(string(stagedStat)); s != "" {
		b.WriteString("\nStaged --stat:\n```\n" + s + "\n```\n")
	}
	if d := strings.TrimSpace(string(fullDiffOut)); d != "" {
		lines := strings.Split(d, "\n")
		if len(lines) > 500 {
			d = strings.Join(lines[:500], "\n") + fmt.Sprintf("\n(diff truncated: showing first 500 of %d lines)", len(lines))
		}
		b.WriteString("\nStaged diff:\n```diff\n" + d + "\n```\n")
	}
	return b.String(), nil
}

// openTUIReviewPrompt builds the /review prompt from the working tree's
// uncommitted changes: it refuses outside a repository or with no changes.
func openTUIReviewPrompt(workingDir string) (string, error) {
	rev := exec.Command("git", "rev-parse", "--is-inside-work-tree")
	rev.Dir = workingDir
	if out, err := rev.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "true" {
		return "", fmt.Errorf("not a git repository")
	}
	diff := exec.Command("git", "diff", "HEAD")
	diff.Dir = workingDir
	diffOut, _ := diff.CombinedOutput()
	if strings.TrimSpace(string(diffOut)) == "" {
		return "", fmt.Errorf("no working-tree changes to review")
	}
	status := exec.Command("git", "status", "--porcelain")
	status.Dir = workingDir
	statusOut, _ := status.CombinedOutput()
	lines := strings.Split(string(diffOut), "\n")
	if len(lines) > 800 {
		diffOut = []byte(strings.Join(lines[:800], "\n") + fmt.Sprintf("\n(diff truncated: showing first 800 of %d lines)", len(lines)))
	}
	return "Review the current working-tree changes. Focus on correctness, regressions, missing tests and security. Do not edit files; report findings with file and line references.\n\nStatus:\n```\n" + strings.TrimSpace(string(statusOut)) + "\n```\n\nDiff:\n```diff\n" + string(diffOut) + "\n```", nil
}

// openTUIReflect reads the project's reflection memory (the periodic
// self-reflection store) for /reflect.
func openTUIReflect(workingDir string) (string, error) {
	autoMem := memory.NewProjectAutoMemory(workingDir)
	if autoMem == nil {
		return "", fmt.Errorf("project auto-memory is unavailable")
	}
	content, _, err := autoMem.LoadAll()
	if err != nil {
		return "", err
	}
	if content == "" {
		return "Reflection memory is empty.", nil
	}
	return "Project reflection memory:\n\n" + content + "\n\nLocation: " + autoMem.Dir(), nil
}

// openTUIInitProjectPrompt builds the /init prompt: the agent writes
// AGENTS.md from what it reads of the repository, never from a template.
func openTUIInitProjectPrompt(workingDir string) (string, error) {
	targetPath, _, err := memory.ResolveProjectMemoryInitTarget(workingDir)
	if err != nil {
		return "", err
	}
	existed := false
	if _, statErr := os.Stat(targetPath); statErr == nil {
		existed = true
	}
	content, err := memory.GenerateProjectMemory(filepath.Dir(targetPath))
	if err != nil {
		return "", err
	}
	verb := "Create"
	if existed {
		verb = "Update"
	}
	return fmt.Sprintf(`%s the project memory file at %s (AGENTS.md - the cross-CLI agent instructions standard).

FIRST understand this repository - do NOT write the file from a generic template:
1. Read the README and docs/ overview: what does this application do?
2. Read build manifests (go.mod / package.json / Cargo.toml / ...) and map entrypoints (cmd/, main.*, src/) to major directories and their responsibilities.
3. Read Makefile / CI workflows (.github/workflows, ...) to learn the REAL build, test, and lint commands.
4. Skim a few representative source and test files to infer conventions (logging, error handling, i18n, testing style).

THEN %s AGENTS.md with durable guidance for coding agents:
- Project snapshot: what the app is, module path, stack
- Validation: exact build/test/lint commands as verified in CI/Makefile
- Architecture: major directories and what lives where
- Coding conventions: rules this repo actually follows
- Concise (~100-150 lines), durable guidance only - no one-off task plans

Heuristically detected hints (VERIFY each against the repository; discard anything wrong or stale):

%s`, verb, targetPath, verb, content), nil
}

// openTUITmuxCommand is /tmux: the status, pane list and split-window
// commands of the terminal the shell runs in (stateless: a seat's panel
// shares the terminal with the home shell).
func openTUITmuxCommand(workingDir, arg string) (string, error) {
	if os.Getenv("TMUX") == "" {
		return "tmux is not available in this terminal session", nil
	}
	fields := strings.Fields(arg)
	sub := "status"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	if sub == "status" {
		out, err := exec.Command("tmux", "display-message", "-p", "#{session_name}:#{window_index}.#{pane_index}").CombinedOutput()
		if err != nil {
			return "", err
		}
		return "tmux session: " + strings.TrimSpace(string(out)), nil
	}
	if sub == "list" {
		out, err := exec.Command("tmux", "list-panes", "-F", "#{pane_id} #{pane_current_command} #{pane_current_path}").CombinedOutput()
		if err != nil {
			return "", err
		}
		return "tmux panes:\n" + strings.TrimSpace(string(out)), nil
	}
	var name, command string
	switch sub {
	case "split", "shell":
		name = "shell"
		command = strings.TrimSpace(strings.Join(fields[1:], " "))
	case "test":
		name = "test"
		command = "go test -tags goolm ./..."
	case "build":
		name = "build"
		command = "go build -tags goolm ./..."
	case "verify":
		name = "verify"
		command = "make verify-ci"
	default:
		return "Usage: /tmux [status|list|split <cmd>|test|build|verify]", nil
	}
	args := []string{"split-window", "-h", "-c", workingDir}
	if command != "" {
		args = append(args, command)
	}
	if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return "Opened tmux split: " + name, nil
}
