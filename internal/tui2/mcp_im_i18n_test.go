package tui2

import (
	"strings"
	"testing"
)

func TestMCPAndIMDetailsChinese(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.SetLanguage("zh")

	mcp := MCPInfo{
		Name: "web-reader", Connected: true, Transport: "http",
		ToolNames: []string{"fetch"}, PromptNames: []string{"summarize"}, ResourceNames: []string{"doc"},
	}
	status := sh.mcpStatusSummary(mcp)
	for _, want := range []string{"已连接", "工具", "提示", "资源"} {
		if !strings.Contains(status, want) {
			t.Fatalf("MCP status %q missing %q", status, want)
		}
	}
	md := sh.mcpDetailMarkdown(mcp)
	for _, want := range []string{"状态", "传输", "工具", "提示", "资源"} {
		if !strings.Contains(md, want) {
			t.Fatalf("MCP detail missing %q:\n%s", want, md)
		}
	}

	im := IMAdapterInfo{
		Name: "slack", Platform: "slack", Enabled: true, Healthy: true, Bound: true, ChannelID: "C123",
	}
	status = sh.imStatusSummary(im)
	for _, want := range []string{"已连接", "频道"} {
		if !strings.Contains(status, want) {
			t.Fatalf("IM status %q missing %q", status, want)
		}
	}
	md = sh.imDetailMarkdown(im)
	for _, want := range []string{"状态", "平台", "已启用", "是"} {
		if !strings.Contains(md, want) {
			t.Fatalf("IM detail missing %q:\n%s", want, md)
		}
	}
}

func TestSkillAndToolDetailsChinese(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.SetLanguage("zh")

	skill := SkillInfo{
		Name: "deploy", Description: "Deploy the app", WhenToUse: "before release",
		Source: "project", Path: "/tmp/skill", ArgumentHint: "env",
	}
	md := sh.skillDetailMarkdown(skill)
	for _, want := range []string{"来源", "使用时机", "参数", "路径"} {
		if !strings.Contains(md, want) {
			t.Fatalf("skill detail missing %q:\n%s", want, md)
		}
	}

	tool := ToolInfo{Name: "bash", Description: "Run a shell command"}
	md = sh.toolDetailMarkdown(tool)
	if !strings.Contains(md, "工具") {
		t.Fatalf("tool detail missing 工具:\n%s", md)
	}
}

func TestLowTrafficDetailsChinese(t *testing.T) {
	sh := newPaletteHintShell(t)
	sh.SetLanguage("zh")
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"setting", sh.settingDetailMarkdown(SettingInfo{Group: "ui", Key: "model", Value: ""}), []string{"分组", "值", "（空）"}},
		{"usage", sh.usageDetailMarkdown(UsageInfo{Vendor: "v", Balance: "1", Source: "api"}), []string{"服务商", "余额", "来源"}},
		{"plugin", sh.pluginDetailMarkdown(PluginInfo{Name: "p", Success: true}), []string{"状态", "已加载"}},
		{"hook", sh.hookDetailMarkdown(HookInfo{Event: "x", Type: "command", Timeout: "5s"}), []string{"类型", "匹配"}},
		{"cron", sh.cronDetailMarkdown(CronInfo{ID: "c", CronExpr: "* * * * *"}), []string{"计划"}},
		{"task", sh.taskDetailMarkdown(TaskInfo{ID: "t", Subject: "s", Status: "pending"}), []string{"状态", "ID"}},
		{"branch", sh.branchDetailMarkdown(BranchInfo{ID: "b", Title: "t", Relation: "fork", Detail: "d"}), []string{"关系", "会话"}},
	}
	for _, tc := range cases {
		for _, want := range tc.want {
			if !strings.Contains(tc.text, want) {
				t.Errorf("%s detail missing %q:\n%s", tc.name, want, tc.text)
			}
		}
	}
}
