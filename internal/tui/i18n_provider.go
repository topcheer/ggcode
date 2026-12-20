package tui

func init() {
	registerCatalog(enProviderModule(), zhProviderModule())
}

func enProviderModule() map[string]string {
	return map[string]string{
		"panel.provider.hint.anthropic_oauth":      "Anthropic OAuth: l login • x logout",
		"panel.provider.auth.deveco_login":         "DevEco Code login (ggcode login deveco, or the DevEco Code CLI's)",
		"panel.provider.auth.deveco_missing":       "not logged in: run deveco auth login (DevEco Code CLI) or ggcode login deveco",
		"panel.provider.login.claude_starting":     "Starting Anthropic login...",
		"panel.provider.login.claude_instructions": "Opening browser for Anthropic login...",
		"panel.provider.login.claude_manual":       "If browser didn't open, visit: %s",
		"panel.provider.login.claude_success":      "Anthropic connected.",
		"panel.provider.login.claude_failed":       "Anthropic login failed: %s",
		"panel.provider.logout.claude_success":     "Anthropic disconnected.",
	}
}

func zhProviderModule() map[string]string {
	return map[string]string{
		"panel.provider.hint.anthropic_oauth":      "Anthropic OAuth：l 登录 • x 登出",
		"panel.provider.auth.deveco_login":         "DevEco Code 登录（ggcode login deveco 或 deveco auth login）",
		"panel.provider.auth.deveco_missing":       "未登录：请先运行 deveco auth login（DevEco Code CLI）或 ggcode login deveco",
		"panel.provider.login.claude_starting":     "正在启动 Anthropic 登录...",
		"panel.provider.login.claude_instructions": "正在打开浏览器进行 Anthropic 登录...",
		"panel.provider.login.claude_manual":       "如果浏览器未打开，请访问：%s",
		"panel.provider.login.claude_success":      "Anthropic 已连接。",
		"panel.provider.login.claude_failed":       "Anthropic 登录失败：%s",
		"panel.provider.logout.claude_success":     "Anthropic 已断开。",
	}
}
