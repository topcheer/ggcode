package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/session"
)

// Session refusal rules: standing prohibitions the user gave in this session.
//
// Who writes them: the model, through remember_refusal, in a turn that is the
// user's own words. Who ends them: the user - through /refusals, or by
// approving a forget_refusal call. A sub-agent holds a read-only copy of the
// rules of the session that started it.
//
// How the model learns them: as a block on the tail of a new user turn,
// attached on the first turn and again only when the rules change
// (AddTurnContextSection, #5807), and restated in the post-compaction note.
// They are never written into the system head, which would turn every change
// into a full prefix-cache miss.
//
// How they hold: refusalBlock asks about every write-class tool call before
// it runs and matches the call against the rule's structured targets.

const (
	refusalRuleMaxRunes   = 500
	refusalTargetMaxRunes = 200
	refusalRuleMaxTargets = 8
	refusalRulesMax       = 50

	// refusalRulesSectionName is the volatile-tail section that carries the
	// rules to the model.
	refusalRulesSectionName = "session-refusal-rules"

	// RefusalRulesTailHeading heads the rules block wherever it is stated.
	RefusalRulesTailHeading = "## Session refusal rules"
)

var (
	// ErrRefusalRuleReadOnly: this agent holds a copy of another session's
	// rules and can neither add to them nor lift them.
	ErrRefusalRuleReadOnly = errors.New("the refusal rules are read-only here: this is a sub-agent, and only the session the user is talking to may add or lift a rule")
	// ErrRefusalRuleLimit bounds how many rules one session holds.
	ErrRefusalRuleLimit = fmt.Errorf("this session already holds %d refusal rules", refusalRulesMax)
	// ErrRefusalRuleNotFound: no rule has that id.
	ErrRefusalRuleNotFound = errors.New("no refusal rule has that id")
	// ErrRefusalRuleBadTarget describes a valid target.
	ErrRefusalRuleBadTarget = errors.New("a target is one of path, command, flag or tool, each with a short value")
)

type refusalRuleStore struct {
	mu         sync.Mutex
	rules      []session.RefusalRule
	nextID     int
	sessionID  string
	sink       session.RefusalStore
	inherited  bool
	storeFiles []string
	// source is where the rules of a session are loaded from; nil is the
	// process's default session store.
	source session.RefusalRuleSource
}

// SetRefusalRuleSource names where the sessions this agent runs in keep
// their refusal rules. nil is the default: the process's session store,
// where every interactive entry point keeps its sessions. A session that is
// stored elsewhere - or not at all - simply holds no stored rules.
func (a *Agent) SetRefusalRuleSource(src session.RefusalRuleSource) {
	if a == nil || a.refusalRules == nil {
		return
	}
	a.refusalRules.mu.Lock()
	a.refusalRules.source = src
	a.refusalRules.sessionID = "" // load again from the new source
	a.refusalRules.mu.Unlock()
}

var defaultRefusalSources = struct {
	sync.Mutex
	byDir map[string]session.RefusalRuleSource
}{byDir: map[string]session.RefusalRuleSource{}}

// defaultRefusalSource is the process's default session store, opened per
// directory on first use. Without a home directory there is none: sessions
// are not stored, so no rules are either.
func defaultRefusalSource() session.RefusalRuleSource {
	dir, err := session.DefaultDir()
	if err != nil || dir == "" || !filepath.IsAbs(dir) {
		return failingRefusalSource{errors.New("no session store: no home directory")}
	}
	defaultRefusalSources.Lock()
	defer defaultRefusalSources.Unlock()
	if src, ok := defaultRefusalSources.byDir[dir]; ok {
		return src
	}
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		return failingRefusalSource{err}
	}
	src := session.StoreRefusalSource{Store: store}
	defaultRefusalSources.byDir[dir] = src
	return src
}

type failingRefusalSource struct{ err error }

