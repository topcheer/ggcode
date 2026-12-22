package main

import (
	"github.com/topcheer/ggcode/internal/uilang"
	"sort"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

func TestPlainCatalogKeyParity(t *testing.T) {
	en := plainCatalogs[uilang.LangEnglish]
	zh := plainCatalogs[uilang.LangZhCN]
	if len(en) == 0 || len(zh) == 0 {
		t.Fatalf("catalogs must be non-empty (en=%d zh=%d)", len(en), len(zh))
	}
	enKeys := make([]string, 0, len(en))
	for k := range en {
		enKeys = append(enKeys, k)
	}
	sort.Strings(enKeys)
	for _, k := range enKeys {
		if _, ok := zh[k]; !ok {
			t.Errorf("key %q missing from zh-CN catalog", k)
		}
	}
	for k := range zh {
		if _, ok := en[k]; !ok {
			t.Errorf("key %q missing from en catalog", k)
		}
	}
}

func TestPlainTrFallback(t *testing.T) {
	if got := plainTr(uilang.LangEnglish, "banner"); got == "" || got == "banner" {
		t.Errorf("en lookup failed: %q", got)
	}
	if got := plainTr(uilang.LangZhCN, "banner"); got == "" || got == "banner" {
		t.Errorf("zh lookup failed: %q", got)
	}

	if got := plainTr(uilang.Language("fr"), "banner"); got != plainTr(uilang.LangEnglish, "banner") {
		t.Errorf("unsupported language must fall back to en, got %q", got)
	}

	if got := plainTr(uilang.LangEnglish, "no.such.key"); got != "no.such.key" {
		t.Errorf("unknown key must echo the key, got %q", got)
	}
}

func TestPlainLangFromConfig(t *testing.T) {
	if got := plainLangFromConfig(""); got != uilang.LangEnglish {
		t.Errorf("empty config language = %q, want en", got)
	}
	if got := plainLangFromConfig("zh_CN.UTF-8"); got != uilang.LangZhCN {
		t.Errorf("POSIX locale zh_CN.UTF-8 = %q, want zh-CN", got)
	}
	if got := plainLangFromConfig("en"); got != uilang.LangEnglish {
		t.Errorf("en = %q, want en", got)
	}
}

func TestCfgLangNilSafe(t *testing.T) {
	if got := cfgLang(nil); got != "" {
		t.Errorf("cfgLang(nil) = %q, want empty", got)
	}
	if got := cfgLang(&config.Config{Language: "zh-CN"}); got != "zh-CN" {
		t.Errorf("cfgLang = %q, want zh-CN", got)
	}
}
