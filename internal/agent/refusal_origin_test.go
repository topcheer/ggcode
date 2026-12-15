package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

// newLedgerRunAgent is an agent on a real run path in a scratch workspace: its
// ledger is the file the user's sessions there share.
func newLedgerRunAgent(t *testing.T, dir string, replies int) *Agent {
	t.Helper()
	events := make([][]provider.StreamEvent, replies)
	for i := range events {
		events[i] = streamEventsFromResponse(&provider.ChatResponse{Message: provider.Message{
			Role:    "assistant",
			Content: []provider.ContentBlock{provider.TextBlock("ok")},
		}})
	}
	a := NewAgent(&mockProvider{chatErr: errors.New("strategist unavailable"), streamEvents: events}, tool.NewRegistry(), "", 1)
	a.SetWorkingDir(dir)
	return a
}

func runLedgerTurn(t *testing.T, a *Agent, text string, origin ...string) {
	t.Helper()
	if err := a.RunStream(context.Background(), text, func(provider.StreamEvent) {}, origin...); err != nil {
		t.Fatalf("RunStream: %v", err)
	}
}

func ledgerFileHas(t *testing.T, dir, excerpt string) bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, ".ggcode", "refusals.json"))
	if err != nil {
		return false
	}
	return strings.Contains(string(raw), excerpt)
}

// A turn that is not marked as the user's own words - a sub-agent's task, a
// remote peer's request, a cron prompt, an expanded skill - must not add to
// the persisted ledger: there it would block the user's own writes for 30
// days. The keyboard's turn still records.
func TestRefusalLedgerRecordsOnlyTheUsersOwnWords(t *testing.T) {
	dir := t.TempDir()
	directive := "don't touch internal/auth/core.go"

	runLedgerTurn(t, newLedgerRunAgent(t, dir, 1), directive)
	if ledgerFileHas(t, dir, directive) {
		t.Fatalf("a turn that is not the user's words was persisted as a user refusal")
	}

	runLedgerTurn(t, newLedgerRunAgent(t, dir, 1), directive, OriginHuman)
	if !ledgerFileHas(t, dir, directive) {
		t.Fatalf("the user's own words did not reach the ledger")
	}
}

// Lifting is the dangerous direction: it unblocks writes. A sub-agent handed
// "go ahead and edit X" by a parent that was just blocked must not release the
// user's refusal; only the user's turn does.
func TestRefusalLedgerLiftsOnlyOnTheUsersOwnWords(t *testing.T) {
	dir := t.TempDir()
	newLedgerRunAgent(t, dir, 0).recordUserRefusals("don't touch internal/auth/core.go")
	lift := "ok, you can modify internal/auth/core.go now"

	runLedgerTurn(t, newLedgerRunAgent(t, dir, 1), lift)
	if !ledgerFileHas(t, dir, "don't touch internal/auth/core.go") {
		t.Fatalf("a turn that is not the user's words lifted a persisted refusal")
	}

	runLedgerTurn(t, newLedgerRunAgent(t, dir, 1), lift, OriginHuman)
	if ledgerFileHas(t, dir, "don't touch internal/auth/core.go") {
		t.Fatalf("the user's lift phrase did not release the refusal")
	}
}

// The TUI submits non-keyboard text through the keyboard's own run site with
// the one-shot inhibit flag; that keeps working, and a flag armed for a turn
// never leaks past it into the user's next turn.
func TestRefusalLedgerInhibitFlagCoversTheKeyboardRunSite(t *testing.T) {
	dir := t.TempDir()
	directive := "don't touch internal/auth/core.go"

	a := newLedgerRunAgent(t, dir, 1)
	a.InhibitNextRefusalLedgerWrite()
	runLedgerTurn(t, a, directive, OriginHuman)
	if ledgerFileHas(t, dir, directive) {
		t.Fatalf("an inhibited keyboard-site turn was recorded")
	}

	a = newLedgerRunAgent(t, dir, 2)
	a.InhibitNextRefusalLedgerWrite()
	runLedgerTurn(t, a, directive)
	runLedgerTurn(t, a, directive, OriginHuman)
	if !ledgerFileHas(t, dir, directive) {
		t.Fatalf("the flag armed for an earlier turn swallowed the user's own")
	}
}
