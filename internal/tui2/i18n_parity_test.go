package tui2

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// fmtVerb matches every fmt verb a catalog value must keep byte-identical to
// its key: flags / width / precision, the %*dynamic and %[n]indexed forms, and
// any verb letter (%s %d %v %q %t %c %f %x ...). A bare %% has no verb letter
// and is not a placeholder, so it is deliberately not matched (#6235 second
// opinion (4): the earlier pattern knew [sdvqtc] only and skipped the
// backtick-deviation entries entirely).
var fmtVerb = regexp.MustCompile(`%[-+ #0-9.*\[\]]*[a-zA-Z]`)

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

// verbsMatch reports whether key and val carry the same multiset of fmt verbs
// (type-safe under reordering).
func verbsMatch(key, val string) bool {
	a, b := fmtVerb.FindAllString(key, -1), fmtVerb.FindAllString(val, -1)
	sort.Strings(a)
	sort.Strings(b)
	return strings.Join(a, "\x00") == strings.Join(b, "\x00")
}

// backticksMatch reports whether key and val carry the same backticked
// identifier spans.
func backticksMatch(key, val string) bool {
	x, y := backtickSpan.FindAllString(key, -1), backtickSpan.FindAllString(val, -1)
	return strings.Join(x, "\x00") == strings.Join(y, "\x00")
}

// placeholdersMatch is both checks; a backtick deviation (backtickDeviations)
// skips only backticksMatch, never the verb rule.
func placeholdersMatch(key, val string) bool {
	return verbsMatch(key, val) && backticksMatch(key, val)
}

// TestFmtVerbCoversFloatHexAndIndexedVerbs pins the verb pattern itself: %f,
// %x, %-8s, %+.2f, %*d and %[1]s are placeholders, a bare %% is not; a
// reordering of the same verbs matches and a changed verb does not.
func TestFmtVerbCoversFloatHexAndIndexedVerbs(t *testing.T) {
	for s, want := range map[string]string{
		"cost %f and %x":    "%f\x00%x",
		"%[1]s then %[2]d":  "%[1]s\x00%[2]d",
		"%s %d %v %q %t %c": "%s\x00%d\x00%v\x00%q\x00%t\x00%c",
		"%-8s %+.2f %*d":    "%-8s\x00%+.2f\x00%*d",
		"100%% (done) %s":   "%s",
		"no verbs here":     "",
		// Any verb letter, in prose too (#6248 review item 5, informational):
		// fmt itself would read "50%off" as the verb %o - and "100% done" as
		// the verb % d (the space is a fmt flag) - in an Sprintf call, so
		// parity counts them on the key and on every translation alike. A
		// translation that rewrites "50%off" as "50 % off" is (correctly)
		// flagged as a placeholder difference. Pinned so a future narrowing
		// to a fixed verb set is a deliberate decision, not an accident.
		"50%off today":    "%o",
		"100% done %s":    "% d\x00%s",
		"50%off %d items": "%o\x00%d",
	} {
		if got := strings.Join(fmtVerb.FindAllString(s, -1), "\x00"); got != want {
			t.Errorf("fmtVerb(%q) = %q, want %q", s, got, want)
		}
	}
	if !verbsMatch("%[1]s/%[2]d", "%[2]d de %[1]s") {
		t.Error("reordered indexed verbs must match")
	}
	if verbsMatch("%f", "%d") || verbsMatch("%s %s", "%s") {
		t.Error("a changed verb multiset must not match")
	}
	if !backticksMatch("run `git` now", "execute `git` now") || backticksMatch("run `git` now", "run git now") {
		t.Error("backticksMatch must compare the backticked spans only")
	}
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
			if !verbsMatch(k, v) {
				t.Errorf("%s: fmt verbs differ for %q: %q", lang, k, v)
			}
			if !backtickDeviations[lang+"\x00"+k] && !backticksMatch(k, v) {
				t.Errorf("%s: backticked spans differ for %q: %q", lang, k, v)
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
		if !verbsMatch(k, v) {
			t.Errorf("zh: fmt verbs differ for %q: %q", k, v)
		}
		if !backtickDeviations["zh\x00"+k] && !backticksMatch(k, v) {
			t.Errorf("zh: backticked spans differ for %q: %q", k, v)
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
