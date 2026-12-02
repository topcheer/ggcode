package tui

import (
	"strings"
)

// Composer draft handling around the approval gate.
//
// Problem (user report): while the bypass/supervised approval panel is up, the
// text area keeps focus. A half-written prompt stays in the composer, every
// key the user aims at the panel is appended to it, and the first Enter
// (which the user means as "confirm") sends the whole string as a prompt via
// queueApprovalGateSubmission. The y/n/a shortcuts are also dead while the
// composer is non-empty, so the gate cannot be answered by letter at all.
//
// Fix: when a gate opens, lift the composer text into approvalDraftStash (the
// panel shows it as a stashed draft). The gate then owns the keyboard: letters
// are shortcuts, Enter confirms. When the gate resolves - by any path - the
// stash is merged back into the composer, so nothing the user typed is lost.
//
// Text typed DURING the gate is still the user's choice: #5843 keeps the drain
// open, so Enter with text queues a submission while the approval stays
// pending. That contract is unchanged; only the pre-gate draft is protected.

// stashComposerForApprovalGate lifts a non-empty composer into the draft stash
// so the approval panel owns the keyboard. Called right before a gate opens.
func (m *Model) stashComposerForApprovalGate() {
	text := m.input.Value()
	if text == "" {
		// Nothing typed; do not touch the textarea (it may be a zero value in
		// tests / before the first render).
		return
	}
	if !approvalComposerBusy(text) {
		// Whitespace / invisible residue only: nothing to protect, and leaving
		// it would re-create the #5864 freeze (shortcuts blocked by residue).
		m.input.Reset()
		return
	}
	m.approvalDraftStash = append(m.approvalDraftStash, text)
	m.input.Reset()
}

// restoreComposerAfterApprovalGate merges the stashed draft back into the
// composer. If the user already typed something after the gate closed, the
// draft is placed above it; nothing is ever dropped.
func (m *Model) restoreComposerAfterApprovalGate() {
	if len(m.approvalDraftStash) == 0 {
		return
	}
	parts := m.approvalDraftStash
	m.approvalDraftStash = nil
	current := m.input.Value()
	if approvalComposerBusy(current) {
		parts = append(parts, current)
	}
	merged := strings.Join(parts, "\n")
	m.input.Reset()
	m.input.SetValue(merged)
	m.input.MoveToEnd()
}

// approvalDraftPreview renders the stashed draft for the approval panel: the
// label plus a one-line, width-clipped excerpt of the draft.
func (m Model) approvalDraftPreview() string {
	if len(m.approvalDraftStash) == 0 {
		return ""
	}
	draft := strings.Join(m.approvalDraftStash, " ⏎ ")
	if i := strings.IndexByte(draft, '\n'); i >= 0 {
		draft = draft[:i]
	}
	runes := []rune(draft)
	const maxRunes = 72
	if len(runes) > maxRunes {
		draft = string(runes[:maxRunes-1]) + "…"
	}
	return m.t("panel.approval_draft_stashed", draft)
}
