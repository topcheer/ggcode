package tui2

import (
	"fmt"
	"strings"
)

func mdField(label, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	return fmt.Sprintf("**%s:** %s\n\n", label, value)
}

func mdCodeBlock(text string) string {
	text = truncateToolText(strings.TrimSpace(text))
	return "```\n" + text + "\n```\n\n"
}

func (s *Shell) mcpDetailMarkdown(info MCPInfo) string {
	var b strings.Builder
	b.WriteString("## " + info.Name + "\n\n")
	b.WriteString(mdField(s.trUI("status"), s.mcpStatusSummary(info)))
	b.WriteString(mdField(s.trUI("transport"), info.Transport))
	if info.OAuthRequired {
		b.WriteString(mdField(s.trUI("auth"), s.trUI("OAuth required")))
	}
	if info.Pending {
		b.WriteString(mdField(s.trUI("auth"), s.trUI("pending authentication")))
	}
	if info.Migrated {
		b.WriteString(mdField(s.trUI("source"), s.trUI("migrated")))
	}
	if len(info.ToolNames) > 0 {
		fmt.Fprintf(&b, "### %s (%d)\n\n", s.trUI("Tools"), len(info.ToolNames))
		for _, name := range info.ToolNames {
			fmt.Fprintf(&b, "- `%s`\n", name)
		}
		b.WriteString("\n")
	}
	if len(info.PromptNames) > 0 {
		fmt.Fprintf(&b, "### %s (%d)\n\n", s.trUI("Prompts"), len(info.PromptNames))
		for _, name := range info.PromptNames {
			fmt.Fprintf(&b, "- `%s`\n", name)
		}
		b.WriteString("\n")
	}
	if len(info.ResourceNames) > 0 {
		fmt.Fprintf(&b, "### %s (%d)\n\n", s.trUI("Resources"), len(info.ResourceNames))
		for _, name := range info.ResourceNames {
			fmt.Fprintf(&b, "- `%s`\n", name)
		}
		b.WriteString("\n")
	}
	if strings.TrimSpace(info.Error) != "" {
		b.WriteString("### " + s.trUI("Error") + "\n\n")
		b.WriteString(mdCodeBlock(info.Error))
	}
	return strings.TrimSpace(b.String())
}

func (s *Shell) imDetailMarkdown(info IMAdapterInfo) string {
	var b strings.Builder
	b.WriteString("## " + info.Name + "\n\n")
	b.WriteString(mdField(s.trUI("state"), s.imStatusSummary(info)))
	b.WriteString(mdField(s.trUI("platform"), info.Platform))
	enabled := s.trUI("false")
	if info.Enabled {
		enabled = s.trUI("true")
	}
	healthy := s.trUI("false")
	if info.Healthy {
		healthy = s.trUI("true")
	}
	b.WriteString(mdField(s.trUI("enabled"), enabled))
	b.WriteString(mdField(s.trUI("healthy"), healthy))
	if info.Bound {
		b.WriteString(mdField(s.trUI("bound"), s.trUI("yes")))
	}
	if info.ChannelID != "" {
		b.WriteString(mdField(s.trUI("channel"), "`"+info.ChannelID+"`"))
	}
	if info.Muted {
		b.WriteString(mdField(s.trUI("muted"), s.trUI("yes")))
	}
	if info.Disabled {
		b.WriteString(mdField(s.trUI("disabled"), s.trUI("yes")))
	}
	if strings.TrimSpace(info.Error) != "" {
		b.WriteString("### " + s.trUI("Last error") + "\n\n")
		b.WriteString(mdCodeBlock(info.Error))
	}
	return strings.TrimSpace(b.String())
}

func settingDetailMarkdown(st SettingInfo) string {
	var b strings.Builder
	key := st.Key
	if st.Group != "" {
		key = st.Group + "." + st.Key
	}
	b.WriteString("## " + key + "\n\n")
	b.WriteString(mdField("group", st.Group))
	value := strings.TrimSpace(st.Value)
	if value == "" {
		value = "(empty)"
	}
	if strings.Contains(value, "\n") || len([]rune(value)) > 48 {
		b.WriteString("**value:**\n\n")
		b.WriteString(mdCodeBlock(value))
	} else {
		b.WriteString(mdField("value", "`"+value+"`"))
	}
	return strings.TrimSpace(b.String())
}

