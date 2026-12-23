package tui2

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// fmtVerb matches the fmt verbs a catalog value must keep byte-identical to
// its key (%s %d %v %q %t %c, with flags/width/precision).
var fmtVerb = regexp.MustCompile(`%[-+ #0-9.]*[sdvqtc]`)

var backtickSpan = regexp.MustCompile("`[^`]*`")

// untranslatedOK lists keys whose value may equal the key in a catalog: a
// label that is already language-neutral. Proofreading kept the product
// terms as-is where the catalog convention says so (ko "diff", ja "LAN
// chat" / "API key"); the other catalogs translate them.
var untranslatedOK = map[string]bool{"Base URL": true, "diff": true, "LAN chat": true, "API key": true}

// backtickDeviations lists "lang\x00key" pairs whose value legitimately drops
// the key's backticked spans. zh predates the parity rule: its session-lock
// message names the commands without backticks and stays byte-identical (L1
// moves the zh catalog verbatim); every other catalog keeps the spans.
var backtickDeviations = map[string]bool{
	"zh\x00Locked by a SUSPENDED instance (PID %d): `fg` in its terminal or `kill -CONT %d` to resume it, `kill -KILL %d` to stop it": true,
}

// placeholdersMatch reports whether val carries the same multiset of fmt verbs
// as key (type-safe under reordering) and the same backticked spans.
func placeholdersMatch(key, val string) bool {
	a, b := fmtVerb.FindAllString(key, -1), fmtVerb.FindAllString(val, -1)
	sort.Strings(a)
	sort.Strings(b)
	if strings.Join(a, "\x00") != strings.Join(b, "\x00") {
		return false
	}
	x, y := backtickSpan.FindAllString(key, -1), backtickSpan.FindAllString(val, -1)
	if strings.Join(x, "\x00") != strings.Join(y, "\x00") {
		return false
	}
	return true
}

// TestCatalogKeyParity is the L1 contract: every registered non-empty catalog
// carries EXACTLY the key set of the zh catalog (no missing, no extra), no
// empty values, and placeholders / backticked identifiers byte-identical to
// the key. An empty catalog (a language registered before its translation
// lands) is skipped; TestRegisteredCatalogsAreFilled in the catalog commit
// requires the shipped ones to be non-empty.
func TestCatalogKeyParity(t *testing.T) {
	if len(zhUIStrings) == 0 {
		t.Fatal("zhUIStrings is empty")
	}
	for lang, cat := range catalogs {
		if len(cat) == 0 {
			t.Logf("%s: catalog is empty (registered, translation pending)", lang)
			continue
		}
		if len(cat) != len(zhUIStrings) {
			t.Errorf("%s: %d keys, zh has %d", lang, len(cat), len(zhUIStrings))
		}
		for k, v := range cat {
			if _, ok := zhUIStrings[k]; !ok {
				t.Errorf("%s: extra key %q", lang, k)
			}
			if strings.TrimSpace(v) == "" {
				t.Errorf("%s: empty value for %q", lang, k)
			}
			if v == k && !untranslatedOK[k] {
				t.Errorf("%s: value equals the English key %q (untranslated)", lang, k)
			}
			if !backtickDeviations[lang+"\x00"+k] && !placeholdersMatch(k, v) {
				t.Errorf("%s: placeholders differ for %q: %q", lang, k, v)
			}
		}
		for k := range zhUIStrings {
			if _, ok := cat[k]; !ok {
				t.Errorf("%s: missing %q", lang, k)
			}
		}
	}
	// zh itself is held to the verb rule (its one backtick deviation is
	// allowlisted above), so a zh edit can never drift from its own keys.
	for k, v := range zhUIStrings {
		if v == k && !untranslatedOK[k] {
			t.Errorf("zh: value equals the English key %q", k)
		}
		if !backtickDeviations["zh\x00"+k] && !placeholdersMatch(k, v) {
			t.Errorf("zh: placeholders differ for %q: %q", k, v)
		}
	}
}

