package tui2

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// fmtVerb matches every fmt verb a catalog value must keep byte-identical to
// its key: flags / width / precision, the %*dynamic and %[n]indexed forms, and
// any verb letter (%s %d %v %q %t %c %f %x ...). A bare %% has no verb letter
// and is not a placeholder, so it is deliberately not matched (#6235 second
// opinion (4): the earlier pattern knew [sdvqtc] only and skipped the
// backtick-deviation entries entirely).
var fmtVerb = regexp.MustCompile(`%[-+ #0-9.*\[\]]*[a-zA-Z]`)

var backtickSpan = regexp.MustCompile("`[^`]*`")

// langCatalog returns the catalog of a canonical language - the tests' view of
// the registry, which stays unexported. The zero value is nil, and a nil-map
// lookup is false, so English and unknown codes all render verbatim without a
// special case.
func langCatalog(lang string) map[string]string { return catalogs[lang] }

// untranslatedOK lists keys whose value may equal the key in a catalog: a
// label that is already language-neutral. Proofreading kept the product
// terms as-is where the catalog convention says so (ko "diff", ja "LAN
// chat" / "API key"); the other catalogs translate them.
// "%s (%s)" is pure placeholder - "from (kind)", the inbox item title (inbox.go) -
// with no natural-language content, so every catalog renders it as the key.
// "Room" is the product noun of the sidebar's Room block, which every
// catalog keeps (zh: "/room 开启多代理 Room 模式"); the counters and rows
// around it are translated.
// "Alt+R Room" used to be here: the status bar badge that carried it left
// the bar for the sidebar's Room block (owner report 2027-01-02), whose
// "Room" title is the product noun every catalog keeps.
var untranslatedOK = map[string]bool{"Base URL": true, "diff": true, "LAN chat": true, "API key": true, "%s (%s)": true, "Room": true}

// untranslatedOKByLang lists "lang\x00key" pairs whose value may equal the key
// in ONE catalog only, the same shape as backtickDeviations: a product term
// that catalog keeps as the anglicism its own convention already uses while
// every other catalog still translates it. de keeps the product nouns of its
// panel and detail headers (L2b F2 proofreading): "Prompt" / "Prompts",
// "Plugins", "Hooks", "Skills", "Tools", "Checkpoints" and the update
// panel's "Update" list title - their dictionary translations
// ("Eingabeaufforderung", "Einhängepunkte", "Fähigkeiten", "Werkzeuge",
// "Prüfpunkte") were the outliers next to "Prompt-Verlauf", "keine Hooks
// konfiguriert" and "Skills durchsuchen". Keyed per catalog on purpose:
// adding these common nouns to the shared untranslatedOK would stop policing
// them in the other nine catalogs.
var untranslatedOKByLang = map[string]bool{
	"de\x00Prompt": true, "de\x00Prompts": true, "de\x00Plugins": true, "de\x00Hooks": true,
	"de\x00Skills": true, "de\x00Tools": true, "de\x00Checkpoints": true, "de\x00Update": true,
}

// valueEqualsKeyOK reports whether catalog lang may render key k as itself.
func valueEqualsKeyOK(lang, k string) bool {
	return untranslatedOK[k] || untranslatedOKByLang[lang+"\x00"+k]
}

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
			if v == k && !valueEqualsKeyOK(lang, k) {
				t.Errorf("%s: value equals the English key %q (untranslated)", lang, k)
			}
			// A key that ends with a space carries a separator ("X: <detail>"):
			// every catalog keeps it so the detail does not glue to the label. zh
			// is the exception by convention - its full-width colon "：" carries
			// the spacing (#6256 review: a hand-applied vi row lost the space).
			if strings.HasSuffix(k, " ") && lang != "zh" && !strings.HasSuffix(v, " ") {
				t.Errorf("%s: value for %q must keep the key's trailing space: %q", lang, k, v)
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
		if v == k && !valueEqualsKeyOK("zh", k) {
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

// TestTrUILiteralsAreCatalogued: every trUI("literal") call in the package's
// non-test sources - and every wizard tr("literal", "zh") call, whose English
// argument is the catalog key tr looks up first (L2b f3) - names a zh catalog
// key. A literal that is not a key renders English in every language - the
// sixteen that had slipped in (the History title, the compaction / busy
// notices, image-attached, the agents / teams empty states, the IM adapter
// hints, the workspace label) fell back silently because parity checks the
// catalogs against each other, never against the call sites. Non-literal
// arguments (constants such as composerIdlePlaceholder, variables) are pinned
// by their own tests. SetStatusf("literal", n) is held to the same rule (F5):
// its contract is an exact catalog key whose %d verb takes the count, so a
// key the zh catalog lacks renders English in every language - the state the
// two queue-naming lines were in before #6293 review note 7 was fixed.
func TestTrUILiteralsAreCatalogued(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "trUI" && sel.Sel.Name != "tr" && sel.Sel.Name != "SetStatusf") {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			text, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("%s: %v", fset.Position(lit.Pos()), err)
				return true
			}
			if _, ok := zhUIStrings[text]; !ok {
				missing = append(missing, fset.Position(lit.Pos()).String()+" "+sel.Sel.Name+" "+strconv.Quote(text))
			}
			return true
		})
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("trUI / wizard tr / SetStatusf literal is not a catalog key: %s", m)
	}
	if len(missing) > 0 {
		t.Fatalf("%d uncatalogued trUI / wizard tr / SetStatusf literals (add the key to all ten catalogs)", len(missing))
	}
}

