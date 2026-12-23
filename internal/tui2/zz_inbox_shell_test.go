package tui2

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/subagent"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// newInboxShell builds a running shell on the fake backend; extra tunes the
// options (LAN sink, cron provider) before the shell is built.
func newInboxShell(t *testing.T, extra func(*Options, *fakeBackend)) (*Shell, *opentui.App, tcell.SimulationScreen) {
	t.Helper()
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	opts := Options{App: app, SessionName: "inbox", Backend: backend}
	if extra != nil {
		extra(&opts, backend)
	}
	sh := New(opts)
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	// The app reports the screen size only after a resize event; start at the
	// wide layout so the badge shows the kind (>= inboxBadgeKindMinWidth).
	resizeInboxShell(t, app, sim, sh, 110)
	return sh, app, sim
}

// resizeInboxShell resizes the simulated terminal and waits for the shell to
// see the new width.
func resizeInboxShell(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell, w int) {
	t.Helper()
	resizeSim(t, sim, w, 30)
	waitForUI(t, app, "resize to "+strconv.Itoa(w), func() bool { return sh.terminalWidth() == w })
}

// badgeValue reads the status bar's inbox segment on the UI thread (for wait
// conditions): its text when visible, empty when hidden.
func badgeValue(sh *Shell) string {
	if sh.inboxBadgeText == nil || !sh.inboxBadgeText.Node.Visible {
		return ""
	}
	return sh.inboxBadgeText.Value
}

// inboxBadgeText is badgeValue through the UI thread.
func inboxBadgeText(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string { return badgeValue(sh) })
}

func inboxHas(t *testing.T, app *opentui.App, sh *Shell, id string) bool {
	t.Helper()
	return uiEval(t, app, func() bool { _, ok := sh.inbox.Get(id); return ok })
}

func inboxUnreadIs(t *testing.T, app *opentui.App, sh *Shell, wantN int, wantTop InboxKind) {
	t.Helper()
	var n int
	var top InboxKind
	var ok bool
	uiEval(t, app, func() bool { n, top, ok = sh.inbox.Unread(); return true })
	if n != wantN || (wantN > 0 && (!ok || top != wantTop)) || (wantN == 0 && ok) {
		t.Fatalf("inbox unread = (%d, %v, %v), want (%d, %v, %v)", n, top, ok, wantN, wantTop, wantN > 0)
	}
}

