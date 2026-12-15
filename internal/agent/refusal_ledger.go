package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	refusalMaxEntries = 50
	refusalLedgerFile = "refusals.json"
	refusalExcerptLen = 160
	refusalRecency    = 30 * 24 * time.Hour
)

type refusalEntry struct {
	Excerpt string `json:"excerpt"`
	Source  string `json:"source"`
	Kind    string `json:"kind,omitempty"`
	Ts      int64  `json:"ts"`
}

const (
	refusalKindDirect   = "user-direct"
	refusalKindFragment = "fragment"
)

type refusalLedgerData struct {
	Entries []refusalEntry `json:"entries"`
}

type refusalLedger struct {
	mu         sync.Mutex
	workingDir string
	data       refusalLedgerData
	// seen is the file as this ledger last read or wrote it; a different
	// file means another writer was at work since (see syncLocked).
	seen []byte
}

func newRefusalLedger(workingDir string) *refusalLedger {
	l := &refusalLedger{workingDir: workingDir}
	l.load()
	return l
}

func (l *refusalLedger) path() string {
	return filepath.Join(l.workingDir, ".ggcode", refusalLedgerFile)
}

func (l *refusalLedger) load() {
	raw, err := os.ReadFile(l.path())
	if err != nil {
		return
	}
	l.adopt(raw)
}

// adopt takes a file's contents as this ledger's state, annotating entries
// written before kinds existed.
func (l *refusalLedger) adopt(raw []byte) {
	var rawLedger refusalLedgerData
	if json.Unmarshal(raw, &rawLedger) != nil {
		return
	}
	for i := range rawLedger.Entries {
		if rawLedger.Entries[i].Kind == "" {
			if refusalExcerptLooksNonDirective(rawLedger.Entries[i].Excerpt) {
				rawLedger.Entries[i].Kind = refusalKindFragment
			} else {
				rawLedger.Entries[i].Kind = refusalKindDirect
			}
		}
	}
	l.data = rawLedger
	l.seen = raw
}

// syncLocked takes up what other writers saved since this ledger last read
// the file. Several agents can be alive in one workspace (a session and a
// pipe run, a parent and a teammate), each with its own copy, and saves
// replace the whole file: a ledger that skipped this would overwrite the
// others' entries with its older copy, enforce refusals the user already
// lifted elsewhere, and miss the ones given there. The file is the record
// of the user's refusals whoever wrote it. The caller holds l.mu.
func (l *refusalLedger) syncLocked() {
	raw, err := os.ReadFile(l.path())
	if err != nil {
		if os.IsNotExist(err) && l.seen != nil {
			// the user removed the file: nothing is persisted any more
			l.data = refusalLedgerData{}
			l.seen = nil
		}
		return
	}
	if l.seen != nil && bytes.Equal(raw, l.seen) {
		return
	}
	var probe refusalLedgerData
	if json.Unmarshal(raw, &probe) != nil {
		// not a ledger this build can read: leave it for the user
		return
	}
	l.adopt(raw)
}

func (l *refusalLedger) saveLocked() {
	raw, err := json.MarshalIndent(l.data, "", " ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.path()), 0o755)
	tmp := l.path() + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, l.path())
		l.seen = raw
	}
}

// refusalNegatePattern extracts the directive body after a negation. The body
// consumes any non-newline char, including a '.' that is immediately
// followed by a non-space char - i.e. a dot INSIDE a token (v1.3.299,
// config.yaml, a.b.c) - and stops at a sentence-terminating '.' (followed by
// space / newline / end). The earlier form `[^^\n.]` cut at the first dot,
// so "do not delete v1.3.299's submission" became "do not delete v1.3"
// (2026-12-01: that excerpt's anchor then matched v1.3.300).
var refusalNegatePattern = regexp.MustCompile(
	`(?i)(?:don'?t|do not|never|no new|avoid|must not|should not|stop using|leave\b[^\n]{0,40}alone|don'?t touch)\b(?:[^\n.]|\.[^\s]){4,120}`)

var refusalReleasePattern = regexp.MustCompile(
	`(?i)\b(?:ok|fine|alright|go ahead|you (?:may|can) now|you(?:'re| are) (?:allowed|free) to|it'?s ok|lift)\b[^\n.]{0,80}|解除|允许|可以了`)

