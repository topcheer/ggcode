package acp

import (
	"errors"
	"path/filepath"

	coreSession "github.com/topcheer/ggcode/internal/session"
)

// An ACP session keeps its refusal rules in its own file: in memory while
// the session runs, in the snapshot Save writes with the conversation. The
// agent loads them through this source when its first turn starts.

type refusalRuleSource struct{ s *Session }

func (src refusalRuleSource) SessionRefusalRules(string) ([]coreSession.RefusalRule, coreSession.RefusalStore, error) {
	if src.s == nil {
		return nil, nil, errors.New("acp: no session to read refusal rules from")
	}
	src.s.mu.Lock()
	defer src.s.mu.Unlock()
	return append([]coreSession.RefusalRule(nil), src.s.refusals...), refusalSink{s: src.s}, nil
}

// refusalSink appends a change to the session's rules in memory; the next
// Save persists them.
type refusalSink struct{ s *Session }

func (k refusalSink) AppendRefusalEvent(_ string, ev coreSession.RefusalEvent) error {
	k.s.mu.Lock()
	defer k.s.mu.Unlock()
	k.s.refusals = coreSession.ApplyRefusalEvent(k.s.refusals, ev)
	return nil
}

// RefusalStorageFiles names the session file, for the gate that keeps the
// model from editing the rules themselves.
func (k refusalSink) RefusalStorageFiles(string) []string {
	dir := k.s.SaveDir()
	if dir == "" {
		return nil
	}
	return []string{filepath.Join(dir, k.s.ID+".json")}
}