func (f failingRefusalSource) SessionRefusalRules(string) ([]session.RefusalRule, session.RefusalStore, error) {
	return nil, nil, f.err
}

// syncRefusalRules makes the agent hold the rules of the session a run is
// about to continue. The session is the one the entry point last named
// (SetSessionID); when it is not the session whose rules the agent holds,
// they are loaded from the source and the source's sink takes the changes.
// A session switch (resume, /clear, a new binding) therefore never carries
// one session's rules into another.
func (a *Agent) syncRefusalRules() {
	if a == nil || a.refusalRules == nil {
		return
	}
	s := a.refusalRules
	id := a.SessionID()
	s.mu.Lock()
	if s.inherited || id == "" || id == s.sessionID {
		s.mu.Unlock()
		return
	}
	// rules held before any session was named (a run that recorded before
	// the session existed) belong to the first session that is named
	keep := s.sessionID == "" && len(s.rules) > 0
	src := s.source
	s.mu.Unlock()

	if src == nil {
		src = defaultRefusalSource()
	}
	rules, sink, err := src.SessionRefusalRules(id)
	if err != nil {
		// not stored there: nothing is written anywhere. The rules of a
		// session the agent left do not follow it into this one.
		s.mu.Lock()
		if s.sessionID != "" && s.sessionID != id {
			s.rules, s.sink, s.storeFiles, s.nextID = nil, nil, nil, 1
			s.sessionID = id
			s.mu.Unlock()
			a.resetRefusalRulesTail()
			return
		}
		s.mu.Unlock()
		return
	}
	if keep && len(rules) == 0 {
		a.adoptSessionKeepingRules(id, sink)
		return
	}
	a.AttachSessionRefusals(id, rules, sink)
}

// adoptSessionKeepingRules names the session the held rules belong to and
// writes them into it, so that they survive with it.
func (a *Agent) adoptSessionKeepingRules(id string, sink session.RefusalStore) {
	s := a.refusalRules
	s.mu.Lock()
	s.sessionID, s.sink, s.inherited = id, sink, false
	s.storeFiles = refusalStorageFiles(sink, id)
	rules := copyRules(s.rules)
	s.mu.Unlock()
	for _, r := range rules {
		if sink != nil {
			_ = sink.AppendRefusalEvent(id, session.RefusalEvent{ID: r.ID, Rule: r.Rule, Targets: r.Targets, At: r.At})
		}
	}
}

// refusalStorageFiles names the files a sink keeps a session's rules in.
func refusalStorageFiles(sink session.RefusalStore, sessionID string) []string {
	if sink == nil {
		return nil
	}
	if namer, ok := sink.(interface{ RefusalStorageFiles(string) []string }); ok {
		return namer.RefusalStorageFiles(sessionID)
	}
	if namer, ok := sink.(interface{ SessionFilePath(string) string }); ok {
		if f := namer.SessionFilePath(sessionID); f != "" {
			return []string{f}
		}
	}
	return nil
}

func newRefusalRuleStore() *refusalRuleStore {
	return &refusalRuleStore{nextID: 1}
}

// AttachSessionRefusals makes this agent the one the user talks to in
// sessionID: it takes the session's folded rules, wires the sink that
// appends the session's records, and has the rules announced on the next
// turn (a session opened again starts with an empty conversation). A nil
// sink keeps rules in memory for the life of the run.
func (a *Agent) AttachSessionRefusals(sessionID string, rules []session.RefusalRule, sink session.RefusalStore) {
	if a == nil || a.refusalRules == nil {
		return
	}
	s := a.refusalRules
	s.mu.Lock()
	s.sessionID = sessionID
	s.sink = sink
	s.inherited = false
	s.rules = copyRules(rules)
	s.nextID = 1
	for _, r := range s.rules {
		if r.ID >= s.nextID {
			s.nextID = r.ID + 1
		}
	}
	s.storeFiles = refusalStorageFiles(sink, sessionID)
	if len(s.rules) > 0 {
		debug.Log("session-rules", "attached %d rule(s) of session %s (durable=%v)", len(s.rules), sessionID, sink != nil)
	}
	s.mu.Unlock()
	a.resetRefusalRulesTail()
}

