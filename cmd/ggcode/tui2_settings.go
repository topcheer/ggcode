package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/usage"
)

// openTUISettingInfos exposes safe, read-only configuration values to the
// opentui /config panel. API keys, tokens and secret headers are never included.
func openTUISettingInfos(cfg *config.Config) []tui2.SettingInfo {
	if cfg == nil {
		return nil
	}
	settings := []tui2.SettingInfo{
		{Group: "core", Key: "vendor", Value: cfg.Vendor},
		{Group: "core", Key: "endpoint", Value: cfg.Endpoint},
		{Group: "core", Key: "model", Value: cfg.Model},
		{Group: "core", Key: "language", Value: cfg.Language},
		{Group: "core", Key: "default_mode", Value: cfg.DefaultMode},
		{Group: "core", Key: "max_iterations", Value: fmt.Sprint(cfg.MaxIterations)},
		{Group: "core", Key: "output_style", Value: cfg.OutputStyle},
	}
	if cfg.Model != "" {
		// Endpoint selection details are safe; credentials are not.
		if resolved, err := cfg.ResolveEndpointSelection(cfg.Vendor, cfg.Endpoint, cfg.Model); err == nil && resolved != nil {
			settings = append(settings,
				tui2.SettingInfo{Group: "provider", Key: "protocol", Value: resolved.Protocol},
				tui2.SettingInfo{Group: "provider", Key: "base_url", Value: resolved.BaseURL},
				tui2.SettingInfo{Group: "provider", Key: "context_window", Value: fmt.Sprint(resolved.ContextWindow)},
				tui2.SettingInfo{Group: "provider", Key: "max_tokens", Value: fmt.Sprint(resolved.MaxTokens)},
			)
		}
	}
	sidebarVisible := true
	if cfg.UI.SidebarVisible != nil {
		sidebarVisible = *cfg.UI.SidebarVisible
	}
	settings = append(settings,
		tui2.SettingInfo{Group: "limits", Key: "session_token_budget", Value: fmt.Sprint(cfg.SessionTokenBudget)},
		tui2.SettingInfo{Group: "limits", Key: "session_cost_limit_usd", Value: fmt.Sprintf("%.2f", cfg.SessionCostLimitUSD)},
		tui2.SettingInfo{Group: "limits", Key: "tool_call_budget", Value: fmt.Sprint(cfg.ToolCallBudget)},
		tui2.SettingInfo{Group: "limits", Key: "session_timeout", Value: cfg.SessionTimeout.String()},
		tui2.SettingInfo{Group: "ui", Key: "sidebar_visible", Value: fmt.Sprint(sidebarVisible)},
		tui2.SettingInfo{Group: "ui", Key: "theme", Value: cfg.UI.Theme},
		tui2.SettingInfo{Group: "stream", Key: "fps", Value: fmt.Sprint(cfg.Stream.FPS)},
		tui2.SettingInfo{Group: "stream", Key: "width", Value: fmt.Sprint(cfg.Stream.Width)},
		tui2.SettingInfo{Group: "stream", Key: "height", Value: fmt.Sprint(cfg.Stream.Height)},
		tui2.SettingInfo{Group: "stream", Key: "quality", Value: fmt.Sprint(cfg.Stream.Quality)},
		tui2.SettingInfo{Group: "runtime", Key: "mcp_servers", Value: fmt.Sprint(len(cfg.MCPServers))},
		tui2.SettingInfo{Group: "runtime", Key: "plugins", Value: fmt.Sprint(len(cfg.Plugins))},
		tui2.SettingInfo{Group: "runtime", Key: "allowed_dirs", Value: fmt.Sprint(cfg.AllowedDirs)},
		tui2.SettingInfo{Group: "runtime", Key: "sandbox_enabled", Value: fmt.Sprint(cfg.Sandbox.Enabled)},
	)
	return settings
}

// usageSelection is the endpoint the usage probes read.
type usageSelection struct{ Vendor, Endpoint, Model string }