// TestCatalogRegistry pins the registry itself: the canonical codes are the
// keys, pending languages ship no catalog before L2, and lookups for
// English / unknown codes are nil (safe to index).
func TestCatalogRegistry(t *testing.T) {
	for _, lang := range []string{"zh", "zh-TW", "ja", "ko"} {
		if cat := langCatalog(lang); cat == nil {
			t.Errorf("langCatalog(%q) = nil, want a registered catalog", lang)
		}
	}
	for lang := range pendingLanguages {
		if _, ok := catalogs[lang]; ok {
			t.Errorf("pending language %q must not ship a catalog before L2", lang)
		}
		if cat := langCatalog(lang); cat != nil {
			t.Errorf("langCatalog(%q) = %d entries, want nil", lang, len(cat))
		}
	}
	for _, lang := range []string{"en", "", "klingon", "zh-CN"} {
		if cat := langCatalog(lang); cat != nil {
			t.Errorf("langCatalog(%q) = %d entries, want nil (English renders verbatim)", lang, len(cat))
		}
	}
	// Every code CanonicalLanguage returns must be a registry key: that is
	// what keeps cfg.Language always renderable.
	for _, code := range []string{"zh", "zh-CN", "zh-TW", "zh-hk", "tw", "ja", "ja-jp", "ko", "ko-kr", "japanese", "korean"} {
		canon, ok := CanonicalLanguage(code)
		if !ok {
			t.Fatalf("CanonicalLanguage(%q) rejected", code)
		}
		if canon != "en" {
			if _, ok := catalogs[canon]; !ok {
				t.Errorf("CanonicalLanguage(%q) = %q, which has no catalog", code, canon)
			}
		}
	}
}

func TestZhFamily(t *testing.T) {
	for lang, want := range map[string]bool{"zh": true, "zh-TW": true, "en": false, "ja": false, "ko": false, "": false} {
		if got := zhFamily(lang); got != want {
			t.Errorf("zhFamily(%q) = %v, want %v", lang, got, want)
		}
	}
	// The shared zh prose sources follow the family: zh-TW reads the zh help
	// document; ja/ko fall back to the English prose.
	if helpDocumentFor("zh-TW") != helpTextZH || helpDocumentFor("zh") != helpTextZH {
		t.Error("zh family must render the zh help document")
	}
	if helpDocumentFor("ja") != helpText || helpDocumentFor("ko") != helpText || helpDocumentFor("en") != helpText {
		t.Error("ja/ko/en must render the English help document")
	}
}

// TestTrUILangPassThrough: a language without a catalog (English, pending,
// unknown) returns the key verbatim; zh-TW/ja/ko resolve through the registry
// once their catalogs land (the catalog commit pins the rendered labels).
func TestTrUILangPassThrough(t *testing.T) {
	var sh *Shell
	if got := sh.trUI("Ready"); got != "Ready" {
		t.Errorf("nil shell trUI = %q", got)
	}
	for _, lang := range []string{"en", "fr", "", "klingon", "zh-CN"} {
		if got := trUILang(lang, "Ready"); got != "Ready" {
			t.Errorf("trUILang(%q, Ready) = %q, want the key", lang, got)
		}
	}
	if got := trUILang("zh", "Ready"); got != "就绪" {
		t.Errorf("trUILang(zh, Ready) = %q", got)
	}
	if got := trUILang("zh", "not a key"); got != "not a key" {
		t.Errorf("trUILang(zh, unknown) = %q", got)
	}
}

// TestRegisteredCatalogsAreFilled: the three L1 catalogs are complete. The
// parity test alone also passes on an empty registry, so an empty or missing
// catalog is a failure here.
func TestRegisteredCatalogsAreFilled(t *testing.T) {
	for _, lang := range []string{"zh-TW", "ja", "ko"} {
		if len(catalogs[lang]) < len(zhUIStrings) {
			t.Fatalf("%s catalog has %d entries, zh has %d", lang, len(catalogs[lang]), len(zhUIStrings))
		}
	}
}
