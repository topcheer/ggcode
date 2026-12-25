package tui2

import (
	"strings"
)

// applySessionTags adds/removes tags on the active session via OnSessionTags
// and updates local session metadata + sidebar rendering.
func (s *Shell) applySessionTags(add, remove []string) {
	if s.running {
		s.toast(s.trUI("Run in progress \u00b7 esc to cancel"), s.theme.Warning)
		return
	}
	sess := s.activeSession()
	if sess.ID == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "No active session."}, true)
		return
	}
	if len(add) == 0 && len(remove) == 0 {
		s.showSessionTags()
		return
	}
	if s.opts.OnSessionTags == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Session tags are unavailable in this session."}, true)
		s.SetStatus("Tags unavailable")
		return
	}
	tags, err := s.opts.OnSessionTags(sess.ID, add, remove)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Failed to save tags: " + err.Error()}, true)
		s.SetStatus("Tag update failed")
		return
	}
	tags = normalizeSessionTags(tags)
	for i := range s.sessions {
		if s.sessions[i].ID == sess.ID {
			s.sessions[i].Tags = tags
		}
	}
	s.rebuildSidebar()
	if len(tags) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Session tags cleared."}, true)
		s.SetStatus("Tags cleared")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Session tags: " + strings.Join(tags, ", ")}, true)
	s.SetStatus("Tags updated")
	s.toast("Tags: "+strings.Join(tags, ", "), s.theme.Success)
}

// showSessionTags reports the active session's tags in the transcript.
func (s *Shell) showSessionTags() {
	sess := s.activeSession()
	if len(sess.Tags) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "No tags. Add some with /tag <tag>\u2026"}, true)
		s.SetStatus("No tags")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Session tags: " + strings.Join(sess.Tags, ", ")}, true)
	s.SetStatus("Session tags")
}

func normalizeSessionTags(tags []string) []string {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#"))
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	return out
}