// InheritRefusalRules makes this agent a sub-agent of parent: it holds a
// read-only copy of the parent's rules, so they bind it and it is told them
// on its first turn.
func (a *Agent) InheritRefusalRules(parent *Agent) {
	if a == nil || parent == nil {
		return
	}
	rules, files := parent.RefusalRuleState()
	a.InheritRefusalRuleList(rules, files)
}

// RefusalRuleState is what a sub-agent starts from: the session's rules and
// the files they are stored in.
func (a *Agent) RefusalRuleState() ([]session.RefusalRule, []string) {
	if a == nil || a.refusalRules == nil {
		return nil, nil
	}
	s := a.refusalRules
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyRules(s.rules), append([]string(nil), s.storeFiles...)
}

// InheritRefusalRuleList makes this agent a sub-agent: it holds a read-only
// copy of the given rules, so they bind it and it is told them on its first
// turn. protectedFiles are the session files it must not edit either.
func (a *Agent) InheritRefusalRuleList(rules []session.RefusalRule, protectedFiles []string) {
	if a == nil || a.refusalRules == nil {
		return
	}
	dst := a.refusalRules
	dst.mu.Lock()
	dst.rules = copyRules(rules)
	dst.storeFiles = append([]string(nil), protectedFiles...)
	dst.inherited = true
	dst.sink = nil
	dst.sessionID = ""
	dst.mu.Unlock()
	a.resetRefusalRulesTail()
}

// ToolNeedsUserApproval reports whether a tool asks the user in every mode.
func ToolNeedsUserApproval(name string) bool { return mandatoryApprovalTools[name] }

// delegationRunners are the tools that start another agent in this process.
// best_of_n and workflow_run reach the list above them: they launch their
// candidates through spawn_agent's launcher, in the context of their own call.
var delegationRunners = map[string]bool{
	"spawn_agent":    true,
	"use_namedagent": true,
	"trial_fork":     true,
	"skill":          true,
	"best_of_n":      true,
	"workflow_run":   true,
}

// withDelegationRules gives a delegation tool's run the session's rules to
// hand to the agent it starts. The tool instance may be shared between a
// registry and its clones, so the rules travel in the context of this call.
func (a *Agent) withDelegationRules(ctx context.Context, name string) context.Context {
	if a == nil || !delegationRunners[name] {
		return ctx
	}
	rules, files := a.RefusalRuleState()
	if len(rules) == 0 && len(files) == 0 {
		return ctx
	}
	return session.WithRefusalRuleState(ctx, rules, files)
}

func copyRules(rules []session.RefusalRule) []session.RefusalRule {
	out := make([]session.RefusalRule, 0, len(rules))
	for _, r := range rules {
		if len(r.Targets) > 0 {
			r.Targets = append([]session.RefusalTarget(nil), r.Targets...)
		}
		out = append(out, r)
	}
	// the order the user sees and forgets by is the order the rules were given in
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].ID < out[j-1].ID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// RememberRefusal records a standing prohibition the user gave. source names
// the surface that asked (the tool, a command).
func (a *Agent) RememberRefusal(rule string, targets []session.RefusalTarget, source string) (session.RefusalRule, error) {
	if a == nil || a.refusalRules == nil {
		return session.RefusalRule{}, errors.New("this agent has no session to hold refusal rules")
	}
	rule = strings.Join(strings.Fields(rule), " ")
	if rule == "" {
		return session.RefusalRule{}, errors.New("a refusal rule needs its text")
	}
	if utf8.RuneCountInString(rule) > refusalRuleMaxRunes {
		return session.RefusalRule{}, fmt.Errorf("a refusal rule is at most %d characters", refusalRuleMaxRunes)
	}
	if len(targets) > refusalRuleMaxTargets {
		return session.RefusalRule{}, fmt.Errorf("a refusal rule names at most %d targets", refusalRuleMaxTargets)
	}
	clean := make([]session.RefusalTarget, 0, len(targets))
	for _, t := range targets {
		t.Value = strings.TrimSpace(t.Value)
		switch t.Kind {
		case session.RefusalTargetPath, session.RefusalTargetCommand, session.RefusalTargetFlag, session.RefusalTargetTool:
		default:
			return session.RefusalRule{}, ErrRefusalRuleBadTarget
		}
		if t.Value == "" || utf8.RuneCountInString(t.Value) > refusalTargetMaxRunes {
			return session.RefusalRule{}, ErrRefusalRuleBadTarget
		}
		clean = append(clean, t)
	}
	if len(clean) == 0 {
		clean = nil
	}

	r, err := a.refusalRules.add(rule, clean, source)
	if err != nil {
		return session.RefusalRule{}, err
	}
	a.resetRefusalRulesTail()
	return r, nil
}