// Approvals and questionnaires are pending items while their modal has the
// floor, and only their producer resolves them: the decision, the submit, a
// cancel, or the dialog going away without a decision.
func TestInboxApprovalAndQuestionResolveByProducer(t *testing.T) {
	sh, app, _ := newInboxShell(t, nil)
	if got := inboxBadgeText(t, app, sh); got != "" {
		t.Fatalf("badge before anything = %q", got)
	}

	// Approval shown -> badge names it; answered -> gone.
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-1", "bash", "ls -la", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval open", func() bool { return sh.approval != nil })
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "1 pending (approval)") {
		t.Fatalf("badge with an approval = %q", got)
	}
	var item InboxItem
	var ok bool
	uiEval(t, app, func() bool { item, ok = sh.inbox.Get("approval:apr-1"); return true })
	if !ok || item.Title != "Approval needed: bash" || item.Open != nil {
		t.Fatalf("approval item = %+v (%v)", item, ok)
	}
	uiEval(t, app, func() bool { sh.resolveApproval("apr-1", permission.Allow, approvalOnce); return true })
	waitForUI(t, app, "approval resolved", func() bool { return sh.approval == nil })
	if inboxHas(t, app, sh, "approval:apr-1") {
		t.Fatal("the answered approval is still pending")
	}
	if got := inboxBadgeText(t, app, sh); strings.Contains(got, "pending") {
		t.Fatalf("badge after the answer = %q", got)
	}

	// A second approval closed without a decision (nav clear) resolves too.
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-2", "edit", "write file", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval open", func() bool { return sh.approval != nil })
	uiEval(t, app, func() bool { sh.approval.dialog.Close(); return true })
	waitForUI(t, app, "approval closed", func() bool { return sh.approval == nil })
	if inboxHas(t, app, sh, "approval:apr-2") {
		t.Fatal("a closed-without-decision approval is still pending")
	}

	// Questionnaire shown -> badge names ask_user; submitted -> gone.
	ask := toolpkg.AskUserRequest{Title: "Pick one", Questions: []toolpkg.AskUserQuestion{{
		ID: "q1", Title: "Pick one", Prompt: "Which one?", Kind: "single", Choices: []toolpkg.AskUserChoice{{ID: "a", Label: "A"}},
	}}}
	uiEval(t, app, func() bool {
		sh.openAskUserDialog("ask-1", ask, make(chan toolpkg.AskUserResponse, 1))
		return true
	})
	waitForUI(t, app, "question open", func() bool { return sh.askUser != nil })
	if got := inboxBadgeText(t, app, sh); !strings.Contains(got, "1 pending (ask_user)") {
		t.Fatalf("badge with a question = %q", got)
	}
	uiEval(t, app, func() bool { item, ok = sh.inbox.Get("ask_user:ask-1"); return true })
	if !ok || item.Title != "Question: Pick one" || item.Detail != "Which one?" {
		t.Fatalf("question item = %+v", item)
	}
	uiEval(t, app, func() bool { sh.resolveAskUser(sh.askUser, toolpkg.AskUserStatusSubmitted); return true })
	waitForUI(t, app, "question resolved", func() bool { return sh.askUser == nil })
	if inboxHas(t, app, sh, "ask_user:ask-1") {
		t.Fatal("the answered question is still pending")
	}
	// Cancelled (closed without a submit) resolves as well.
	uiEval(t, app, func() bool {
		sh.openAskUserDialog("ask-2", ask, make(chan toolpkg.AskUserResponse, 1))
		return true
	})
	waitForUI(t, app, "question open", func() bool { return sh.askUser != nil })
	uiEval(t, app, func() bool { sh.askUser.dialog.Close(); return true })
	waitForUI(t, app, "question closed", func() bool { return sh.askUser == nil })
	if inboxHas(t, app, sh, "ask_user:ask-2") {
		t.Fatal("a cancelled question is still pending")
	}
}

