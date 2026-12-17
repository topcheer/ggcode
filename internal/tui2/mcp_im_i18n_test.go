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