// TestSetStatusfKeysAreCataloguedLiterals closes the gap the #6298
// cross-review noted: the literal scan above covers a SetStatusf site whose
// key is a BasicLit and silently skips every other first argument, so a call
// site could pass fmt.Sprintf(...) or a variable and render English in every
// language with nothing RED. SetStatusf's contract is an exact catalog key
// with one %d verb (the count), so nothing else can be right: every call site
// in the package's non-test sources must pass a string literal - or a
// package-level const / var whose declared value resolves to a string literal
// - that every catalog carries and that carries exactly one %d. The scan is an
// AST walk (go/parser + go/ast), so escaped quotes never fool it, and it
// fails when it finds no call site at all (a renamed method must not leave it
// blind). Mutations: wrap a key in fmt.Sprintf(...) or pass a variable ->
// RED naming the site; a key missing from one catalog -> RED naming the
// catalog; a key with two %d -> RED.
func TestSetStatusfKeysAreCataloguedLiterals(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		files = append(files, f)
	}
	// stringConstants resolves every package-level const / var declared as a
	// string literal (or a "+" of literals and of such constants) to its
	// value; the loop runs until it stops finding new ones, so a const built
	// from another const resolves too.
	consts := map[string]string{}
	for changed := true; changed; {
		changed = false
		for _, f := range files {
			for _, decl := range f.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
					continue
				}
				for _, spec := range gen.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
						continue
					}
					if _, done := consts[vs.Names[0].Name]; done {
						continue
					}
					if v, ok := literalString(vs.Values[0], consts); ok {
						consts[vs.Names[0].Name] = v
						changed = true
					}
				}
			}
		}
	}
	sites, bad := 0, 0
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "SetStatusf" {
				return true
			}
			sites++
			pos := fset.Position(call.Pos())
			if len(call.Args) == 0 {
				t.Errorf("%s: SetStatusf called without a key", pos)
				bad++
				return true
			}
			key, ok := literalString(call.Args[0], consts)
			if !ok {
				t.Errorf("%s: SetStatusf key must be a string literal or a string constant, got %s", pos, types.ExprString(call.Args[0]))
				bad++
				return true
			}
			for lang, cat := range catalogs {
				if _, ok := cat[key]; !ok {
					t.Errorf("%s: SetStatusf key %q is missing from the %s catalog", pos, key, lang)
					bad++
				}
			}
			if strings.Count(key, "%d") != 1 {
				t.Errorf("%s: SetStatusf key %q must carry exactly one %%d verb for the count", pos, key)
				bad++
			}
			return true
		})
	}
	if sites == 0 {
		t.Fatal("no SetStatusf call sites found: the scan is blind (method renamed?)")
	}
	if bad > 0 {
		t.Fatalf("%d SetStatusf key problems across %d call sites", bad, sites)
	}
}

// literalString resolves e to a string value when it is a string literal, a
// parenthesised one, a "+" of such, or an identifier declared in known (the
// package-level string constants collected by the scan).
func literalString(e ast.Expr, known map[string]string) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			s, err := strconv.Unquote(x.Value)
			return s, err == nil
		}
	case *ast.ParenExpr:
		return literalString(x.X, known)
	case *ast.Ident:
		if v, ok := known[x.Name]; ok {
			return v, true
		}
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		a, ok := literalString(x.X, known)
		if !ok {
			return "", false
		}
		b, ok := literalString(x.Y, known)
		if !ok {
			return "", false
		}
		return a + b, true
	}
	return "", false
}