// add appends a rule under the store's lock; the caller announces the change.
func (s *refusalRuleStore) add(rule string, clean []session.RefusalTarget, source string) (session.RefusalRule, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inherited {
		return session.RefusalRule{}, ErrRefusalRuleReadOnly
	}
	for _, r := range s.rules {
		if r.Rule == rule && sameTargets(r.Targets, clean) {
			return r, nil
		}
	}
	if len(s.rules) >= refusalRulesMax {
		return session.RefusalRule{}, ErrRefusalRuleLimit
	}
	r := session.RefusalRule{ID: s.nextID, Rule: rule, Targets: clean, At: time.Now().UTC()}
	if s.sink != nil {
		if err := s.sink.AppendRefusalEvent(s.sessionID, session.RefusalEvent{
			ID: r.ID, Rule: r.Rule, Targets: r.Targets, Source: source, At: r.At,
		}); err != nil {
			return session.RefusalRule{}, fmt.Errorf("the rule could not be recorded in the session: %w", err)
		}
	}
	s.nextID++
	s.rules = append(s.rules, r)
	debug.Log("session-rules", "recorded rule %d (%d target(s)) via %s", r.ID, len(r.Targets), source)
	return r, nil
}

func sameTargets(a, b []session.RefusalTarget) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ForgetRefusalByID ends a rule. It is the user's move: /refusals forget and
// an approved forget_refusal call are the only callers.
func (a *Agent) ForgetRefusalByID(id int, source string) error {
	if a == nil || a.refusalRules == nil {
		return ErrRefusalRuleNotFound
	}
	if err := a.refusalRules.remove(id, source); err != nil {
		return err
	}
	a.resetRefusalRulesTail()
	return nil
}

// remove ends a rule under the store's lock; the caller announces the change.
func (s *refusalRuleStore) remove(id int, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inherited {
		return ErrRefusalRuleReadOnly
	}
	i := -1
	for j, r := range s.rules {
		if r.ID == id {
			i = j
			break
		}
	}
	if i < 0 {
		return ErrRefusalRuleNotFound
	}
	if s.sink != nil {
		if err := s.sink.AppendRefusalEvent(s.sessionID, session.RefusalEvent{
			ID: id, Removed: true, Source: source, At: time.Now().UTC(),
		}); err != nil {
			return fmt.Errorf("the removal could not be recorded in the session: %w", err)
		}
	}
	s.rules = append(s.rules[:i], s.rules[i+1:]...)
	debug.Log("session-rules", "rule %d ended via %s", id, source)
	return nil
}

// ForgetRefusal ends the 1-based rule as /refusals lists it and returns its
// text ("" when there is no such entry).
func (a *Agent) ForgetRefusal(index int) string {
	if a == nil || a.refusalRules == nil {
		return ""
	}
	s := a.refusalRules
	s.mu.Lock()
	if index < 1 || index > len(s.rules) {
		s.mu.Unlock()
		return ""
	}
	id, text := s.rules[index-1].ID, s.rules[index-1].Rule
	s.mu.Unlock()
	if err := a.ForgetRefusalByID(id, "/refusals forget"); err != nil {
		return ""
	}
	return text
}

