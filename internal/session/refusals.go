package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Session refusal rules: standing prohibitions the user gave in one session.
// The model records them through a tool, the agent enforces them on
// write-class tool calls, and they are gone when the session is.
//
// Persistence follows the keyed instructions (#5698, instructions.go): every
// add and every removal appends one immutable "refusal" record to the session
// JSONL, and loading folds the records in order - independently of message
// checkpoints and compaction, so the rules survive a restart of the session.
// The log is also the audit trail of what was changed when. Older binaries
// that do not know the record type skip those lines and never rewrite them.

// RefusalTargetKind names what one target of a rule matches.
type RefusalTargetKind string

const (
	// RefusalTargetPath is a file or directory, matched as a path suffix.
	RefusalTargetPath RefusalTargetKind = "path"
	// RefusalTargetCommand matches when every word of it appears in a command.
	RefusalTargetCommand RefusalTargetKind = "command"
	// RefusalTargetFlag is a command-line switch.
	RefusalTargetFlag RefusalTargetKind = "flag"
	// RefusalTargetTool is the name of a tool.
	RefusalTargetTool RefusalTargetKind = "tool"
)

// RefusalTarget is one thing a rule forbids acting on.
type RefusalTarget struct {
	Kind  RefusalTargetKind `json:"kind"`
	Value string            `json:"value"`
}

// RefusalRule is the folded runtime view of one live rule. ID is stable for
// the life of the session; it is what /refusals and forget_refusal name a
// rule by. A rule without targets is a reminder only - nothing is blocked.
type RefusalRule struct {
	ID      int             `json:"id"`
	Rule    string          `json:"rule"`
	Targets []RefusalTarget `json:"targets,omitempty"`
	At      time.Time       `json:"at"`
}

// RefusalEvent is one append-only mutation record. An add carries the rule
// and its targets; a removal carries the id only.
type RefusalEvent struct {
	ID      int             `json:"id"`
	Rule    string          `json:"rule,omitempty"`
	Targets []RefusalTarget `json:"targets,omitempty"`
	Removed bool            `json:"removed,omitempty"`
	Source  string          `json:"source,omitempty"`
	At      time.Time       `json:"at"`
}

// RefusalStore is the narrow persistence seam for session refusal rules.
// *JSONLStore implements it; the agent layer depends only on this interface.
type RefusalStore interface {
	AppendRefusalEvent(sessionID string, ev RefusalEvent) error
}

// AppendRefusalEvent appends one refusal-rule mutation record to the session
// JSONL. An add needs an id and a rule; a removal needs the id.
func (s *JSONLStore) AppendRefusalEvent(sessionID string, ev RefusalEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !validSessionID(sessionID) {
		return fmt.Errorf("session: invalid session id for refusal event")
	}
	if ev.ID < 1 {
		return fmt.Errorf("session: refusal event needs a rule id")
	}
	if !ev.Removed && strings.TrimSpace(ev.Rule) == "" {
		return fmt.Errorf("session: a refusal event that adds a rule needs its text")
	}
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	return appendRecordLine(s.sessionPath(sessionID), jsonlRecord{
		Type:      "refusal",
		SessionID: sessionID,
		Refusal:   &ev,
	})
}

// SessionFilePath is the JSONL file that holds the session's records. The
// agent's tool gate protects it: it is where the session's refusal rules live.
func (s *JSONLStore) SessionFilePath(sessionID string) string {
	return s.sessionPath(sessionID)
}

// RefusalStorageFiles names the files that hold the session's refusal rules,
// for the gate that keeps the model from editing them.
func (s *JSONLStore) RefusalStorageFiles(sessionID string) []string {
	return []string{s.sessionPath(sessionID)}
}

// RefusalRuleSource is where an agent loads a session's refusal rules from,
// and where it appends changes to.
type RefusalRuleSource interface {
	// SessionRefusalRules returns the session's rules as they are stored,
	// and the sink that appends changes to it. An error means the session
	// is not stored there.
	SessionRefusalRules(sessionID string) (rules []RefusalRule, sink RefusalStore, err error)
}

// StoreRefusalSource reads a session's rules through a Store. Only the
// records are read, not the messages.
type StoreRefusalSource struct {
	Store Store
}

func (src StoreRefusalSource) SessionRefusalRules(sessionID string) ([]RefusalRule, RefusalStore, error) {
	if src.Store == nil {
		return nil, nil, errors.New("session: no store to read refusal rules from")
	}
	if js, ok := src.Store.(*JSONLStore); ok {
		// A session without a file is not stored here. Say so without
		// loading: loading takes a lock file, and a session that is not
		// stored must leave nothing behind (a one-shot run's id).
		if _, err := os.Stat(js.SessionFilePath(sessionID)); err != nil {
			return nil, nil, fmt.Errorf("session: %s is not stored here", sessionID)
		}
	}
	ses, err := src.Store.LoadWithOptions(sessionID, false)
	if err != nil {
		return nil, nil, err
	}
	var sink RefusalStore
	if rs, ok := src.Store.(RefusalStore); ok {
		sink = rs
	}
	return ses.Refusals, sink, nil
}

// refusalRuleStateKey is the context key of the rules a delegating run hands
// to the agents it starts.
type refusalRuleStateKey struct{}

// RefusalRuleState is the inherited part of a delegated run.
type RefusalRuleState struct {
	Rules          []RefusalRule
	ProtectedFiles []string
}

// WithRefusalRuleState returns a context that carries the refusal rules of
// the session that delegated work, for the gate of the agent that runs it.
func WithRefusalRuleState(ctx context.Context, rules []RefusalRule, protectedFiles []string) context.Context {
	return context.WithValue(ctx, refusalRuleStateKey{}, RefusalRuleState{Rules: rules, ProtectedFiles: protectedFiles})
}

// RefusalRuleStateFromContext is what a delegation tool passes on to the
// agent it starts; nothing when the run was not delegated.
func RefusalRuleStateFromContext(ctx context.Context) ([]RefusalRule, []string) {
	if ctx == nil {
		return nil, nil
	}
	if st, ok := ctx.Value(refusalRuleStateKey{}).(RefusalRuleState); ok {
		return st.Rules, st.ProtectedFiles
	}
	return nil, nil
}

// ApplyRefusalEvent folds one event into a rule list and returns the result:
// an add puts the rule under its id, a removal drops the rule with that id.
// The input is not modified.
func ApplyRefusalEvent(rules []RefusalRule, ev RefusalEvent) []RefusalRule {
	if ev.Removed {
		kept := make([]RefusalRule, 0, len(rules))
		for _, r := range rules {
			if r.ID != ev.ID {
				kept = append(kept, r)
			}
		}
		return kept
	}
	rule := strings.TrimSpace(ev.Rule)
	if ev.ID < 1 || rule == "" {
		return rules
	}
	next := RefusalRule{ID: ev.ID, Rule: rule, At: ev.At}
	if len(ev.Targets) > 0 {
		next.Targets = append([]RefusalTarget(nil), ev.Targets...)
	}
	out := make([]RefusalRule, len(rules))
	copy(out, rules)
	for i := range out {
		if out[i].ID == ev.ID {
			out[i] = next
			return out
		}
	}
	return append(out, next)
}

// foldRefusalRecords applies refusal records in the order they were written:
// an add puts the rule under its id, a removal drops the rule with that id.
func foldRefusalRecords(ses *Session, recs []jsonlRecord) {
	for _, rec := range recs {
		if rec.Refusal == nil {
			continue
		}
		ses.Refusals = ApplyRefusalEvent(ses.Refusals, *rec.Refusal)
	}
}