// TestCataloguedToastLiteralsAreRouted: a toast is translated at emit time,
// never at draw time (it is a one-shot event, then a history record), so a
// toast("literal") call site whose literal IS a catalog key renders the
// English key in every language - the translation exists, the site just never
// asks for it. Every such site in the package's non-test sources must wrap the
// literal in s.trUI (toast(s.trUI("literal")) or the fmt.Sprintf(s.trUI(
// "literal"), ...) form). Sites whose literal is not a catalog key yet are a
// different class - they need translations first - and are not this pin's
// business. Mutations: revert one wrap -> RED naming the site.
func TestCataloguedToastLiteralsAreRouted(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var missing []string
	routed := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "toast" || len(call.Args) == 0 {
				return true
			}
			arg := call.Args[0]
			if lit, ok := literalString(arg, nil); ok {
				if _, isKey := zhUIStrings[lit]; isKey {
					missing = append(missing, fset.Position(arg.Pos()).String()+" toast "+strconv.Quote(lit))
				}
				return true
			}
			// A call: s.trUI("literal") or fmt.Sprintf(s.trUI("literal"), ...).
			for depth := 0; depth < 2; depth++ {
				inner, ok := arg.(*ast.CallExpr)
				if !ok || len(inner.Args) == 0 {
					break
				}
				if fn, ok := inner.Fun.(*ast.SelectorExpr); ok && fn.Sel.Name == "trUI" {
					routed++
					return true
				}
				arg = inner.Args[0]
			}
			return true
		})
	}
	sort.Strings(missing)
	for _, m := range missing {
		t.Errorf("toast renders a catalog key verbatim (wrap it in s.trUI): %s", m)
	}
	if len(missing) > 0 {
		t.Fatalf("%d toast sites render a catalogued literal untranslated", len(missing))
	}
	if routed == 0 {
		t.Fatal("no toast(s.trUI(...)) sites found: the scan is blind")
	}
}

