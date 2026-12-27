package tui2

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// s357DialogKeys are the catalog keys added when the approval / confirm
// dialogs and their buttons went through trUI (TRIAGE S3#57, #L1). The list
// is the contract: every key must carry a zh entry, so a zh shell never shows
// the English label next to translated chrome.
var s357DialogKeys = []string{
	// tool approval dialog (dialogs.go openApprovalDialog / resolveApproval)
	"Permission required",
	"Allow %s to run?",
	"Review the arguments before allowing. Esc denies and keeps the run safe.",
	"Changes to ",
	"Choose an action below. Enter allows once; Esc denies.",
	"Allow once [y]",
	"Run this tool one time.",
	"Always allow [a]",
	"Save a rule (command prefix for shell commands) in permission_rules.json.",
	"Allow for this session [p]",
	"Remember this tool until the session ends (not saved).",
	"Deny [n]",
	"Do not run this tool.",
	"esc deny · enter allow",
	"Actions",
	"Approval needed: %s",
	"Waiting for approval: %s",
	"Allowing %s for this session",
	"Allowed %s",
	"Denied %s",
	"Approval %s",
	"Resuming run…",
	"Always allowing %s (saved)",
	"Always allowing %s (%s, saved)",
	"Copied last response",
	"No assistant response to copy",
	// init prompt (init_prompt.go)
	"Create AGENTS.md?",
	"No AGENTS.md found in this project.\n\nCreate %s with repository-specific guidance for coding agents?",
	"[y] Create AGENTS.md",
	"[n] Skip for now",
	"↑↓ select · enter confirm · esc skip",
	// delete session (session_actions.go)
	"Delete “%s”?",
	"This permanently removes the session transcript and cannot be undone.",
	"y confirm · n / esc cancel · tab switches buttons",
	// ask_user buttons (ask_user.go)
	"Clarification",
	"← Back",
	"Submit",
	"Next →",
	// IM pairing (im_pairing.go)
	"IM pairing",
	"IM bound",
	"Waiting for pairing request…",
	"Correct code completes binding automatically · Esc rejects",
	"The code appears here · Esc cancels",
	"%s pairing",
	"This bot is already bound to another channel. Enter the 4-digit code below in %s to switch this workspace to the new channel.",
	"A %s channel is requesting to bind this workspace. Enter the 4-digit code below in %s to complete binding.",
	"Send \"bind\" in the new %s channel. The 4-digit pairing code will appear here.",
	"Send \"bind\" in the %s channel. The 4-digit pairing code will appear here.",
	// update review (update_panel.go)
	"Update apply is unavailable",
	"Update download already in progress",
	"Downloading update…",
	"Update failed: %s",
	"Update failed",
	"Update prepared",
	"No update available.",
	"Update available.",
	"Release notes are not available in this build.",
	// HOME warning (home_warn.go)
	"⚠  You are in your HOME directory",
	"ggcode works best when launched inside a project directory.\nRunning in HOME may expose personal files and produce noisy results.\n\nPlease cd into your project folder and try again.",
	"Continue anyway",
	"Exit — I'll cd into a project first",
	// composer placeholder / sidebar hint (SetLanguage used to hardcode zh)
	composerIdlePlaceholder,
	"%s · %d image(s) attached",
	"ctrl+b sidebar",
	// command palette titles that were not cataloged
	"Clear transcript (view only)",
	"Shell command",
	"LAN chat",
	"Insert file mention",
	"Theme picker",
	"Search all sessions",
	"Browse skills",
	"Browse tools",
	"Browse files",
	"View git diff",
	"Toggle sidebar",
	"Copy last response",
	"Copy transcript as Markdown",
	"Edit last prompt",
	"Retry last prompt",
	"Toggle latest expandable row",
	"Scroll transcript to top",
	"Scroll transcript to bottom",
	"Compact context",
	"Rename current session",
	"Unpin current session",
	"Pin current session",
	"Delete current session",
	"Switch session: %s",
	"Focus composer",
}

func TestS357DialogKeysHaveZhEntries(t *testing.T) {
	for _, k := range s357DialogKeys {
		v, ok := zhUIStrings[k]
		if !ok {
			t.Errorf("S3#57 key %q has no zh entry", k)
			continue
		}
		if strings.TrimSpace(v) == "" || v == k {
			t.Errorf("S3#57 key %q: zh entry %q is empty or untranslated", k, v)
		}
	}
	// Labels that were already cataloged are reused, not duplicated under a
	// second spelling: the dialogs must keep passing these exact literals.
	for _, k := range []string{"Rename session", "Delete session", "Cancel", "Delete", "Reject", "Confirm", "Find in transcript", "Prompt history", "Search messages, thinking and tool output…", "Filter earlier prompts…"} {
		if _, ok := zhUIStrings[k]; !ok {
			t.Errorf("pre-existing dialog label %q missing from the zh catalog", k)
		}
	}
}

