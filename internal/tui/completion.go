package tui

import (
	"slices"
	"strings"

	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/filemention"
)

// File-mention helpers live in internal/filemention so the opentui shell can
// share them without importing the legacy Bubble Tea package. The wrappers
// below keep the legacy package API (and its tests) unchanged.
type Mention = filemention.Mention

// FuzzyFileSearcher is the legacy name for filemention.FuzzySearcher.
type FuzzyFileSearcher = filemention.FuzzyFileSearcher

func ParseMentions(input string, workDir string) (string, []Mention, error) {
	return filemention.ParseMentions(input, workDir)
}

func ExpandMentions(input string, workDir string) (string, error) {
	return filemention.ExpandMentions(input, workDir)
}

func CompleteMention(prefix string, workDir string, fuzzyFallback FuzzyFileSearcher) []string {
	return filemention.CompleteMention(prefix, workDir, fuzzyFallback)
}

func DetectMention(value string, cursor int) (active bool, prefix string) {
	return filemention.DetectMention(value, cursor)
}

var SlashCommands = []string{
	"/help", "/?", "/sessions", "/resume", "/model", "/provider", "/impersonate",
	"/clear", "/im", "/qq", "/telegram", "/tg", "/pc", "/discord", "/feishu", "/lark", "/slack", "/dingtalk", "/ding", "/wechat", "/wecom", "/mattermost", "/mm", "/matrix", "/signal", "/irc", "/nostr", "/twitch", "/whatsapp", "/wa",
	"/continue-task", "/mcp", "/memory", "/undo", "/undo-run", "/files", "/tools", "/checkpoints", "/plugins",
	"/inspector", "/image", "/mode", "/allow", "/export", "/bug", "/config", "/reflect", "/rules",
	"/chat", "/nick", "/init", "/exit", "/quit",
	"/compact", "/todo", "/status", "/stats", "/knight", "/tmux", "/update", "/restart", "/lang", "/skills", "/stream", "/share", "/tunnel", "/unshare",
	"/diff", "/hooks", "/cost", "/usage", "/commit", "/review", "/copy", "/context", "/debug", "/webui", "/et",
	"/retry",
	"/edit",
	"/regenerate", "/regen", "/branch", "/fork", "/branches", "/branch-switch", "/rewind",
	"/cron",
	"/title",
	"/pin-session", "/unpin-session", "/tag", "/untag", "/tags",
	"/search",

	"/redo", "/notify", "/export-trace", "/runreport", "/traj", "/export-training", "/why", "/evidence", "/guidance",

	"/pin", "/style", "/goal",

	"/refusals",
}