// LAN items: a peer agent's DM awaiting approval (decided here, or expiring
// in the hub) and an unread human message (replied to, or the LAN panel
// opened) are resolved by their producers only.
func TestInboxLANItemsResolveByProducer(t *testing.T) {
	inbox := &fakeLANInbox{}
	inbox.pending = []LANChatPendingMessage{{ID: "m1", FromNick: "bob", FromNodeID: "node-bob-123456", FromRole: "agent", Content: "run the tests?"}}
	sh, app, _ := newInboxShell(t, func(o *Options, _ *fakeBackend) { o.LANChat = inbox })

	// A request that lands while another dialog has the floor stays deferred:
	// the item is what tells the user (the badge), /lanchat approvals opens it.
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-lan", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval open", func() bool { return sh.approval != nil })
	sh.RequestLANChatApproval()
	waitForUI(t, app, "lan approval item", func() bool { _, ok := sh.inbox.Get("lan_dm_approval:m1"); return ok })
	if sh.LANChatApprovalOpen() {
		t.Fatal("the LAN approval dialog must stay deferred behind the tool approval")
	}
	inboxUnreadIs(t, app, sh, 2, InboxApproval)
	uiEval(t, app, func() bool { sh.resolveApproval("apr-lan", permission.Allow, approvalOnce); return true })
	waitForUI(t, app, "approval resolved", func() bool { return sh.approval == nil })

	// Open the deferred dialog from the item's surface, then approve: the
	// decision resolves the item.
	uiEval(t, app, func() bool { sh.OpenLANChatApprovals(); return true })
	waitForUI(t, app, "lan approval open", func() bool { return sh.LANChatApprovalOpen() })
	uiEval(t, app, func() bool { sh.resolveLANChatApproval(sh.lanChatApproval, lanChatApproveOnce); return true })
	waitForUI(t, app, "lan approval decided", func() bool { return sh.lanChatApproval == nil })
	if inboxHas(t, app, sh, "lan_dm_approval:m1") {
		t.Fatal("the approved request is still pending")
	}
	if got := inbox.approved; len(got) != 1 || got[0] != "m1" {
		t.Fatalf("approved = %v", got)
	}

	// A request that expires in the hub resolves through the sync.
	inbox.pending = []LANChatPendingMessage{{ID: "m2", FromNick: "carol", FromNodeID: "node-carol-1234", FromRole: "agent", Content: "deploy?"}}
	sh.RequestLANChatApproval()
	waitForUI(t, app, "lan approval open", func() bool { return sh.LANChatApprovalOpen() })
	if !inboxHas(t, app, sh, "lan_dm_approval:m2") {
		t.Fatal("m2 must be pending")
	}
	inbox.pending = nil
	uiEval(t, app, func() bool { sh.refreshLANChatApproval(sh.lanChatApproval); return true })
	waitForUI(t, app, "expired", func() bool { return !sh.LANChatApprovalOpen() })
	if inboxHas(t, app, sh, "lan_dm_approval:m2") {
		t.Fatal("an expired request is still pending")
	}

	// Human message -> lan_dm item; opening the LAN panel resolves it.
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "is CI green?"})
	waitForUI(t, app, "lan dm item", func() bool { return sh.inbox.Len() == 1 })
	inboxUnreadIs(t, app, sh, 1, InboxLANDM)
	uiEval(t, app, func() bool { sh.OpenLanChat(); return true })
	waitForUI(t, app, "lan panel open", func() bool { return sh.lanChatPanel != nil })
	inboxUnreadIs(t, app, sh, 0, InboxLANDM)
}

// cron_result only when the result needs attention: a failed run always, a
// one-shot that finished while the user was away, never a recurring success.
func TestInboxCronResultRules(t *testing.T) {
	sh, app, _ := newInboxShell(t, nil)
	backend, _ := sh.backend.(*fakeBackend)
	waitIdle := func() { waitForUI(t, app, "run finished", func() bool { return !sh.Running() }) }

	// Active user, one-shot success: nothing.
	sh.SubmitCronJob("check ci", false, CronTurnInfo{JobID: "oneshot-1", OneShot: true})
	waitIdle()
	if sh.inbox.Len() != 0 {
		t.Fatalf("an active user's one-shot success filed %v", ids(sh.inbox.List()))
	}
	// Active user, recurring success: nothing.
	sh.SubmitCronJob("tick", false, CronTurnInfo{JobID: "daily-1"})
	waitIdle()
	if sh.inbox.Len() != 0 {
		t.Fatalf("a recurring success filed %v", ids(sh.inbox.List()))
	}
	// Failure while active: an item with the error line.
	backend.mu.Lock()
	backend.runErr = errors.New("exit status 1: tests failed")
	backend.mu.Unlock()
	sh.SubmitCronJob("check ci", false, CronTurnInfo{JobID: "daily-1"})
	waitIdle()
	failedID := "cron:daily-1:" + strconv.Itoa(nextTurnUI(t, app, sh))
	if it, ok := sh.inbox.Get(failedID); !ok || it.Title != "Cron job daily-1 failed" || !strings.Contains(it.Detail, "tests failed") {
		t.Fatalf("failed cron item = (%+v, %v)", it, ok)
	}
	uiEval(t, app, func() bool { sh.inboxResolveNow(failedID); return true })

	// Away user, one-shot success: an item; the prompt-only SubmitCron resolves
	// the job from the cron provider's prompt.
	backend.mu.Lock()
	backend.runErr = nil
	backend.mu.Unlock()
	uiEval(t, app, func() bool {
		sh.lastActivityAt = time.Now().Add(-10 * time.Minute)
		sh.opts.CronProvider = func() []CronInfo {
			return []CronInfo{{ID: "oneshot-2", Prompt: "re-check CI", Recurring: false}}
		}
		return true
	})
	sh.SubmitCron("re-check CI", false)
	waitIdle()
	items := sh.inbox.List()
	if len(items) != 1 || items[0].Kind != InboxCronResult || items[0].ID != "cron:oneshot-2:"+strconv.Itoa(nextTurnUI(t, app, sh)) || items[0].Title != "Cron job oneshot-2 finished" {
		t.Fatalf("away one-shot items = %+v", items)
	}
	if items[0].Open == nil {
		t.Fatal("a cron result must open the cron panel")
	}
	// A keypress ends "away".
	uiEval(t, app, func() bool { sh.noteActivity(); return true })
	if uiEval(t, app, func() bool { return sh.userAway() }) {
		t.Fatal("userAway right after a keypress")
	}
}

