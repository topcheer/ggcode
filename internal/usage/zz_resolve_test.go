package usage

import "testing"

func TestResolveByURL(t *testing.T) {
	svc := DefaultService()
	cases := map[string]string{
		"https://open.bigmodel.cn/api/coding/paas/v4":     "zai",
		"https://open.bigmodel.cn/api/anthropic":          "zai",
		"https://open.bigmodel.cn/api/paas/v4":            "",
		"https://api.deepseek.com":                        "deepseek",
		"https://api.moonshot.cn/v1":                      "moonshot",
		"https://api.moonshot.ai/v1":                      "moonshot",
		"https://openrouter.ai/api/v1":                    "openrouter",
		"https://api.anthropic.com":                       "anthropic-oauth",
		"https://api.siliconflow.cn/v1":                   "siliconflow",
		"https://api.minimax.io/v1":                       "minimax",
		"https://ark.cn-beijing.volces.com/api/coding/v3": "volcengine",
		"https://ark.cn-beijing.volces.com/api/coding":    "volcengine",
		"https://gw.unknown.example/v1":                   "",
		"":                                                "",
	}
	for url, want := range cases {
		if got := svc.Resolve(url); got != want {
			t.Errorf("Resolve(%q) = %q, want %q", url, got, want)
		}
	}
}