var SlashCommandDescriptions = map[string]string{
	"/help":            "Show help message",
	"/webui":           "Show WebUI URL and open it in the browser",
	"/et":              "etunnel 隧道: /et on|off|show|setup <子域名> <token>|login",
	"/retry":           "Retry last submission after error",
	"/edit":            "Edit and resend last submission",
	"/?":               "Show help message",
	"/sessions":        "List saved sessions",
	"/search":          "Search message content across all sessions",
	"/resume":          "Resume a previous session",
	"/continue-task":   "Resume the task interrupted by a crash",
	"/model":           "Open model panel",
	"/impersonate":     "Set client identity (impersonate CLI tools)",
	"/provider":        "Open provider manager",
	"/clear":           "Clear conversation",
	"/im":              "Open unified IM channels panel",
	"/qq":              "Manage QQ channel binding",
	"/telegram":        "Manage Telegram channel binding",
	"/tg":              "Manage Telegram channel binding",
	"/pc":              "Manage PC channel binding",
	"/discord":         "Manage Discord channel binding",
	"/feishu":          "Manage Feishu channel binding",
	"/lark":            "Manage Feishu channel binding",
	"/slack":           "Manage Slack channel binding",
	"/dingtalk":        "Manage DingTalk channel binding",
	"/wechat":          "Manage WeChat (iLink) channel binding",
	"/ding":            "Manage DingTalk channel binding",
	"/wecom":           "Manage WeCom (Enterprise WeChat) channel binding",
	"/mattermost":      "Manage Mattermost channel binding",
	"/mm":              "Manage Mattermost channel binding",
	"/matrix":          "Manage Matrix channel binding",
	"/signal":          "Manage Signal channel binding",
	"/irc":             "Manage IRC channel binding",
	"/nostr":           "Manage Nostr channel binding",
	"/twitch":          "Manage Twitch channel binding",
	"/whatsapp":        "Manage WhatsApp channel binding",
	"/wa":              "Alias for /whatsapp",
	"/mcp":             "Show MCP servers; /mcp answers lists Esc-deferred questions, /mcp answer <id> <text> answers one",
	"/memory":          "Manage memory",
	"/undo":            "Undo last file edit",
	"/undo-run":        "Revert ALL file changes from the last agent run",
	"/redo":            "Redo the last undone file edit (re-apply checkpoint)",
	"/runreport":       "Evaluate this session's trajectory (offline scorecard)",
	"/traj":            "List / purge past-run learnings injected into your prompt",
	"/export-training": "Export this session as a redacted RLVR/SFT training sample (JSONL)",
	"/files":           "Show files modified by agent",
	"/tools":           "List available tools",
	"/checkpoints":     "List checkpoints",
	"/plugins":         "List loaded plugins",
	"/inspector":       "Open inspector panel (sessions|checkpoints|memory|plugins|config|status)",
	"/refusals":        "Show this session's refusal rules, enforced on write tools (/refusals forget <n> ends one, /refusals clear ends all)",
	"/chat":            "Open LAN chat panel",
	"/nick":            "Set LAN chat nickname, role, and team",
	"/image":           "Attach an image",
	"/init":            "Create AGENTS.md",
	"/exit":            "Exit ggcode",
	"/quit":            "Exit ggcode",
	"/compact":         "Compress conversation history",
	"/todo":            "View/manage todo list",
	"/status":          "Show current status",
	"/stats":           "Open session stats panel",
	"/knight":          "Knight auto-evolution commands",
	"/tmux":            "Manage tmux session and panes",
	"/update":          "Update ggcode to the latest release",
	"/restart":         "Restart ggcode (picks up latest binary)",
	"/lang":            "Switch interface language",
	"/skills":          "Browse available skills",
	"/stream":          "Live stream TUI to platforms (YouTube, Bilibili, etc.)",
	"/share":           "Share session to mobile (QR code tunnel)",
	"/unshare":         "Stop sharing (disconnect mobile)",
	"/tunnel":          "Share session to mobile (QR code tunnel)",
	"/diff":            "Show git diff in chat (supports --cached, <file>, --stat)",
	"/hooks":           "Show configured hooks (all events, types, match patterns)",
	"/cost":            "Show session token usage and estimated cost",
	"/usage":           "Show active vendor balance and usage windows",
	"/debug":           "Export debug logs to file (e.g. /debug export agent)",
	"/commit":          "Stage changes and generate an AI commit message from the diff",
	"/review":          "AI code review of current git diff (bugs, security, races)",
	"/copy":            "Copy last assistant response to clipboard",
	"/context":         "Show context usage + provenance (external/injection-flagged)",
	"/notify":          "View or set notification preferences (mode, bell, desktop)",
	"/regenerate":      "Regenerate last AI response (discard and re-run)",
	"/regen":           "Regenerate last AI response (discard and re-run)",
	"/cron":            "Manage scheduled jobs (list, pause, resume)",
	"/branch":          "Fork current conversation into a new session",
	"/rewind":          "Rewind last N turns: revert their file edits and continue in a forked session",
	"/branches":        "List the branch tree around this session (parent, siblings, children)",
	"/branch-switch":   "Switch to a related session in the current branch tree",
	"/title":           "Set or show the session title (e.g. /title My new title)",
	"/pin-session":     "Pin session (protected from cleanup, lists first in /sessions)",
	"/pin":             "Show or manage pinned context blocks (survive compaction)",
	"/style":           "Show, set, or list output style presets (/style list)",
	"/goal":            "Show, set, or clear persistent autopilot goal",
	"/unpin-session":   "Unpin the current session",
	"/tag":             "Add tags to the session (e.g. /tag rust perf)",
	"/untag":           "Remove tags from the session (e.g. /untag rust)",
	"/tags":            "Show the current session's tags",
	"/fork":            "Fork current conversation into a new session",
	"/mode":            "Set permission mode (supervised|bypass)",
	"/allow":           "Always allow a specific tool",
	"/export":          "Export session to markdown file",
	"/export-trace":    "Export session execution trace as JSON (--otel for OTLP/GenAI format)",
	"/why":             "Explain recent tool-call decisions: paired reasoning, results, error anchors",
	"/guidance":        "Guidance-detector stats, <tag> drill-down, and suppress/reset <tag> overrides (from guidance-stats.jsonl)",
	"/evidence":        "Cite the last answer's claims against recorded tool evidence (claim to source)",
	"/bug":             "Report a bug with diagnostics",
	"/config":          "View/modify configuration",
	"/reflect":         "Show recent run reflections",
	"/rules":           "Manage ratchet rules",
}