func sessionDetailMarkdown(sess SessionSummary) string {
	var b strings.Builder
	title := sess.Title
	if strings.TrimSpace(title) == "" {
		title = "New session"
	}
	b.WriteString("## " + title + "\n\n")
	if sess.Pinned {
		b.WriteString(mdField("pinned", "yes"))
	}
	b.WriteString(mdField("preview", sess.Preview))
	if len(sess.Tags) > 0 {
		b.WriteString(mdField("tags", strings.Join(sess.Tags, ", ")))
	}
	b.WriteString(mdField("detail", sess.Detail))
	b.WriteString(mdField("id", "`"+sess.ID+"`"))
	return strings.TrimSpace(b.String())
}

func (s *Shell) skillDetailMarkdown(info SkillInfo) string {
	var b strings.Builder
	b.WriteString("## " + info.Name + "\n\n")
	if strings.TrimSpace(info.Description) != "" {
		b.WriteString(strings.TrimSpace(info.Description) + "\n\n")
	}
	b.WriteString(mdField(s.trUI("source"), info.Source))
	b.WriteString(mdField(s.trUI("when to use"), info.WhenToUse))
	b.WriteString(mdField(s.trUI("arguments"), info.ArgumentHint))
	b.WriteString(mdField(s.trUI("path"), "`"+info.Path+"`"))
	return strings.TrimSpace(b.String())
}

func (s *Shell) toolDetailMarkdown(info ToolInfo) string {
	var b strings.Builder
	b.WriteString("## " + info.Name + "\n\n")
	if strings.TrimSpace(info.Description) != "" {
		b.WriteString(strings.TrimSpace(info.Description) + "\n\n")
	}
	b.WriteString(mdField(s.trUI("tool"), "`"+info.Name+"`"))
	return strings.TrimSpace(b.String())
}

func pluginDetailMarkdown(p PluginInfo) string {
	var b strings.Builder
	b.WriteString("## " + p.Name + "\n\n")
	if p.Success {
		b.WriteString(mdField("status", "loaded"))
	} else {
		b.WriteString(mdField("status", "failed"))
	}
	if len(p.Tools) > 0 {
		fmt.Fprintf(&b, "### Tools (%d)\n\n", len(p.Tools))
		for _, name := range p.Tools {
			fmt.Fprintf(&b, "- `%s`\n", name)
		}
		b.WriteString("\n")
	}
	if strings.TrimSpace(p.Error) != "" {
		b.WriteString("### Error\n\n")
		b.WriteString(mdCodeBlock(p.Error))
	}
	return strings.TrimSpace(b.String())
}

func hookDetailMarkdown(h HookInfo) string {
	var b strings.Builder
	b.WriteString("## " + h.Event + "\n\n")
	b.WriteString(mdField("type", h.Type))
	match := h.Match
	if match == "" {
		match = "*"
	}
	if h.MatchMode != "" {
		match += " (" + h.MatchMode + ")"
	}
	b.WriteString(mdField("match", match))
	if h.Type == "http" {
		b.WriteString(mdField("request", h.Method+" "+h.URL))
	} else if h.Command != "" {
		b.WriteString("**command:**\n\n")
		b.WriteString(mdCodeBlock(h.Command))
	}
	b.WriteString(mdField("timeout", h.Timeout))
	if h.InjectOutput {
		b.WriteString(mdField("inject output", "yes"))
	}
	return strings.TrimSpace(b.String())
}