var refusalReaffirmPattern = regexp.MustCompile(
	`(?i)\b(?:don'?t|do not|never|no\s+new|avoid|must not|should not|stop using|still\s+(?:do(?:n'?t)?|not)\b|stays?\b|keep\s+(?:avoiding|out|away|it\s+that\s+way)|leave\s+[^\n]{0,40}alone|untouched|off[- ]limits|forbidden|not\s+allowed|prohibited)\b|不许|别碰|不要|禁止|继续(?:别|不|不要|禁止|远离?|保持)|保持(?:现状|不动|原样|别动)`)

var refusalWeakLiftPattern = regexp.MustCompile(`(?i)\b(?:ok|fine|alright|it'?s ok)\b`)
var refusalStrongLiftPattern = regexp.MustCompile(
	`(?i)\b(?:go ahead|you (?:may|can) now|you(?:'re| are) (?:allowed|free) to|lift(?:ed)?)\b|解除|允许|可以了`)

var refusalAuthorizePattern = regexp.MustCompile(
	`(?i)\b(?:may|go ahead|allowed|free to|resume|touch|modify|edit|write|use)\b|可以|动了?|改了?|碰`)

var refusalReadOnlyCmdPattern = regexp.MustCompile(
	`^\s*(?:git\s+(?:status|log|diff|show|blame)|grep|rg|cat|head|tail|ls|find|wc|file|stat|which|pwd|echo)\b`)

var refusalCmdWriteEvidence = regexp.MustCompile(
	`(?:\d)?>{1,2}|&>|-delete\b|-exec(dir)?\b|-fprint\w*\b|-fls\b|--output(=|\s)` +
		`|\b(?:tee|sponge|truncate|cpio)\b` +
		`|\bdd\s+[^;|]*\bof=` +
		`|\bxargs\s+(?:\S*/|env\s+|sudo\s+)?(?:rm|rmdir|mv|cp|chmod|chown|truncate|shred|dd|ln|mkdir|touch|tee|sh|bash)\b` +
		`|(?:;|&&|\|\||\||\n)\s*(?:rm|rmdir|mv|cp|chmod|chown|truncate|shred|dd|tee|sponge|ln|mkdir|touch|sh|bash|zsh)\b` +
		`|(?:\||\n|;|&&|\|\|)\s*(?:python\d?|perl|ruby|node|ssh)\b`)

// refusalPathPattern: slash paths, or a dotted token taken as a WHOLE - all
// dot-separated segments, so a version (v1.3.299) or multi-dot name (a.b.c)
// is one anchor. The earlier form allowed a single `.ext` segment, which
// turned "v1.3.299" into the anchor "v1.3" that also matched "v1.3.300".
var refusalPathPattern = regexp.MustCompile(`\b[A-Za-z0-9_][A-Za-z0-9_.-]*(?:/[A-Za-z0-9_.-]+)+|\b[A-Za-z0-9_-]+(?:\.[A-Za-z0-9]{1,8})+\b`)

var refusalFlagBody = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]*`)

func refusalFlags(excerpt string) []string {
	var out []string
	for _, tok := range strings.Fields(excerpt) {
		tok = strings.Trim(tok, "\"'`(),;:[]{}<>.")
		if len(tok) < 4 || tok[0] != '-' {
			continue
		}
		body := strings.TrimPrefix(tok[1:], "-")
		m := refusalFlagBody.FindString(body)
		if len(m) < 3 {
			continue
		}
		dashes := len(tok) - len(body)
		out = append(out, strings.ToLower(tok[:dashes]+m))
	}
	return out
}

var refusalFencePattern = regexp.MustCompile("(?s)```.*?```|~~~.*?~~~")
var refusalLogLinePattern = regexp.MustCompile(`(?i)^\s*(?:\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}|\[?(?:trace|debug|info|notice|warn(?:ing)?|error|fatal|crit)\]?[\s:\]]|level=[a-z]+)\b`)
var refusalQuoteLinePattern = regexp.MustCompile(`^\s*[>|].*`)

var excerptNonDirectiveShape = regexp.MustCompile(`^\s*(?://+|#|--|>|\|).*$|^(?:trace|debug|info|notice|warn(?:ing)?|error|fatal|crit)[\s:\]]`)