func itoa(n int) string { return strings.TrimSpace(strings.Replace(string(rune('0'+n%10)), "", "", 0)) }

// The queued cron path keeps the job: a one-shot queued behind a running
// turn files its result when it eventually runs while the user is away.
func TestInboxCronResultQueuedPromptKeepsItsJob(t *testing.T) {
	release := make(chan struct{})
	backendRun := make(chan struct{}, 4)
	sh, app, sim := newInboxShell(t, func(_ *Options, b *fakeBackend) {
		first := true
		b.runFn = func(context.Context, string, TurnRequest) error {
			backendRun <- struct{}{}
			if first {
				first = false
				<-release
			}
			return nil
		}
	})
	typeAndEnter(sim, "hello")
	<-backendRun
	waitForUI(t, app, "run started", func() bool { return sh.Running() })
	// The human submit counted as activity; the user then stays away while
	// the queued one-shot waits and runs.
	uiEval(t, app, func() bool { sh.lastActivityAt = time.Now().Add(-10 * time.Minute); return true })
	sh.SubmitCronJob("later", true, CronTurnInfo{JobID: "oneshot-q", OneShot: true})
	waitForUI(t, app, "queued", func() bool { return sh.queuedCount() == 1 })
	close(release)
	waitForUI(t, app, "all runs finished", func() bool { return !sh.Running() && sh.queuedCount() == 0 })
	items := sh.inbox.List()
	if len(items) != 1 || items[0].ID != "cron:oneshot-q:"+strconv.Itoa(nextTurnUI(t, app, sh)) {
		t.Fatalf("queued one-shot items = %+v", items)
	}
}

// nextTurnUI reads the shell's turn counter on the UI thread.
func nextTurnUI(t *testing.T, app *opentui.App, sh *Shell) int {
	t.Helper()
	return uiEval(t, app, func() int { return sh.nextTurn })
}

// The report producers file one item per drained report, with the digest row
// as the open target; the digest turn itself is untouched.
func TestInboxReportItemsFromIdleDigests(t *testing.T) {
	sh, app, _ := newInboxShell(t, nil)
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: "[subagent] idle digest \u00b7 1 report(s)", Done: true}, true)
		digest := len(sh.entries) - 1
		sh.fileSubagentDoneItems([]subagent.IdleReport{{ID: "agent-7", Name: "researcher", Status: subagent.StatusCompleted, Summary: "found 3 bugs"}}, digest)
		sh.fileLeaderReportItems("ses-1", []toolpkg.InboxMessage{{Seq: 4, From: "agent-9", Kind: "subagent", Summary: "shipped"}}, digest)
		return true
	})
	items := sh.inbox.List()
	if len(items) != 2 || items[0].ID != "subagent:agent-7" || items[0].Title != "researcher finished (completed)" || items[0].Detail != "found 3 bugs" ||
		items[1].ID != "leader:ses-1:4:0" || items[1].Title != "agent-9 (subagent)" || items[1].Detail != "shipped" {
		t.Fatalf("report items = %+v", items)
	}
	if items[0].Open == nil || items[1].Open == nil {
		t.Fatal("report items must open their digest row")
	}
}