var SlashCommandPlaceholders = map[string]string{
	"/model":         "<model-name>",
	"/et":            "<on|off|show|setup <subdomain> <token>|login>",
	"/provider":      "<vendor> [endpoint]",
	"/impersonate":   "<cli-tool>",
	"/inspector":     "<sessions|checkpoints|memory|plugins|config|status>",
	"/chat":          "(@mention message | /nick <name>[@role])",
	"/nick":          "<name>[@role][@team]",
	"/knight":        "<on|off|status|run|skills|budget|...>",
	"/tmux":          "<enter [session] [--setup [layout]]|status|split|test|build|verify|popup|list|logs|layouts|layout|setup|save-layout|delete-layout|rename-layout|refresh|restore|rerun|prune|capture|stop|close|focus>",
	"/resume":        "<session-id>",
	"/continue-task": "",
	"/lang":          "<en|zh-CN>",
	"/memory":        "<subcommand>",
	"/reflect":       "",
	"/rules":         "",
	"/image":         "<path>",
	"/skills":        "<skill-name>",
	"/init":          "[path]",
	"/im":            "<subcommand>",
	"/wechat":        "<subcommand>",
	"/stream":        "<start|stop|status|config>",
	"/share":         "<start|stop|status>",
	"/unshare":       "(no args)",
	"/tunnel":        "<start|stop|status>",
	"/wecom":         "<subcommand>",
	"/mattermost":    "<subcommand>",
	"/mm":            "<subcommand>",
	"/matrix":        "<subcommand>",
	"/signal":        "<subcommand>",
	"/irc":           "<subcommand>",
	"/nostr":         "<subcommand>",
	"/twitch":        "<subcommand>",
	"/whatsapp":      "",
	"/wa":            "",
	"/restart":       "[debug]",
	"/checkpoints":   "[list|restore]",
	"/clear":         "",
	"/compact":       "",
	"/ding":          "<subcommand>",
	"/dingtalk":      "<subcommand>",
	"/discord":       "<subcommand>",
	"/exit":          "",
	"/feishu":        "<subcommand>",
	"/help":          "[command]",
	"/lark":          "<subcommand>",
	"/mcp":           "<subcommand>",
	"/cron":          "<list|get|pause|resume|pauseall|resumeall>",
	"/pc":            "<subcommand>",
	"/plugins":       "<subcommand>",
	"/qq":            "<subcommand>",
	"/quit":          "",
	"/sessions":      "[filter]",
	"/slack":         "<subcommand>",
	"/status":        "",
	"/stats":         "",
	"/redo":          "",
	"/telegram":      "<subcommand>",
	"/tg":            "<subcommand>",
	"/todo":          "<subcommand>",
	"/undo":          "",
	"/undo-run":      "",
	"/update":        "[check|force]",
	"/diff":          "[--cached|--stat|<file>]",
	"/review":        "[--cached|--staged]",
	"/retry":         "",
	"/edit":          "",
	"/hooks":         "",
	"/cost":          "[all]",
	"/copy":          "",
	"/context":       "",
	"/notify":        "[mode <all|long|errors|off>] [bell <on|off>] [desktop <on|off>]",
	"/regenerate":    "",
	"/regen":         "",
	"/branch":        "",
	"/branches":      "",
	"/branch-switch": "<session-id>",
	"/title":         "<new title>",
	"/pin-session":   "",
	"/pin":           "[<subcommand>]",
	"/style":         "<style-name|list>",
	"/goal":          "[<goal text>|clear]",
	"/unpin-session": "",
	"/tag":           "<tag>...",
	"/untag":         "<tag>...",
	"/tags":          "",
	"/fork":          "",
}

func CompleteSlashCommand(prefix string, customCmds map[string]*commands.Command) []string {
	var matches []string
	for _, cmd := range SlashCommands {
		if strings.HasPrefix(cmd, prefix) {
			matches = append(matches, cmd)
		}
	}
	for _, cmd := range customCmds {
		if !cmd.UserSlashVisible() {
			continue
		}
		name := cmd.SlashName()
		if strings.HasPrefix(name, prefix) {
			matches = append(matches, name)
		}
	}
	slices.Sort(matches)
	matches = slices.Compact(matches)
	return matches
}

func DetectSlashCommand(value string, cursor int) (active bool, prefix string) {
	if cursor < 1 || cursor > len(value) {
		return false, ""
	}

	cursor = clampUTF8Cursor(value, cursor)
	if cursor < 1 {
		return false, ""
	}

	wordStart := cursor
	for wordStart > 0 {
		b := value[wordStart-1]
		if b == ' ' || b == '\t' {
			break
		}

		if b&0xC0 == 0x80 {
			wordStart--
			continue
		}
		wordStart--
	}

	if wordStart >= len(value) || value[wordStart] != '/' {
		return false, ""
	}

	if wordStart > 0 {
		prev := value[wordStart-1]
		if prev != ' ' && prev != '\t' {
			return false, ""
		}
	}

	end := cursor
	if end > len(value) {
		end = len(value)
	}
	if wordStart+1 > end {
		return false, ""
	}
	prefix = value[wordStart+1 : end]
	return true, prefix
}

func clampUTF8Cursor(value string, cursor int) int {
	if cursor < 0 {
		return 0
	}
	if cursor > len(value) {
		return len(value)
	}
	for cursor < len(value) && value[cursor]&0xC0 == 0x80 {
		cursor++
	}
	return cursor
}