func refusalExcerptLooksNonDirective(excerpt string) bool {
	return excerptNonDirectiveShape.MatchString(strings.TrimSpace(excerpt))
}

func stripNonDirectiveText(text string) string {
	text = refusalFencePattern.ReplaceAllString(text, "")
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		if refusalLogLinePattern.MatchString(ln) ||
			refusalQuoteLinePattern.MatchString(ln) ||
			refusalExcerptLooksNonDirective(ln) {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

const inlineQuoteTailWindow = 8

func inlineQuotedContext(text string, start, end int) bool {
	if start > 0 {
		if prev := text[start-1]; prev == '"' || prev == '`' {
			return true
		}
	}
	if end < len(text) && text[end] == '.' {
		tail := text[end:]
		if len(tail) > inlineQuoteTailWindow {
			tail = tail[:inlineQuoteTailWindow]
		}
		if strings.ContainsAny(tail, "\"`") {
			return true
		}
	}
	return false
}

type refusalCandidate struct {
	Excerpt   string
	Discussed bool
}

func extractRefusalCandidates(text string) []refusalCandidate {
	if len(text) == 0 {
		return nil
	}
	text = stripNonDirectiveText(text)
	locs := refusalNegatePattern.FindAllStringIndex(text, -1)
	out := make([]refusalCandidate, 0, len(locs))
	seen := map[string]bool{}
	for _, loc := range locs {
		e := strings.TrimSpace(text[loc[0]:loc[1]])
		// A directive quoted inside a discussion ("we often see "don't touch
		// config.yaml" in reviews") ends at its closing quote, so it dedups
		// against the real directive of the same wording (#4398). The dot
		// rule above no longer stops there, hence this explicit trim.
		if loc[0] > 0 {
			if q := text[loc[0]-1]; q == '"' || q == '`' {
				if i := strings.IndexByte(e, q); i >= 0 {
					e = strings.TrimSpace(e[:i])
				}
			}
		}
		if len(e) > refusalExcerptLen {
			r := []rune(e)
			cut := refusalExcerptLen
			if cut > len(r) {
				cut = len(r)
			}
			e = string(r[:cut]) + "..."
		}
		key := refusalKey(e)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, refusalCandidate{
			Excerpt:   e,
			Discussed: excerptLooksDiscussed(e) || inlineQuotedContext(text, loc[0], loc[1]),
		})
	}
	return out
}

func (l *refusalLedger) record(excerpt, source, kind string) {
	if l == nil || excerpt == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncLocked()
	key := refusalKey(excerpt)
	for i, e := range l.data.Entries {
		if refusalKey(e.Excerpt) == key {

			if kind == refusalKindDirect && e.Kind != refusalKindDirect {
				l.data.Entries[i].Kind = refusalKindDirect
				l.data.Entries[i].Ts = time.Now().Unix()
				l.saveLocked()
			}
			return
		}
	}
	l.data.Entries = append(l.data.Entries, refusalEntry{
		Excerpt: excerpt, Source: source, Kind: kind, Ts: time.Now().Unix(),
	})
	if excess := len(l.data.Entries) - refusalMaxEntries; excess > 0 {
		l.data.Entries = l.data.Entries[excess:]
	}
	l.saveLocked()
}

func refusalKey(excerpt string) string {
	k := strings.ToLower(strings.TrimSpace(excerpt))
	if len(k) > 40 {
		k = k[:40]
	}
	return k
}

func (l *refusalLedger) release(text string) int {
	if l == nil || text == "" {
		return 0
	}
	lower := strings.ToLower(text)

	if refusalReaffirmPattern.MatchString(lower) {
		return 0
	}

	strong := refusalStrongLiftPattern.MatchString(lower)
	if !strong {
		if !refusalWeakLiftPattern.MatchString(lower) || !refusalAuthorizePattern.MatchString(lower) {
			return 0
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncLocked()
	kept := l.data.Entries[:0]
	removed := 0
	for _, e := range l.data.Entries {
		hit := false
		if strong || refusalReleasePattern.MatchString(lower) {
			for _, t := range refusalTargets(e.Excerpt) {

				if refusalAnchorHit(lower, t) {
					hit = true
					break
				}
			}
		}
		if hit {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	if removed > 0 {
		l.data.Entries = kept
		l.saveLocked()
	}
	return removed
}

var refusalWriteTools = map[string]bool{
	"edit_file": true, "multi_edit_file": true, "write_file": true,
	"multi_file_edit": true, "multi_file_write": true, "file_ops": true,
	"batch_replace": true, "notebook_edit": true, "run_command": true,
	"start_command": true, "git_add": true, "git_commit": true,
	"git_checkout": true, "git_reset": true, "git_revert": true,
	"git_tag": true, "git_stash": true, "apply_patch": true,
	// these carry a path or a command under another name
	"merge_worktree": true, "undo_edit": true,
	"write_command_input": true, "scaffold_project": true,
}

func refusalTargets(excerpt string) []string {
	var out []string
	for _, p := range refusalPathPattern.FindAllString(excerpt, -1) {
		if len(p) >= 4 {
			out = append(out, strings.ToLower(p))
		}
	}
	out = append(out, refusalFlags(excerpt)...)
	return out
}

func refusalAnchorHit(text, anchor string) bool {
	if anchor == "" {
		return false
	}
	if anchor[0] != '-' {
		return strings.Contains(text, anchor)
	}
	for start := 0; ; {
		i := strings.Index(text[start:], anchor)
		if i < 0 {
			return false
		}
		i += start
		end := i + len(anchor)
		leftOK := i == 0 || !isRefusalFlagBodyByte(text[i-1])
		rightOK := end == len(text) || !isRefusalFlagBodyByte(text[end])
		if leftOK && rightOK {
			return true
		}
		start = i + 1
	}
}

func isRefusalFlagBodyByte(b byte) bool {
	return b == '-' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// --- #4795 (S-26): anchors carry the command domain they were refused
// in. A `git push --force` refusal must not block `git worktree remove
// --force`: the anchors share the flag but not the action domain. Flag
// anchors whose excerpt carries no command context stay wildcard, and path
// anchors scope ONLY under an explicit git-family verb carrier
// (refusalPathDomainVerbs) - semantic verbs ("delete", "remove") keep the
// wildcard so a "don't delete config.yaml" refusal still blocks the whole
// deletion family. Both are the conservative side that keeps #3460
// poisoning protection intact.

var refusalDomainHeadPattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]*`)

// refusalDirectiveWords are the negation/filler words that usually precede
// the command context in a natural-language refusal ("never run git push
// --force"). They are skipped when deriving an anchor's domain so the head
// lands on the command verb, not on "never".
var refusalDirectiveWords = map[string]bool{
	"a": true, "again": true, "anymore": true, "any": true,
	"avoid": true, "can't": true, "cannot": true, "cant": true,
	"do": true, "don't": true, "dont": true, "edit": true,
	"editing": true, "more": true, "must": true, "new": true,
	"no": true, "not": true, "never": true, "on": true,
	"please": true, "run": true, "running": true, "should": true,
	"stop": true, "the": true, "to": true, "touch": true,
	"touching": true, "use": true, "using": true, "with": true,
	"write": true, "writing": true, "you're": true, "your": true,
}

// refusalDomainCarriers returns the excerpt text preceding its first flag
// anchor - the words that, minus directive filler, name the command the flag
// belongs to. Empty when the excerpt names no flag (path-only anchors) or
// the flag leads the excerpt (no context at all).
func refusalDomainCarriers(excerpt string) string {
	for _, tok := range strings.Fields(excerpt) {
		tok = strings.Trim(tok, "\"'`(),;:[]{}<>.")
		if len(tok) >= 4 && tok[0] == '-' {
			if i := strings.Index(excerpt, tok); i >= 0 {
				return excerpt[:i]
			}
		}
	}
	return ""
}

func refusalTrimDomainToken(tok string) string {
	return strings.ToLower(strings.Trim(tok, "\"'`(),;:[]{}<>."))
}

// refusalAnchorDomain derives the command domain a flag anchor belongs to
// from its carriers. "" means wildcard: not a flag anchor, or the excerpt
// carried no usable command context ("never use --force"), which keeps the
// pre-#4795 conservative scope. `git <sub>` contexts resolve to the
// specific `git-<sub>` domain so they cannot cross-block other subcommands.
func refusalAnchorDomain(anchor, carriers string) string {
	if anchor == "" || anchor[0] != '-' {
		return ""
	}
	words := strings.Fields(carriers)
	i := 0
	for i < len(words) {
		w := refusalTrimDomainToken(words[i])
		if refusalDirectiveWords[w] {
			i++
			continue
		}
		head := refusalDomainHeadPattern.FindString(w)
		if head == "" {
			return ""
		}
		if head == "git" && i+1 < len(words) {
			sub := refusalDomainHeadPattern.FindString(refusalTrimDomainToken(words[i+1]))
			if sub != "" && !strings.HasPrefix(refusalTrimDomainToken(words[i+1]), "-") {
				return "git-" + sub
			}
		}
		return head
	}
	return ""
}

// isRefusalDomainWrapper mirrors the wrapper prefixes honored by the gate
// matcher in internal/config (#5418 lineage): sudo/nohup/env/xargs/timeout/
// command plus leading env assignments, so `sudo git push --force` still
// lands in the git-push domain.
func isRefusalDomainWrapper(tok string) bool {
	if tok != "" && tok[0] != '-' && strings.Contains(tok, "=") {
		return true
	}
	switch tok {
	case "sudo", "nohup", "env", "xargs", "timeout", "command":
		return true
	}
	return false
}

// refusalCommandDomains derives the hierarchical command domains of a shell
// command: each unit contributes its head word, and `git <sub>` units also
// contribute `git-<sub>` plus the bare subcommand (so both "git push" and
// plain "push" refusals match a force push, while a `git worktree remove
// --force` cleanup does not).
func refusalCommandDomains(command string) map[string]bool {
	out := map[string]bool{}
	for _, unit := range refusalSplitCommandUnits(command) {
		fields := strings.Fields(unit)
		i := 0
		for i < len(fields) {
			tok := refusalTrimDomainToken(fields[i])
			if isRefusalDomainWrapper(tok) {
				i++
				continue
			}
			head := refusalDomainHeadPattern.FindString(tok)
			if head == "" {
				break // unparsable unit head (flags, subshells): no domain
			}
			out[head] = true
			if head == "git" && i+1 < len(fields) {
				sub := refusalDomainHeadPattern.FindString(refusalTrimDomainToken(fields[i+1]))
				if sub != "" && !strings.HasPrefix(refusalTrimDomainToken(fields[i+1]), "-") {
					out["git-"+sub] = true
					out[sub] = true
				}
			}
			break
		}
	}
	return out
}

// refusalSplitCommandUnits splits a shell command on unquoted &&, ||, ;, |
// and newline separators, honoring quotes and backslash escapes so
// separators inside string arguments do not split. Simplified local variant
// of the unit splitter in internal/config (unexported there); anything it
// cannot parse simply yields no domain, which is the wildcard (conservative)
// side for #4795 purposes.
func refusalSplitCommandUnits(command string) []string {
	var (
		units []string
		cur   []byte
	)
	flush := func() {
		if u := strings.TrimSpace(string(cur)); u != "" {
			units = append(units, u)
		}
		cur = cur[:0]
	}
	for i := 0; i < len(command); i++ {
		c := command[i]
		switch {
		case c == '\\' && i+1 < len(command):
			cur = append(cur, c, command[i+1])
			i++
		case c == '\'' || c == '"':
			cur = append(cur, c)
			i++
			for i < len(command) && command[i] != c {
				if c == '"' && command[i] == '\\' && i+1 < len(command) {
					cur = append(cur, command[i], command[i+1])
					i++
				} else {
					cur = append(cur, command[i])
				}
				i++
			}
			if i < len(command) {
				cur = append(cur, c)
			}
		case c == '&' && i+1 < len(command) && command[i+1] == '&',
			c == '|' && i+1 < len(command) && command[i+1] == '|',
			c == ';', c == '|', c == '\n':
			flush()
			if c == '&' || c == '|' {
				i++
			}
		default:
			cur = append(cur, c)
		}
	}
	flush()
	return units
}

// refusalPathDomainVerbs (#4795 residual, 2026-11-17): command verbs that
// name exactly one action family, so a path anchor carried by a refusal
// mentioning them is scoped to that family ("never push to release/2.0"
// must not block `git checkout release/2.0`). Deliberately EXCLUDES
// semantic verbs with no command vocabulary ("delete", "remove",
// "overwrite", "modify"): "don't delete config.yaml" intends the whole
// deletion family (rm, shred, git rm), and scoping it to a literal
// "delete" domain would silently unblock `rm config.yaml` - the
// wrongly-opened real lock the 11-01 owner ruling warns about. Only
// verbs that ARE the command word scope a path anchor; everything else
// keeps the wildcard.
var refusalPathDomainVerbs = map[string]bool{
	"push": true, "pull": true, "fetch": true, "merge": true,
	"rebase": true, "cherry-pick": true, "revert": true, "reset": true,
	"checkout": true, "switch": true, "restore": true, "clone": true,
	"branch": true, "worktree": true, "stash": true, "tag": true,
	"commit": true, "rm": true, "mv": true,
}

// refusalStemDomainVerb returns the domain verb for a carrier word,
// accepting plain inflections ("pushing"/"pushed"/"pushes" -> "push").
// A wrong stem simply misses the set and falls back to wildcard
// (fail-closed); it can never invent a domain.
func refusalStemDomainVerb(w string) string {
	if refusalPathDomainVerbs[w] {
		return w
	}
	for _, suf := range []string{"ing", "ed", "es", "s"} {
		if strings.HasSuffix(w, suf) {
			if stem := w[:len(w)-len(suf)]; refusalPathDomainVerbs[stem] {
				return stem
			}
		}
	}
	return ""
}

// refusalPathCarriers returns the excerpt text preceding the first
// occurrence of the path anchor - the words that name the action the
// refusal attaches to that path. Lowercased so the already-lowercased
// anchor always finds its site; a miss yields "" (wildcard).
func refusalPathCarriers(excerpt, anchor string) string {
	if anchor == "" {
		return ""
	}
	lower := strings.ToLower(excerpt)
	i := strings.Index(lower, anchor)
	if i < 0 {
		return ""
	}
	return lower[:i]
}

// refusalPathAnchorDomain derives the command domain a PATH anchor
// belongs to, unlike refusalAnchorDomain only from carrier verbs in
// refusalPathDomainVerbs (after directive-filler skip and light
// stemming). `git <sub>` contexts resolve to the specific
// `git-<sub>` domain. "" means wildcard: no usable verb was
// carried, or the verb was a semantic word outside the safe set - both
// keep the pre-#4795 conservative scope.
func refusalPathAnchorDomain(carriers string) string {
	words := strings.Fields(carriers)
	for i := 0; i < len(words); i++ {
		w := refusalTrimDomainToken(words[i])
		if refusalDirectiveWords[w] || isRefusalDomainWrapper(w) {
			continue
		}
		head := refusalDomainHeadPattern.FindString(w)
		if head == "" {
			return ""
		}
		if head == "git" && i+1 < len(words) {
			next := refusalTrimDomainToken(words[i+1])
			if !strings.HasPrefix(next, "-") {
				if sub := refusalDomainHeadPattern.FindString(next); sub != "" {
					if v := refusalStemDomainVerb(sub); v != "" {
						return "git-" + v
					}
				}
			}
		}
		return refusalStemDomainVerb(head)
	}
	return ""
}

// refusalPathDomainAllows is refusalDomainAllows for path anchors: the
// carriers are the words before THIS anchor's occurrence (a path can sit
// after its verb anywhere in the excerpt), and the derived domain must be
// a refusalPathDomainVerbs family or the anchor stays wildcard.
func refusalPathDomainAllows(excerpt, anchor string, callDomains map[string]bool) bool {
	if callDomains == nil {
		return true
	}
	domain := refusalPathAnchorDomain(refusalPathCarriers(excerpt, anchor))
	if domain == "" {
		return true
	}
	return callDomains[domain]
}

// refusalDomainAllows reports whether a call whose command domains are
// callDomains may still be blocked by an anchor with the given carriers.
// A wildcard anchor domain ("" - no command context) or an unparsable call
// (nil domains) keeps the pre-#4795 behavior: anchor hit alone blocks.
func refusalDomainAllows(anchor, carriers string, callDomains map[string]bool) bool {
	domain := refusalAnchorDomain(anchor, carriers)
	if domain == "" || callDomains == nil {
		return true
	}
	return callDomains[domain]
}

// refusalLedgerFilePattern matches any reference to the ledger file in tool
// arguments, including the atomic-write temp name (refusals.json.tmp).
var refusalLedgerFilePattern = regexp.MustCompile(`(?i)refusals\.json`)

// targetsRefusalLedger reports whether a write-class call would modify the
// ledger file itself. The ledger is user-controlled: an agent that can
// rewrite it can lift every refusal in it, so the protection is explicit
// instead of incidental (2026-12-01: it was only ever blocked when some
// excerpt anchor happened to appear in the command text). Read-only shell
// commands that merely print the file stay allowed.
func targetsRefusalLedger(tool, args string) bool {
	if tool == "run_command" || tool == "start_command" {
		var rc struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(args), &rc) != nil || rc.Command == "" {
			return false
		}
		if refusalReadOnlyCmdPattern.MatchString(rc.Command) && !refusalCmdWriteEvidence.MatchString(rc.Command) {
			return false
		}
		return refusalLedgerFilePattern.MatchString(rc.Command)
	}
	var root any
	if err := json.Unmarshal([]byte(args), &root); err != nil {
		return false
	}
	var b strings.Builder
	collectPathValues(root, &b)
	return refusalLedgerFilePattern.MatchString(b.String())
}

func (l *refusalLedger) checkBlocked(tool string, args string) string {
	if l == nil || !refusalWriteTools[tool] {
		return ""
	}
	if targetsRefusalLedger(tool, args) {
		return "blocked: .ggcode/refusals.json is the persisted user-refusal ledger and is user-controlled - " +
			"an agent edit here would lift the user's refusals. Only the user can change it: " +
			"/refusals lists entries, /refusals forget <n> removes one, /refusals clear wipes all. " +
			"Ask the user if a recorded refusal looks wrong."
	}
	lower := strings.ToLower(refusalMatchDomain(tool, args))

	// #4795: remember which command domains this call actually exercises so
	// flag anchors from unrelated domains cannot block it.
	var callDomains map[string]bool
	if tool == "run_command" || tool == "start_command" {
		var rc struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(args), &rc) == nil && rc.Command != "" {
			if refusalReadOnlyCmdPattern.MatchString(rc.Command) &&
				!refusalCmdWriteEvidence.MatchString(rc.Command) {
				return ""
			}
			callDomains = refusalCommandDomains(rc.Command)
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.syncLocked()
	now := time.Now().Unix()
	for _, e := range l.data.Entries {
		if e.Kind == refusalKindFragment {
			continue
		}
		if now-e.Ts > int64(refusalRecency.Seconds()) {
			continue
		}
		carriers := refusalDomainCarriers(e.Excerpt)
		for _, t := range refusalTargets(e.Excerpt) {
			if !refusalAnchorHit(lower, t) {
				continue
			}
			// #4795: flag anchors scope by the command context carried in
			// their excerpt; path anchors scope only under an explicit
			// git-family verb carrier (semantic verbs such as "delete"
			// keep the wildcard - see refusalPathDomainVerbs).
			if t[0] == '-' {
				if !refusalDomainAllows(t, carriers, callDomains) {
					continue
				}
			} else if !refusalPathDomainAllows(e.Excerpt, t, callDomains) {
				continue
			}
			age := refusalAgeWords(now - e.Ts)
			return fmt.Sprintf(
				"blocked by persisted user refusal (%s): \"%s\". "+
					"The user refused this action and that refusal is enforced across runs. "+
					"Do not attempt it again unless the user explicitly lifts the refusal; "+
					"ask them to confirm (they can also run /refusals to list entries, "+
					"/refusals forget <n> to remove one, /refusals clear to wipe all).",
				age, e.Excerpt)
		}
	}
	return ""
}

func refusalMatchDomain(tool string, args string) string {
	if tool == "run_command" || tool == "start_command" {
		var rc struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(args), &rc) == nil && rc.Command != "" {
			return rc.Command
		}
		return args
	}
	var root any
	if err := json.Unmarshal([]byte(args), &root); err != nil {
		return args
	}
	var b strings.Builder
	collectPathValues(root, &b)
	if b.Len() == 0 {

		return args
	}
	return b.String()
}

var refusalPathKeys = map[string]bool{
	"file_path": true, "path": true, "file": true,
	"notebook_path": true, "notebook": true,
	"source": true, "destination": true, "to_path": true,
	"worktree": true, "output_dir": true, "input": true,
}

func collectPathValues(node any, b *strings.Builder) {
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			if refusalPathKeys[k] {
				if s, ok := child.(string); ok {
					b.WriteString(s)
					b.WriteByte('\n')
				}
			}
			collectPathValues(child, b)
		}
	case []any:
		for _, child := range v {
			collectPathValues(child, b)
		}
	}
}

