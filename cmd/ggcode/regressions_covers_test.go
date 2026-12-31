// covers regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/uilang"
)

// ---- from zz_issue4752_test.go ----

func TestIssue4752_SwitchHintUsesEndpointName(t *testing.T) {
	prev := plainLang
	plainLang = uilang.LangEnglish
	t.Cleanup(func() { plainLang = prev })
	h := switchHint("myep")
	if !strings.Contains(h, "/endpoint myep") {
		t.Fatalf("hint must reference the endpoint name, got %q", h)
	}
	if strings.Contains(h, "gpt") {
		t.Fatalf("hint must not leak model ids, got %q", h)
	}

	if h != plainTr(uilang.LangEnglish, "add.switchhint")+"myep" {
		t.Fatalf("hint must be catalog-based, got %q", h)
	}
	if switchHint("") != "" {
		t.Fatal("empty name must yield no hint")
	}
}

func TestIssue4752_CatalogCoversWiredKeys(t *testing.T) {
	keys := []string{
		"switch.ok", "flags.bad", "add.req", "add.proto", "add.novendor",
		"add.duplicate", "add.ok", "add.savefail", "add.switchhint",
		"list.more", "models.discovered", "models.none", "models.nodiscovery",
		"resolve.failed", "setkey.req", "setkey.noactive", "setkey.nofound",
		"setkey.ok", "setkey.savefail", "addmodel.req", "addmodel.noactive",
		"addmodel.nofound", "addmodel.duplicate", "addmodel.ok",
		"addmodel.savefail",
	}
	for _, lang := range []uilang.Language{uilang.LangEnglish, uilang.LangZhCN} {
		cat, ok := plainCatalogs[lang]
		if !ok {
			t.Fatalf("catalog missing for %v", lang)
		}
		for _, k := range keys {
			if v, ok := cat[k]; !ok || strings.TrimSpace(v) == "" {
				t.Fatalf("%v catalog missing/empty key %q", lang, k)
			}
		}
	}
}

func TestIssue4752_FormatVerbsPreserved(t *testing.T) {
	for _, lang := range []uilang.Language{uilang.LangEnglish, uilang.LangZhCN} {
		if got := strings.Count(plainTr(lang, "add.ok"), "%q"); got != 2 {
			t.Fatalf("%v add.ok must have two %%q verbs, got %d", lang, got)
		}
		if got := strings.Count(plainTr(lang, "addmodel.ok"), "%q"); got != 2 {
			t.Fatalf("%v addmodel.ok must have two %%q verbs, got %d", lang, got)
		}
		if !strings.Contains(plainTr(lang, "addmodel.ok"), "%s") {
			t.Fatalf("%v addmodel.ok must keep its %%s verb", lang)
		}
	}
}

// ---- from zz_issue4986_test.go ----

func TestIssue4986IMWhitelistCoversRuntimePlatforms(t *testing.T) {
	rejectedByOldWhitelist := []string{
		"wecom", "matrix", "signal", "irc", "wechat", "whatsapp", "mattermost", "nostr",
	}
	for _, p := range rejectedByOldWhitelist {
		got, err := imValidatePlatform(p)
		if err != nil {
			t.Fatalf("platform %q rejected by CLI whitelist but supported by runtime: %v", p, err)
		}
		if got != p {
			t.Fatalf("platform %q normalized to %q, want identity", p, got)
		}
	}
}

func TestIssue4986IMWhitelistKeepsOriginalSeven(t *testing.T) {
	for _, p := range []string{"qq", "telegram", "feishu", "dingtalk", "discord", "slack", "privateclaw"} {
		got, err := imValidatePlatform(p)
		if err != nil {
			t.Fatalf("original platform %q unexpectedly rejected: %v", p, err)
		}
		if got != p {
			t.Fatalf("platform %q normalized to %q, want identity", p, got)
		}
	}
}

func TestIssue4986IMWhitelistCaseInsensitiveAndUnknownStillRejected(t *testing.T) {
	got, err := imValidatePlatform("WeCom")
	if err != nil || got != "wecom" {
		t.Fatalf("case-insensitive match failed: got %q err %v", got, err)
	}
	if _, err := imValidatePlatform("definitely-not-a-platform"); err == nil {
		t.Fatal("unknown platform unexpectedly accepted")
	}
}