// usageSelectionFor picks the active session's provider, falling back to
// the global config selection field by field. applySessionProvider binds a
// restored or switched session's provider to the agent only and leaves the
// config untouched (other sessions keep their own selection), so a probe
// that read cfg alone showed the global default vendor's quota next to a
// session that talked to a different one - until the user re-ran /model.
func usageSelectionFor(cfg *config.Config, ses *session.Session) usageSelection {
	sel := usageSelection{}
	if cfg != nil {
		sel = usageSelection{Vendor: cfg.Vendor, Endpoint: cfg.Endpoint, Model: cfg.Model}
	}
	if ses != nil {
		if v := strings.TrimSpace(ses.Vendor); v != "" {
			sel.Vendor = v
		}
		if e := strings.TrimSpace(ses.Endpoint); e != "" {
			sel.Endpoint = e
		}
		if m := strings.TrimSpace(ses.Model); m != "" {
			sel.Model = m
		}
	}
	return sel
}

// resolveUsageSelection resolves the endpoint the usage row must describe.
// A restored session can carry a selection the config no longer resolves - a
// vendor renamed or removed, an endpoint dropped, its key cleared - and
// applySessionProvider then leaves the agent on the configured selection. The
// row describes that selection too: before #6166 it showed the configured
// vendor by accident, after it the whole section vanished with no hint why.
func resolveUsageSelection(cfg *config.Config, sel usageSelection) *config.ResolvedEndpoint {
	resolved, err := cfg.ResolveEndpointSelection(sel.Vendor, sel.Endpoint, sel.Model)
	if err == nil && resolved != nil && resolved.APIKey != "" {
		return resolved
	}
	reason := "no api key configured"
	if err != nil {
		reason = err.Error()
	} else if resolved == nil {
		reason = "endpoint resolved to nothing"
	}
	if cfgSel := usageSelectionFor(cfg, nil); cfgSel != sel {
		debug.Log("tui2", "usage: selection %s/%s/%s is not usable (%s); showing the configured selection %s/%s/%s",
			sel.Vendor, sel.Endpoint, sel.Model, reason, cfgSel.Vendor, cfgSel.Endpoint, cfgSel.Model)
		fallback, ferr := cfg.ResolveEndpointSelection(cfgSel.Vendor, cfgSel.Endpoint, cfgSel.Model)
		if ferr != nil || fallback == nil {
			debug.Log("tui2", "usage: configured selection %s/%s/%s is not usable either: %v", cfgSel.Vendor, cfgSel.Endpoint, cfgSel.Model, ferr)
			return nil
		}
		return fallback
	}
	return nil
}

// openTUIUsageInfos fetches quota/balance usage for the active endpoint using
// the same usage probes as the legacy Bubble Tea TUI. The resolution reads the
// live config and the active session (UI-thread state); the fetch runs on the
// probe goroutine. Hosts that spawn the probe off the UI thread resolve first
// (UI thread) and hand the result to openTUIUsageInfosFor.
func openTUIUsageInfos(cfg *config.Config, sel usageSelection) []tui2.UsageInfo {
	return openTUIUsageInfosFor(resolveUsageSelection(cfg, sel))
}

// openTUIUsageInfosFor is the probe half of openTUIUsageInfos for an endpoint
// that was already resolved: it touches no shared state.
func openTUIUsageInfosFor(resolved *config.ResolvedEndpoint) []tui2.UsageInfo {
	if resolved == nil || resolved.APIKey == "" {
		return nil
	}
	svc := usage.DefaultService()
	vendor := svc.Resolve(resolved.BaseURL)
	if vendor == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	info, err := svc.Get(ctx, vendor, resolved.BaseURL, resolved.APIKey)
	if err != nil {
		return []tui2.UsageInfo{{Vendor: vendor, Error: err.Error()}}
	}
	if info == nil {
		return []tui2.UsageInfo{{Vendor: vendor}}
	}
	out := tui2.UsageInfo{Vendor: info.Vendor, Source: info.Source}
	if info.Balance != nil {
		out.Balance = fmt.Sprintf("%.2f", *info.Balance)
	}
	for _, w := range info.Windows {
		win := tui2.UsageWindowInfo{Label: w.Label, UsedPercent: w.UsedPercent}
		if !w.ResetsAt.IsZero() {
			win.ResetsAt = w.ResetsAt.Local().Format("01-02 15:04")
		}
		out.Windows = append(out.Windows, win)
	}
	return []tui2.UsageInfo{out}
}

