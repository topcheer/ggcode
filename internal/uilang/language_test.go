package uilang

import "testing"

func TestNormalizeLanguage(t *testing.T) {
	cases := map[string]Language{
		"": LangEnglish, "en": LangEnglish, "en-US": LangEnglish, "EN_GB": LangEnglish, "xx": LangEnglish,
		"zh": LangZhCN, "zh-CN": LangZhCN, "zh_CN": LangZhCN, "zh_Hans": LangZhCN, "zh-cn.utf8": LangZhCN,
		"cn": LangZhCN, "zh-sg": LangZhCN, "zh-TW": LangZhTW, "zh_Hant": LangZhTW, "tw": LangZhTW, "zh-hk": LangZhTW,
		"ja": LangJa, "Japanese": LangJa, "ko-KR": LangKo, "es": LangEs, "fr": LangFr, "de-DE": LangDe,
		"ru": LangRu, "pt-BR": LangPt, "vi": LangVi,
	}
	for in, want := range cases {
		if got := NormalizeLanguage(in); got != want {
			t.Errorf("NormalizeLanguage(%q) = %q, want %q", in, got, want)
		}
	}
}