func usageDetailMarkdown(u UsageInfo) string {
	var b strings.Builder
	b.WriteString("## " + u.Vendor + "\n\n")
	b.WriteString(mdField("vendor", u.Vendor))
	b.WriteString(mdField("balance", u.Balance))
	b.WriteString(mdField("source", u.Source))
	for _, w := range u.Windows {
		line := fmt.Sprintf("- **%s:** %.1f%% used", w.Label, w.UsedPercent)
		if w.ResetsAt != "" {
			line += " · resets " + w.ResetsAt
		}
		b.WriteString(line + "\n")
	}
	if len(u.Windows) > 0 {
		b.WriteString("\n")
	}
	if strings.TrimSpace(u.Error) != "" {
		b.WriteString("### Error\n\n")
		b.WriteString(mdCodeBlock(u.Error))
	}
	return strings.TrimSpace(b.String())
}

func checkpointDetailMarkdown(c CheckpointInfo) string {
	var b strings.Builder
	b.WriteString("## " + c.Path + "\n\n")
	b.WriteString(mdField("id", "`"+c.ID+"`"))
	b.WriteString(mdField("tool", c.ToolCall))
	if c.Intent != "" {
		b.WriteString(mdField("intent", c.Intent))
	}
	if c.Existed {
		b.WriteString(mdField("file", "existed before change"))
	} else {
		b.WriteString(mdField("file", "created by this change"))
	}
	if !c.Timestamp.IsZero() {
		b.WriteString(mdField("time", c.Timestamp.Local().Format("2006-01-02 15:04:05")))
	}
	if c.RunID != "" {
		b.WriteString(mdField("run", "`"+c.RunID+"`"))
	}
	return strings.TrimSpace(b.String())
}

func cronDetailMarkdown(j CronInfo) string {
	var b strings.Builder
	b.WriteString("## " + j.ID + "\n\n")
	b.WriteString(mdField("state", cronJobSummary(j)))
	b.WriteString(mdField("schedule", "`"+j.CronExpr+"`"))
	if !j.NextFire.IsZero() {
		b.WriteString(mdField("next fire", j.NextFire.Local().Format("2006-01-02 15:04:05")))
	}
	if !j.LastFire.IsZero() {
		b.WriteString(mdField("last fire", j.LastFire.Local().Format("2006-01-02 15:04:05")))
	}
	if j.FireCount > 0 || j.MissedCount > 0 {
		b.WriteString(mdField("history", fmt.Sprintf("%d fires · %d missed", j.FireCount, j.MissedCount)))
	}
	if j.QueueIfBusy {
		b.WriteString(mdField("queue if busy", "yes"))
	}
	if j.PausedReason != "" {
		b.WriteString(mdField("paused reason", compactOneLine(j.PausedReason, 140)))
	}
	if strings.TrimSpace(j.Prompt) != "" {
		b.WriteString("### Prompt\n\n")
		b.WriteString(mdCodeBlock(j.Prompt))
	}
	return strings.TrimSpace(b.String())
}

func taskDetailMarkdown(tk TaskInfo) string {
	var b strings.Builder
	b.WriteString("## " + tk.Subject + "\n\n")
	b.WriteString(mdField("status", tk.Status))
	b.WriteString(mdField("id", "`"+tk.ID+"`"))
	b.WriteString(mdField("owner", tk.Owner))
	if tk.ActiveForm != "" {
		b.WriteString(mdField("active form", tk.ActiveForm))
	}
	if len(tk.BlockedBy) > 0 {
		b.WriteString(mdField("blocked by", strings.Join(tk.BlockedBy, ", ")))
	}
	if strings.TrimSpace(tk.Description) != "" {
		b.WriteString("### Description\n\n" + strings.TrimSpace(tk.Description) + "\n")
	}
	return strings.TrimSpace(b.String())
}

func branchDetailMarkdown(info BranchInfo) string {
	var b strings.Builder
	b.WriteString("## " + info.Title + "\n\n")
	if info.Current {
		b.WriteString(mdField("current", "yes"))
	}
	b.WriteString(mdField("relation", info.Relation))
	b.WriteString(mdField("detail", info.Detail))
	b.WriteString(mdField("session", "`"+info.ID+"`"))
	return strings.TrimSpace(b.String())
}