// openTUIUsageRetry makes the next openTUIUsageInfos re-probe the active
// endpoint instead of reading a cached failure back (the usage panel was
// opened or refreshed). A vendor that asked for back off keeps its pacing.
func openTUIUsageRetry(cfg *config.Config, sel usageSelection) {
	if cfg == nil {
		return
	}
	resolved := resolveUsageSelection(cfg, sel)
	if resolved == nil || resolved.BaseURL == "" {
		return
	}
	svc := usage.DefaultService()
	if vendor := svc.Resolve(resolved.BaseURL); vendor != "" {
		svc.RetryNow(vendor)
	}
}

// openTUIGoalReport renders .ggcode/goal-graph.json as Markdown for /goal.
func openTUIGoalReport(workingDir string) string {
	path := filepath.Join(workingDir, ".ggcode", "goal-graph.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var file struct {
		Nodes map[string]*struct {
			ID       string    `json:"id"`
			Level    string    `json:"level"`
			Title    string    `json:"title"`
			Parent   string    `json:"parent"`
			Status   string    `json:"status"`
			NextStep string    `json:"next_step"`
			Created  time.Time `json:"created_at"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(data, &file); err != nil || len(file.Nodes) == 0 {
		return ""
	}
	type node = struct {
		ID       string    `json:"id"`
		Level    string    `json:"level"`
		Title    string    `json:"title"`
		Parent   string    `json:"parent"`
		Status   string    `json:"status"`
		NextStep string    `json:"next_step"`
		Created  time.Time `json:"created_at"`
	}
	nodes := map[string]*node{}
	for id, n := range file.Nodes {
		if n == nil {
			continue
		}
		nn := &node{ID: n.ID, Level: n.Level, Title: n.Title, Parent: n.Parent, Status: n.Status, NextStep: n.NextStep, Created: n.Created}
		if nn.ID == "" {
			nn.ID = id
		}
		nodes[nn.ID] = nn
	}
	kids := map[string][]*node{}
	var roots []*node
	for _, n := range nodes {
		if n.Parent == "" || nodes[n.Parent] == nil {
			roots = append(roots, n)
		} else {
			kids[n.Parent] = append(kids[n.Parent], n)
		}
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].Created.Before(roots[j].Created) })
	for id := range kids {
		list := kids[id]
		sort.Slice(list, func(i, j int) bool { return list[i].Created.Before(list[j].Created) })
	}
	var b strings.Builder
	done, total := 0, 0
	for _, n := range nodes {
		total++
		if n.Status == "done" || n.Status == "dropped" {
			done++
		}
	}
	fmt.Fprintf(&b, "# Goal graph\n\n%d/%d nodes complete\n\n", done, total)
	var walk func(n *node, depth int)
	walk = func(n *node, depth int) {
		marker := " "
		switch n.Status {
		case "done":
			marker = "x"
		case "in_progress":
			marker = ">"
		case "dropped":
			marker = "-"
		}
		indent := strings.Repeat("  ", depth)
		fmt.Fprintf(&b, "%s- [%s] **%s** `%s` · %s\n", indent, marker, n.Title, n.Level, n.Status)
		if strings.TrimSpace(n.NextStep) != "" {
			fmt.Fprintf(&b, "%s  - next: %s\n", indent, n.NextStep)
		}
		for _, c := range kids[n.ID] {
			walk(c, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	return strings.TrimSpace(b.String())
}