// ClearRefusals ends every rule of the session (/refusals clear).
func (a *Agent) ClearRefusals() {
	for _, r := range a.RefusalRules() {
		_ = a.ForgetRefusalByID(r.ID, "/refusals clear")
	}
}

// RefusalRules returns the session's live rules, oldest first.
func (a *Agent) RefusalRules() []session.RefusalRule {
	if a == nil || a.refusalRules == nil {
		return nil
	}
	s := a.refusalRules
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyRules(s.rules)
}

// InhibitNextRefusalRuleWrite marks the next run as one whose text is not the
// user's own words - a cron firing, an expanded skill, a sub-agent's report
// submitted through the keyboard's run - so that the model may not record a
// rule on it.
func (a *Agent) InhibitNextRefusalRuleWrite() { a.remoteRefusalInhibit.Store(true) }

func (a *Agent) consumeRemoteRefusalInhibit() bool { return a.remoteRefusalInhibit.Swap(false) }

// RulesMayChange reports whether the current run may record a rule: it must
// be the user's own words (OriginHuman, and not inhibited as a cron firing,
// an expanded skill or a report submitted through the keyboard's run).
func (a *Agent) RulesMayChange() bool {
	if a == nil {
		return false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.rulesWritableForRun
}

// resetRefusalRulesTail has the rules attached again on the next turn: used
// when the conversation that carried them was cleared or truncated.
func (a *Agent) resetRefusalRulesTail() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.turnContextSections {
		if a.turnContextSections[i].name == refusalRulesSectionName {
			a.turnContextSections[i].last = ""
		}
	}
}

// renderRefusalRulesTail is the provider of the rules' tail section: called
// once per turn, attached only when the text changed. It must render
// byte-identical for unchanged rules, so it carries nothing that moves with
// the clock.
func (a *Agent) renderRefusalRulesTail() string {
	return a.refusalRules.renderBlock()
}

func (s *refusalRuleStore) renderBlock() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rules) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(RefusalRulesTailHeading)
	b.WriteString("\nStanding prohibitions the user gave in this session. A write action on a target below is blocked before it runs. ")
	b.WriteString("This block replaces any earlier copy of it.\n")
	b.WriteString(s.renderRuleLinesLocked())
	b.WriteString("When the user lifts one, call forget_refusal with its number (the user is asked to confirm); the user can also run /refusals.")
	if s.inherited {
		b.WriteString(" You hold these as a sub-agent and can neither add nor lift a rule.")
	}
	return b.String()
}

