package main

import (
	"context"
	"fmt"
	"time"

	"github.com/topcheer/ggcode/internal/config"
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

// openTUIUsageInfos fetches quota/balance usage for the active endpoint using
// the same usage probes as the legacy Bubble Tea TUI. It is called from a
// background goroutine by the usage panel.
func openTUIUsageInfos(cfg *config.Config) []tui2.UsageInfo {
	if cfg == nil {
		return nil
	}
	resolved, err := cfg.ResolveEndpointSelection(cfg.Vendor, cfg.Endpoint, cfg.Model)
	if err != nil || resolved == nil || resolved.APIKey == "" {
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