// TestCatalogRegistry pins the registry itself: the canonical codes are the
// keys, every catalog language is registered with a complete catalog and none
// is missing from catalogLanguages(), and lookups for English / unknown codes
// are nil (safe to index). A language dropped from the registry (or registered
// with an empty map) fails here as well as in TestRegisteredCatalogsAreFilled.
func TestCatalogRegistry(t *testing.T) {
	if len(catalogs) != len(catalogLanguages())+1 {
		t.Errorf("catalogs has %d entries, catalogLanguages()+zh has %d: keep the helper in step with the registry", len(catalogs), len(catalogLanguages())+1)
	}
	if langCatalog("zh") == nil {
		t.Error("langCatalog(zh) = nil, want the zh reference catalog")
	}
	for _, lang := range catalogLanguages() {
		cat := langCatalog(lang)
		if cat == nil {
			t.Errorf("langCatalog(%q) = nil, want a registered catalog", lang)
		} else if len(cat) != len(zhUIStrings) {
			t.Errorf("langCatalog(%q) has %d entries, zh has %d", lang, len(cat), len(zhUIStrings))
		}
	}
	for _, lang := range []string{"en", "", "klingon", "zh-CN"} {
		if cat := langCatalog(lang); cat != nil {
			t.Errorf("langCatalog(%q) = %d entries, want nil (English renders verbatim)", lang, len(cat))
		}
	}
	// Every code CanonicalLanguage returns must be a registry key: that is
	// what keeps cfg.Language always renderable.
	for _, code := range []string{"zh", "zh-CN", "zh-TW", "zh-hk", "tw", "ja", "ja-jp", "ko", "ko-kr", "japanese", "korean",
		"es", "es-ES", "spanish", "fr", "fr-fr", "french", "de", "de-DE", "german", "ru", "ru-RU", "russian", "pt", "pt-BR", "pt-PT", "portuguese", "vi", "vi-VN", "vietnamese"} {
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
	for lang, want := range map[string]bool{"zh": true, "zh-TW": true, "en": false, "ja": false, "ko": false, "es": false, "fr": false, "de": false, "ru": false, "pt": false, "vi": false, "": false} {
		if got := zhFamily(lang); got != want {
			t.Errorf("zhFamily(%q) = %v, want %v", lang, got, want)
		}
	}
	// The shared zh prose sources follow the family: zh-TW reads the zh help
	// document; every other catalog language falls back to the English prose.
	if helpDocumentFor("zh-TW") != helpTextZH || helpDocumentFor("zh") != helpTextZH {
		t.Error("zh family must render the zh help document")
	}
	if helpDocumentFor("en") != helpText {
		t.Error("en must render the English help document")
	}
	for _, lang := range catalogLanguages() {
		if lang == "zh-TW" {
			continue
		}
		if helpDocumentFor(lang) != helpText {
			t.Errorf("%s must render the English help document", lang)
		}
	}
}

// catalogLanguages is every registered catalog language except the zh
// reference. Tests that pin the registry or render chrome iterate it, so a
// new catalog cannot be forgotten (TestCatalogRegistry checks the length).
func catalogLanguages() []string {
	return []string{"zh-TW", "ja", "ko", "es", "fr", "de", "ru", "pt", "vi"}
}

// TestTrUILangPassThrough: a language without a catalog (English, unknown)
// returns the key verbatim; every catalog language resolves through the
// registry (the parity test pins the key set, this pins the lookup).
func TestTrUILangPassThrough(t *testing.T) {
	var sh *Shell
	if got := sh.trUI("Ready"); got != "Ready" {
		t.Errorf("nil shell trUI = %q", got)
	}
	for _, lang := range []string{"en", "", "klingon", "zh-CN"} {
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
	for _, lang := range catalogLanguages() {
		want := langCatalog(lang)["Ready"]
		if want == "" || want == "Ready" {
			t.Errorf("%s catalog has no translation for Ready: %q", lang, want)
		}
		if got := trUILang(lang, "Ready"); got != want {
			t.Errorf("trUILang(%q, Ready) = %q, want %q", lang, got, want)
		}
	}
}

// TestRegisteredCatalogsAreFilled: every non-zh catalog is complete. The
// parity test alone also passes on an empty catalog (it skips it), so an
// empty or missing catalog is a failure here: a language dropped from the
// registry, or registered with an empty map before its translation lands.
func TestRegisteredCatalogsAreFilled(t *testing.T) {
	for _, lang := range catalogLanguages() {
		if len(catalogs[lang]) < len(zhUIStrings) {
			t.Errorf("%s catalog has %d entries, zh has %d", lang, len(catalogs[lang]), len(zhUIStrings))
		}
	}
}

// TestCatalogValuesAreNFC: every catalog value is precomposed (no combining
// diacritical marks U+0300-U+036F - the NFD form a model can emit for fr / vi)
// and carries no non-breaking or typographic spaces: the catalogs must be
// byte-stable and the width / whole-word checks assume plain ASCII spaces.
func TestCatalogValuesAreNFC(t *testing.T) {
	all := map[string]map[string]string{"zh": zhUIStrings}
	for _, lang := range catalogLanguages() {
		all[lang] = langCatalog(lang)
	}
	for lang, cat := range all {
		for k, v := range cat {
			for _, r := range v {
				if r >= 0x0300 && r <= 0x036F {
					t.Errorf("%s: combining mark U+%04X in %q (not NFC) for key %q", lang, r, v, k)
					break
				}
				if r == 0x00A0 || (r >= 0x2000 && r <= 0x200A) || r == 0x202F || r == 0x205F {
					t.Errorf("%s: exotic space U+%04X in %q for key %q (use a plain space)", lang, r, v, k)
					break
				}
			}
		}
	}
}

// leadingSpace is the run of whitespace at the start of s (every rune
// unicode.IsSpace accepts) and trailingSpace the run at its end; "" when the
// edge is not whitespace. The edge-space pin compares a value's runs with
// its key's, so an indent's width is pinned too, not only its presence.
func leadingSpace(s string) string {
	return s[:len(s)-len(strings.TrimLeftFunc(s, unicode.IsSpace))]
}

func trailingSpace(s string) string {
	return s[len(strings.TrimRightFunc(s, unicode.IsSpace)):]
}

// TestCatalogValuesHaveNoEdgeSpaces pins both edges of every catalog value in
// all ten catalogs: the whitespace run a value starts with must be exactly
// its key's, and the run it ends with must be nothing or the key's. Until
// this check a value with a plain ASCII space glued to an edge passed every
// test (#6279 review note 4): the parity test's trailing-space rule fires
// only when the KEY ends in a space, and TestCatalogValuesAreNFC only flags
// the exotic spaces. The keys that carry an edge space are conventions every
// catalog - English included, which renders the key - keeps, so they pass by
// construction and need no allowlist: a key ending in " " is a separator the
// call site concatenates a detail onto ("Changes to " + path in dialogs.go,
// "The image could not be read: " + reason in shell.go; zh is exempt from
// KEEPING it, see the parity test, but a zh value that keeps it is no
// offence), and a key starting with "  " - or with a space and the U+00B7
// status separator - is a LAN-chat receipt row's indent
// (cmd/ggcode/tui2_lan_notices.go) or a status-bar segment separator
// (inbox.go, im_panel.go). No "lang\x00key" exception exists: when the check
// landed, all 178 ASCII edge-space pairs in the ten catalogs were those two
// conventions and none was stray - nothing to fix, nothing to allowlist. A
// value that ever needs an edge space its key lacks is a value to fix (move
// the space into the call site's format string), not an entry to add.
//
// "Space" is wider than U+0020 on purpose. TestCatalogValuesAreNFC forbids
// U+00A0, U+2000-U+200A, U+202F and U+205F anywhere in a value; what it
// leaves is U+3000 (the full-width space - the same typo class at the edge
// of a zh or ja value; none in the catalogs today) and the control
// characters, of which only the "\n\n%d of %d pending" key carries one at an
// edge, and its values keep the key's "\n\n" in all ten catalogs. A trailing
// newline or a U+3000 indent the key does not have is RED here as well. A
// control character in the INTERIOR of a value is the sibling pin's job
// (TestCatalogValuesHaveNoStrayControlChars).
func TestCatalogValuesHaveNoEdgeSpaces(t *testing.T) {
	all := map[string]map[string]string{"zh": zhUIStrings}
	for _, lang := range catalogLanguages() {
		all[lang] = langCatalog(lang)
	}
	for lang, cat := range all {
		for k, v := range cat {
			if got, want := leadingSpace(v), leadingSpace(k); got != want {
				t.Errorf("%s: value for %q starts with %q, want the key's leading %q: %q", lang, k, got, want, v)
			}
			if got := trailingSpace(v); got != "" && got != trailingSpace(k) {
				t.Errorf("%s: value for %q ends with %q, which the key does not carry: %q", lang, k, got, v)
			}
		}
	}
}

// TestCatalogValuesHaveNoStrayControlChars pins the interior of every catalog
// value in all ten catalogs: a control character may appear in a value only
// when its key carries the same one. The edge-space pin above sees a control
// character only at an edge (as a whitespace run); a newline INSIDE a value
// whose key has none passed every test (#6285 cross-review note: a line break
// typed into a translation splits a one-line label into two, and the parity
// tests compare verbs and backticks, never layout). The rule is keyed on the
// key because the key is the English text every catalog renders verbatim:
// six keys carry "\n" on purpose (the /mem help block, the AGENTS.md and
// HOME-directory dialogs, the ask-agent and update notices, and the
// "\n\n%d of %d pending" line - 18 newline runes per catalog) and every
// translation keeps the key's line structure: when this pin landed all 180
// "\n" in the ten catalogs were those six keys' and nothing was stray, so no
// allowlist exists, exactly like the edge-space pin.
//
// Scope: every rune unicode.IsControl accepts, not only "\n" and "\r". A
// lone "\r" is the CRLF-paste typo (a terminal treats it as "return to column
// zero", which overwrites the line's start), and the rest of C0, DEL and C1
// (ESC, BEL, BS, a tab whose width every terminal renders differently) are
// never layout in a UI label - in a terminal they are an injection vector.
// None is in the catalogs today; the one rule "the key must carry it" keeps
// the check to the typo class without a per-character list, and a value that
// ever needs a control character its key lacks is a value to fix (move it
// into the call site's format string), not an entry to allow.
//
// F5 (#6292 cross-review): for "\n" the COUNT is pinned too, against the
// key's. The presence rule let a translation re-wrap a help block into a
// different number of lines, or drop one, unnoticed; the census at the F5
// base (cd1aaf78d) found every one of the six multi-line keys keeping its
// key's count in all ten catalogs - 6, 3, 3, 2, 2 and 2 newlines, 18 per
// catalog, 180 across the ten - and no stray newline under a single-line
// key, so the count is already the contract every catalog honours and is
// pinned as one. Every other control character keeps the presence rule:
// none is in the catalogs, so there is nothing to count. Mutations: add a
// "\n" inside a multi-line value, or drop one -> RED naming lang / key with
// both counts; the "\n\n%d of %d pending" values (2 each) stay GREEN.
func TestCatalogValuesHaveNoStrayControlChars(t *testing.T) {
	all := map[string]map[string]string{"zh": zhUIStrings}
	for _, lang := range catalogLanguages() {
		all[lang] = langCatalog(lang)
	}
	for lang, cat := range all {
		for k, v := range cat {
			for _, r := range v {
				if unicode.IsControl(r) && !strings.ContainsRune(k, r) {
					t.Errorf("%s: value for %q carries control char %q the key does not: %q", lang, k, string(r), v)
					break
				}
			}
			if got, want := strings.Count(v, "\n"), strings.Count(k, "\n"); got != want {
				t.Errorf("%s: value for %q has %d newlines, want the key's %d: %q", lang, k, got, want, v)
			}
		}
	}
}