// renderRuleLines lists the rules one per line. The caller holds s.mu.
func (s *refusalRuleStore) renderRuleLinesLocked() string {
	var b strings.Builder
	for _, r := range s.rules {
		fmt.Fprintf(&b, "%d. %s", r.ID, r.Rule)
		if len(r.Targets) == 0 {
			b.WriteString(" - reminder only")
		} else {
			b.WriteString(" - targets:")
			for _, t := range r.Targets {
				fmt.Fprintf(&b, " %s %s;", t.Kind, t.Value)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *refusalRuleStore) renderRuleLines() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.renderRuleLinesLocked()
}

// RefusalSummary is what /refusals shows.
func (a *Agent) RefusalSummary() string {
	if a == nil || a.refusalRules == nil {
		return "No refusal rules in this session."
	}
	s := a.refusalRules
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rules) == 0 {
		return "No refusal rules in this session. State a standing prohibition and the assistant records it; it is enforced on write actions until you lift it or the session ends."
	}
	var b strings.Builder
	b.WriteString("Refusal rules of this session (enforced on write-class tool calls until lifted or the session ends):\n")
	now := time.Now()
	for i, r := range s.rules {
		b.WriteString(fmt.Sprintf("  %d. [%d, %s] %q", i+1, r.ID, refusalAgeWords(int64(now.Sub(r.At).Seconds())), r.Rule))
		if len(r.Targets) == 0 {
			b.WriteString(" - reminder only")
		} else {
			for _, t := range r.Targets {
				fmt.Fprintf(&b, " - %s %s", t.Kind, t.Value)
			}
		}
		b.WriteByte('\n')
	}
	b.WriteString("End one by index: /refusals forget <n>; end all with /refusals clear.")
	return b.String()
}

// refusalBlock is asked before a write-class tool call runs. A non-empty
// answer is the reason the call is refused.
func (a *Agent) refusalBlock(toolName, args string) string {
	s := a.refusalRules
	if s == nil || !refusalWriteTools[toolName] {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.rules) == 0 && len(s.storeFiles) == 0 {
		return ""
	}
	if msg := s.protectStoreFiles(a, toolName, args); msg != "" {
		return msg
	}
	if len(s.rules) == 0 {
		return ""
	}
	for _, r := range s.rules {
		for _, t := range r.Targets {
			if t.Kind == session.RefusalTargetTool && t.Value == toolName {
				return s.blockMessage(r)
			}
		}
	}
	domain, isCommand := refusalCallDomain(toolName, args)
	if isCommand && domain != "" && refusalReadOnlyCmdPattern.MatchString(domain) &&
		!refusalCmdWriteEvidence.MatchString(domain) {
		// a read never acts on what the user refused
		return ""
	}
	for _, r := range s.rules {
		for _, t := range r.Targets {
			if refusalTargetHits(t, toolName, domain) {
				return s.blockMessage(r)
			}
		}
	}
	return ""
}

func (s *refusalRuleStore) blockMessage(r session.RefusalRule) string {
	return fmt.Sprintf(
		"blocked by a refusal rule the user set in this session (rule %d): %q. "+
			"The user refused this and it holds until they lift it. Do not attempt it another way; "+
			"ask them to confirm (they can run /refusals to list the rules, /refusals forget <n> to end one, "+
			"/refusals clear to end all).",
		r.ID, r.Rule)
}

// refusalCallDomain returns what a call acts on: the command it runs, or the
// paths it names.
func refusalCallDomain(toolName, args string) (string, bool) {
	if toolName == "run_command" || toolName == "start_command" || toolName == "write_command_input" {
		key := "command"
		if toolName == "write_command_input" {
			key = "input"
		}
		var m map[string]any
		if json.Unmarshal([]byte(args), &m) != nil {
			return args, true // not readable here: match against the raw text
		}
		cmd, _ := m[key].(string)
		return cmd, true
	}
	var root any
	if json.Unmarshal([]byte(args), &root) != nil {
		return args, false
	}
	var b strings.Builder
	collectPathValues(root, &b)
	return b.String(), false
}

func refusalTargetHits(t session.RefusalTarget, toolName, domain string) bool {
	switch t.Kind {
	case session.RefusalTargetTool:
		return t.Value == toolName
	case session.RefusalTargetFlag:
		for _, tok := range refusalTokens(domain) {
			if tok == strings.ToLower(t.Value) || strings.HasPrefix(tok, strings.ToLower(t.Value)+"=") {
				return true
			}
		}
		return false
	case session.RefusalTargetCommand:
		want := strings.Fields(strings.ToLower(t.Value))
		if len(want) == 0 {
			return false
		}
		have := make(map[string]bool)
		for _, tok := range refusalTokens(domain) {
			have[commandWord(tok)] = true
		}
		for _, w := range want {
			if !have[commandWord(w)] {
				return false
			}
		}
		return true
	case session.RefusalTargetPath:
		target := strings.ToLower(strings.Trim(strings.TrimPrefix(t.Value, "./"), "/"))
		if target == "" {
			return false
		}
		for _, tok := range refusalTokens(domain) {
			if i := strings.IndexByte(tok, ':'); i > 0 && isDigits(tok[i+1:]) {
				tok = tok[:i] // file.go:12
			}
			tok = strings.TrimPrefix(tok, "./")
			if pathNamesTarget(tok, target) {
				return true
			}
		}
		return false
	}
	return false
}

// commandWord compares a command word by what it names: ./deploy.sh,
// scripts/deploy.sh and deploy.sh are the same word.
func commandWord(tok string) string {
	if i := strings.LastIndexByte(tok, '/'); i >= 0 {
		return tok[i+1:]
	}
	return tok
}

// pathNamesTarget reports whether the path tok is the target path, lies
// under it, or ends with it - compared on path-segment boundaries, so
// internal/auth does not reach internal/authorize.
func pathNamesTarget(tok, target string) bool {
	return tok == target ||
		strings.HasPrefix(tok, target+"/") ||
		strings.HasSuffix(tok, "/"+target) ||
		strings.Contains(tok, "/"+target+"/")
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// refusalTokens splits what a call acts on into lower-case words: a path, a
// flag, a command word each is one token. A NAME=value word is two, so that
// dd of=config.yaml names config.yaml and --force=x still names --force.
func refusalTokens(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'`;|&<>()=", r)
	})
}