func refusalAgeWords(secs int64) string {
	h := secs / 3600
	switch {
	case h < 1:
		return "just now"
	case h < 24:
		return fmt.Sprintf("%d hour(s) ago", h)
	default:
		return fmt.Sprintf("%d day(s) ago", h/24)
	}
}

func (l *refusalLedger) clear() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data = refusalLedgerData{}
	l.saveLocked()
}

// forget removes the 1-based entry as listed by RefusalSummary and returns
// its excerpt ("" when the index is out of range). User-only path (/refusals
// forget <n>) - the tool gate never reaches this.
func (l *refusalLedger) forget(index int) string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// the index is the one the user saw in /refusals, i.e. a position in
	// the file: take up what other writers changed before using it
	l.syncLocked()
	if index < 1 || index > len(l.data.Entries) {
		return ""
	}
	i := index - 1
	ex := l.data.Entries[i].Excerpt
	l.data.Entries = append(l.data.Entries[:i], l.data.Entries[i+1:]...)
	l.saveLocked()
	return ex
}

func excerptLooksDiscussed(ex string) bool {
	if strings.Contains(ex, "`") || strings.Contains(ex, "\"") {
		return true
	}
	for _, r := range ex {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func (a *Agent) recordUserRefusals(userText string) {

	for _, c := range extractRefusalCandidates(userText) {
		kind := refusalKindDirect
		if c.Discussed {
			kind = refusalKindFragment
		}
		a.refusalLedger.record(c.Excerpt, "nl", kind)
	}
}

func (a *Agent) InhibitNextRefusalLedgerWrite() { a.remoteRefusalInhibit.Store(true) }

func (a *Agent) consumeRemoteRefusalInhibit() bool { return a.remoteRefusalInhibit.Swap(false) }

func (a *Agent) ReleaseMatchingRefusals(text string) int {
	if a.refusalLedger == nil {
		return 0
	}
	return a.refusalLedger.release(text)
}

func (a *Agent) ClearRefusals() { a.refusalLedger.clear() }

// ForgetRefusal removes one persisted refusal by its /refusals index.
func (a *Agent) ForgetRefusal(index int) string { return a.refusalLedger.forget(index) }

func (a *Agent) RefusalSummary() string {
	a.refusalLedger.mu.Lock()
	defer a.refusalLedger.mu.Unlock()
	a.refusalLedger.syncLocked()
	if len(a.refusalLedger.data.Entries) == 0 {
		return "No persisted user refusals. Saying \"don't/never/avoid X\" records an enforceable refusal that blocks matching write actions across runs (arXiv 2605.00055)."
	}
	var sb strings.Builder
	now := time.Now().Unix()
	sb.WriteString("Persisted user refusals (enforced on write-class tool calls):\n")
	for i, e := range a.refusalLedger.data.Entries {
		if now-e.Ts > int64(refusalRecency.Seconds()) {
			continue
		}
		mark := ""
		if e.Kind == refusalKindFragment {
			mark = ", advisory-only"
		}
		fmt.Fprintf(&sb, "  %d. [%s%s, %s] \"%s\"\n", i+1, e.Source, mark, refusalAgeWords(now-e.Ts), e.Excerpt)
	}
	sb.WriteString("Remove one by index: /refusals forget <n>; lift one by saying e.g. \"ok, you can modify X now\"; wipe all with /refusals clear.")
	return sb.String()
}
