package tui2

import "fmt"

// Regenerator is implemented by backends that can drop the last assistant
// group from the live model context and return the user prompt it answered
// (legacy /regenerate: internal/tui/commands_slash_info.go).
type Regenerator interface {
	// RegenerateLast removes the last assistant group from the context and
	// the session history and returns the prompt that produced it, or ""
	// when there is no assistant response to drop.
	RegenerateLast() (string, error)
}

// regenerateLast re-runs the last user prompt in place of the answer it got:
// the previous answer leaves the model context, the session history and the
// transcript first, so the new run is a regeneration and not a second ask
// with the old answer still in context (tui2-retirement audit S1#62, S2#50).
func (s *Shell) regenerateLast() {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	if s.compacting {
		// Dropping the Q&A now and then refusing the Submit would leave the
		// transcript without the pair until /retry; wait for the compaction.
		s.toast(s.trUI("Compacting context \u00b7 please wait"), s.theme.Warning)
		return
	}
	regen, ok := s.backend.(Regenerator)
	if !ok {
		// No live context to edit (local/remote-less backend): a plain resend
		// is the closest behaviour, as /retry does.
		s.retryLastPrompt()
		return
	}
	prompt, err := s.regenLast(regen)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Cannot regenerate: " + err.Error()}, true)
		s.SetStatus("Regenerate failed")
		return
	}
	if prompt == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Nothing to regenerate yet.")}, true)
		s.SetStatus(s.trUI("Nothing to regenerate"))
		return
	}
	s.dropEntriesFromLastUser()
	s.SetStatus(s.trUI("Regenerating"))
	s.Submit(prompt)
}

func (s *Shell) regenLast(regen Regenerator) (string, error) {
	if regen == nil {
		return "", fmt.Errorf("regeneration is not available in this session")
	}
	return regen.RegenerateLast()
}

// dropEntriesFromLastUser removes the transcript from the last user prompt
// onward (that prompt included: Submit adds it again) so the regenerated
// answer replaces the old one on screen as well.
func (s *Shell) dropEntriesFromLastUser() {
	last := -1
	for i := len(s.entries) - 1; i >= 0; i-- {
		if s.entries[i].Kind == EntryUser && !s.entries[i].Queued {
			last = i
			break
		}
	}
	if last < 0 {
		return
	}
	s.entries = s.entries[:last]
	s.currentAssistant = nil
	s.currentReasoning = nil
	// The transcript changed: a share must not seed the dropped rows.
	s.invalidateTranscriptTail()
	s.list.Reload(0)
	s.updateTranscriptVisibility()
}