// protectStoreFiles refuses a call that would reach the file holding the
// session's records: an agent edit there could end a rule the user set.
func (s *refusalRuleStore) protectStoreFiles(a *Agent, toolName, args string) string {
	if len(s.storeFiles) == 0 {
		return ""
	}
	if toolName == "run_command" || toolName == "start_command" || toolName == "write_command_input" {
		cmd, _ := refusalCallDomain(toolName, args)
		if cmd == "" || (refusalReadOnlyCmdPattern.MatchString(cmd) && !refusalCmdWriteEvidence.MatchString(cmd)) {
			return ""
		}
		tokens := refusalTokens(cmd)
		for _, f := range s.storeFiles {
			lf := strings.ToLower(f)
			if strings.Contains(strings.ToLower(cmd), lf) {
				return s.storeFileMessage()
			}
			base := strings.ToLower(filepath.Base(f))
			dir := strings.ToLower(filepath.Dir(f))
			for _, tok := range tokens {
				if tok == base || tok == dir || strings.HasSuffix(tok, "/"+base) {
					return s.storeFileMessage()
				}
			}
		}
		return ""
	}
	var root any
	if json.Unmarshal([]byte(args), &root) != nil {
		return ""
	}
	var b strings.Builder
	collectPathValues(root, &b)
	for _, p := range strings.Split(b.String(), "\n") {
		if p == "" {
			continue
		}
		resolved := resolveUnder(a.WorkingDir(), p)
		for _, f := range s.storeFiles {
			if resolved != "" && (resolved == resolveUnder("", f) || resolved == resolveUnder("", filepath.Dir(f))) {
				return s.storeFileMessage()
			}
		}
	}
	return ""
}

func (s *refusalRuleStore) storeFileMessage() string {
	return "blocked: that is the session file, which holds this session's refusal rules, and it is user-controlled - " +
		"an agent edit there could end a rule the user set. Only the user can change it: " +
		"/refusals lists the rules, /refusals forget <n> ends one, /refusals clear ends all. " +
		"Ask the user if a recorded rule looks wrong."
}

// resolveUnder returns the real path of p: absolute, cleaned, with symlinks
// resolved as far as they exist. base is the directory a relative p is taken
// from; "" means p is already absolute.
func resolveUnder(base, p string) string {
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		if base == "" {
			return ""
		}
		p = filepath.Join(base, p)
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	// the target does not exist yet: resolve the directory it would be in
	dir, file := filepath.Split(p)
	if realDir, err := filepath.EvalSymlinks(filepath.Clean(dir)); err == nil {
		return filepath.Join(realDir, file)
	}
	return p
}
