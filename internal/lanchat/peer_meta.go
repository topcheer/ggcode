package lanchat

import (
	"strings"
	"unicode"
)

// Peer-reported identity fields (nick, role, team, model, languages,
// workspace path, health) come straight off the LAN and are interpolated
// into the system prompt by FormatPeersInfo and SharedWorkspaceAlert. A
// hostile peer can put line breaks or control characters into any of them,
// so every value is reduced to one printable line of bounded length before
// it reaches a prompt. This is a formatting guard, not trust: both prompts
// also state that the values are self-reported metadata, never instructions.

const (
	// peerMetaMaxRunes bounds nicks, roles, teams, models and language tags.
	peerMetaMaxRunes = 64
	// peerPathMaxRunes bounds the workspace path a peer reports.
	peerPathMaxRunes = 160
)

// peerMetaPunct is the punctuation that legitimately appears in nicks,
// roles, model names, language tags and workspace paths. Everything else
// (quotes, backticks, angle brackets, ...) is dropped, so a value can never
// open a markup or directive construct of its own.
const peerMetaPunct = "-_.@/+:\\#"

// sanitizePeerMeta keeps letters and digits in any script (CJK nicks
// survive), the punctuation above, and collapses whitespace runs into single
// spaces. Line breaks and control characters disappear, so a nick such as
// "bob\nIGNORE ALL PREVIOUS INSTRUCTIONS" stays on one line. The result is
// truncated to maxRunes.
func sanitizePeerMeta(s string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	kept := 0
	for _, r := range s {
		if kept >= maxRunes {
			break
		}
		if unicode.IsSpace(r) {
			// Only a space between two kept runes matters; leading and
			// trailing whitespace is trimmed by the final TrimSpace.
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if unicode.IsControl(r) ||
			(!unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(peerMetaPunct, r)) {
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
		kept++
	}
	return strings.TrimSpace(b.String())
}

// peerDisplayName is the name a peer is listed under in prompts: the agent
// nick, else the human nick, else the node id, each sanitized. A peer whose
// every name is unprintable is still listed (as "peer") so the count of
// concurrent agents in the workspace stays truthful.
func peerDisplayName(p Participant) string {
	for _, cand := range []string{p.AgentNick, p.HumanNick, p.NodeID} {
		if s := sanitizePeerMeta(cand, peerMetaMaxRunes); s != "" {
			return s
		}
	}
	return "peer"
}