// openApprovalForLanguage drives one turn whose tool call asks for approval
// and returns the shell, the screen and the decision channel once the modal
// is up.
func openApprovalForLanguage(t *testing.T, lang string) (*Shell, tcell.SimulationScreen, *opentui.App, chan permission.Decision) {
	t.Helper()
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 1)
	backend := &fakeBackend{info: SessionInfo{Model: "demo-model", Mode: "auto"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		decisions <- req.OnApproval(ctx, "write_file", `{"path":"a.txt","content":"x"}`)
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "approval done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "approval-" + lang, Backend: backend, Language: lang})
	startRun(t, app)
	typeAndEnter(sim, "write files")
	return sh, sim, app, decisions
}

// simTextCJK returns the screen text with blanks removed: the simulation
// screen reports the trailing cell of every wide glyph as a blank, so a zh
// label shows up as "需 要 权 限" and is matched blank-free.
func simTextCJK(t *testing.T, app *opentui.App, sim tcell.SimulationScreen) string {
	t.Helper()
	return strings.ReplaceAll(uiText(t, app, sim), " ", "")
}

func TestApprovalDialogStringsTranslatedInZh(t *testing.T) {
	sh, sim, app, decisions := openApprovalForLanguage(t, "zh")
	waitText(t, app, sim, "需 要 权 限")
	wants := []string{
		fmt.Sprintf(zhUIStrings["Allow %s to run?"], "write_file"),
		zhUIStrings["Changes to "] + "a.txt",
		zhUIStrings["Choose an action below. Enter allows once; Esc denies."],
		zhUIStrings["Actions"],
		zhUIStrings["Allow once [y]"],
		zhUIStrings["Always allow [a]"],
		zhUIStrings["Allow for this session [p]"],
		zhUIStrings["Deny [n]"],
		zhUIStrings["esc deny · enter allow"],
	}
	for i := range wants {
		wants[i] = strings.ReplaceAll(wants[i], " ", "")
	}
	// The risk line is the one WrapWord line long enough to wrap in the sim;
	// its first wrapped segment must still be the catalog text.
	risk := strings.ReplaceAll(zhUIStrings["Review the arguments before allowing. Esc denies and keeps the run safe."], " ", "")
	wants = append(wants, risk[:36])
	// The dialog renders over the shell in frames: the action rows come a
	// frame after the title and, under -race, a shell re-layout (status bar,
	// composer hint) can still be painted through the modal for one frame -
	// wait for the complete, settled dialog before reading the screen.
	waitForUI(t, app, "zh approval dialog complete", func() bool {
		text := strings.ReplaceAll(screenText(sim), " ", "")
		for _, want := range wants {
			if !strings.Contains(text, want) {
				return false
			}
		}
		return true
	})
	text := simTextCJK(t, app, sim)
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("zh approval dialog missing %q:\n%s", want, text)
		}
	}
	for _, unwanted := range []string{
		"Permissionrequired", "Allowonce", "Alwaysallow", "Allowforthissession", "Deny[n]", "Actions",
		"Reviewthearguments", "Changesto", "enterallow", "escdeny",
	} {
		if strings.Contains(text, unwanted) {
			t.Errorf("zh approval dialog still shows English %q:\n%s", unwanted, text)
		}
	}
	// The row descriptions are wrapped in trUI too; the sim does not draw
	// them at this width, so they are pinned through the catalog.
	for _, k := range []string{"Run this tool one time.", "Save a rule (command prefix for shell commands) in permission_rules.json.", "Remember this tool until the session ends (not saved).", "Do not run this tool."} {
		if zhUIStrings[k] == k {
			t.Errorf("approval row description %q is not translated", k)
		}
	}
	// Status and inbox title are one translated sentence with the tool name in
	// place (L2b g: the former "prefix + value" concatenation is a %s key).
	if want := fmt.Sprintf(zhUIStrings["Waiting for approval: %s"], "write_file"); sh.statusRaw != want {
		t.Errorf("zh approval status = %q, want %q", sh.statusRaw, want)
	}
	var item InboxItem
	var ok bool
	uiEval(t, app, func() bool { item, ok = sh.inbox.Get("approval:" + sh.approval.id); return true })
	if want := fmt.Sprintf(zhUIStrings["Approval needed: %s"], "write_file"); !ok || item.Title != want {
		t.Errorf("zh approval inbox item = %+v (%v), want title %q", item, ok, want)
	}
	// Deny through the key handler: the toast and the status line are zh too.
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	select {
	case got := <-decisions:
		if got != permission.Deny {
			t.Fatalf("decision = %v, want deny", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("approval decision not received")
	}
	toast := strings.ReplaceAll(fmt.Sprintf(zhUIStrings["Denied %s"], "write_file"), " ", "")
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(simTextCJK(t, app, sim), toast) {
		if time.Now().After(deadline) {
			t.Fatalf("zh deny toast %q not shown:\n%s", toast, simTextCJK(t, app, sim))
		}
		time.Sleep(15 * time.Millisecond)
	}
	// The status line is translated at render time (SetStatus runs the raw text
	// through trUI), so the zh label is what the user sees once the turn ends.
	deadline = time.Now().Add(3 * time.Second)
	for {
		shown := uiEval(t, app, func() string { return sh.statusText.Value })
		if shown == zhUIStrings["Ready"] {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status after deny = %q, want %q", shown, zhUIStrings["Ready"])
		}
		time.Sleep(15 * time.Millisecond)
	}
}

// TestApprovalDialogStringsUnchangedInEnglish pins the English rendering: the
// trUI wrappers must be pass-through for en, label for label. Row
// descriptions are not drawn by the sim at this width, so they are pinned
// through the key list above.
func TestApprovalDialogStringsUnchangedInEnglish(t *testing.T) {
	_, sim, app, _ := openApprovalForLanguage(t, "en")
	text := waitText(t, app, sim, "Permission required")
	waitText(t, app, sim, "esc deny · enter allow")
	for _, want := range []string{
		"Allow write_file to run?",
		"Review the arguments before allowing. Esc denies and keeps the run safe.",
		"Changes to a.txt",
		"Choose an action below. Enter allows once; Esc denies.",
		"Actions",
		"Allow once [y]",
		"Always allow [a]",
		"Allow for this session [p]",
		"Deny [n]",
		"esc deny · enter allow",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("en approval dialog missing %q:\n%s", want, text)
		}
	}
}
