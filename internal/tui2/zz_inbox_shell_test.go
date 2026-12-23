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
	// Still away, recurring success: nothing - the job fires again, so a
	// recurring success is never inbox-worthy, away or not (pinned here for
	// the shell; the cmd/ggcode cron test covers the scheduler's enqueue).
	if !uiEval(t, app, func() bool { return sh.userAway() }) {
		t.Fatal("precondition: the user must still be away")
	}
	uiEval(t, app, func() bool { sh.inboxResolveNow(items[0].ID); return true })
	sh.SubmitCronJob("tick", false, CronTurnInfo{JobID: "daily-1"})
	waitIdle()
	if got := uiEval(t, app, func() []InboxItem { return sh.InboxItems() }); len(got) != 0 {
		t.Fatalf("a recurring success while away filed %v", ids(got))
	}
	// A keypress ends "away".
	uiEval(t, app, func() bool { sh.noteActivity(); return true })
	if uiEval(t, app, func() bool { return sh.userAway() }) {
		t.Fatal("userAway right after a keypress")
	}
}

// Typing and submitting count as activity for the cron_result "away" rule
// (the release note's claim): a typed key refreshes lastActivityAt through
// the composer's change hook, a submission through Submit itself - the
// composer's Clear does not fire OnChange, so nothing else stamps it there.
func TestInboxTypingAndSubmitCountAsActivity(t *testing.T) {
	sh, app, sim := newInboxShell(t, nil)
	goAway := func() {
		uiEval(t, app, func() bool { sh.lastActivityAt = time.Now().Add(-10 * time.Minute); return true })
		if !uiEval(t, app, func() bool { return sh.userAway() }) {
			t.Fatal("precondition: ten idle minutes must count as away")
		}
	}
	// A typed key reaches the composer and ends "away".
	goAway()
	sim.InjectKeyBytes([]byte("h"))
	waitForUI(t, app, "typed key in the composer", func() bool { return sh.composer.Value() == "h" })
	if uiEval(t, app, func() bool { return sh.userAway() }) {
		t.Fatal("still away after a keypress: typing must count as activity")
	}
	// A submission counts by itself.
	goAway()
	uiEval(t, app, func() bool { sh.Submit("hello"); return true })
	if uiEval(t, app, func() bool { return sh.userAway() }) {
		t.Fatal("still away after a submission: Submit must count as activity")
	}
	waitForUI(t, app, "run finished", func() bool { return !sh.Running() })
}

// A cancelled cron turn files nothing - not even a one-shot that was running
// while the user was away: the user stopped it themselves (fileCronResult's
// canceled short-circuit).
func TestInboxCronResultCanceledTurnFilesNothing(t *testing.T) {
	backendRun := make(chan struct{}, 2)
	sh, app, _ := newInboxShell(t, func(_ *Options, b *fakeBackend) {
		b.runFn = func(ctx context.Context, _ string, _ TurnRequest) error {
			backendRun <- struct{}{}
			<-ctx.Done() // honours the cancel like the real backend
			return ctx.Err()
		}
	})
	uiEval(t, app, func() bool { sh.lastActivityAt = time.Now().Add(-10 * time.Minute); return true })
	sh.SubmitCronJob("tick", false, CronTurnInfo{JobID: "oneshot-c", OneShot: true})
	<-backendRun
	waitForUI(t, app, "cron turn running", func() bool { return sh.Running() })
	uiEval(t, app, func() bool { sh.CancelRun(); return true })
	waitForUI(t, app, "run finished", func() bool { return !sh.Running() })
	// The run ended as a cancel (not a failure, which would file regardless).
	if cancelled := uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Text == "Cancelled" {
				return true
			}
		}
		return false
	}); !cancelled {
		t.Fatal("the run was not recorded as cancelled")
	}
	if got := uiEval(t, app, func() []InboxItem { return sh.InboxItems() }); len(got) != 0 {
		t.Fatalf("a cancelled one-shot while away filed %v", ids(got))
	}
}

// A superseded turn's late finishTurn (the shell moved on to the next turn
// before its backend reported back) must still drop the turn's cronTurns
// entry: the early return used to keep one entry per such turn for the rest
// of the session.
func TestInboxSupersededCronTurnDropsItsCronTurnsEntry(t *testing.T) {
	release := make(chan struct{})
	backendRun := make(chan struct{}, 4)
	sh, app, _ := newInboxShell(t, func(_ *Options, b *fakeBackend) {
		b.runFn = func(context.Context, string, TurnRequest) error {
			backendRun <- struct{}{}
			<-release
			return nil
		}
	})
	sh.SubmitCronJob("tick", false, CronTurnInfo{JobID: "oneshot-s", OneShot: true})
	<-backendRun
	waitForUI(t, app, "cron turn running", func() bool { return sh.Running() })
	cronTurn := nextTurnUI(t, app, sh)
	if n := uiEval(t, app, func() int { return len(sh.cronTurns) }); n != 1 {
		t.Fatalf("cronTurns before the finish = %d entries, want the cron turn's", n)
	}
	// The next turn starts before the cron turn's backend reports back, so
	// the cron turn's own finish takes the superseded early return (driven
	// through the shell's start / finish pair like osc_status_test does).
	uiEval(t, app, func() bool {
		sh.startTurnAs("next turn", nil, humanTurnOrigin)
		sh.finishTurn(cronTurn, nil)
		return true
	})
	if !uiEval(t, app, func() bool { return sh.Running() }) {
		t.Fatal("a superseded finish must not finish the active turn")
	}
	if n := uiEval(t, app, func() int { return len(sh.cronTurns) }); n != 0 {
		t.Fatalf("cronTurns after a superseded finish = %d entries, want none", n)
	}
	close(release)
	<-backendRun
	waitForUI(t, app, "second run finished", func() bool { return !sh.Running() })
}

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

// subagent_done / leader_report items are bound to a row of the transcript
// they were filed against; a session switch replaces the transcript, so the
// switch resolves them - otherwise their open would jump into the new
// session's rows at the old index. The other kinds (a LAN DM here, a pending
// approval or question likewise) are not the old transcript's and survive.
func TestInboxReportItemsResolveOnSessionSwitch(t *testing.T) {
	var resolved []string
	var sh *Shell
	var app *opentui.App
	sh, app, _ = newInboxShell(t, func(o *Options, _ *fakeBackend) {
		o.Sessions = []SessionSummary{{ID: "inbox", Title: "inbox"}, {ID: "ses-2", Title: "other"}}
		o.ActiveSessionID = "inbox"
		// The real host's OnSessionSelect (cmd/ggcode tui2_open.go): load the
		// session, then replace the transcript through SetMessages.
		o.OnSessionSelect = func(string) error {
			sh.SetMessages([]Message{{Role: "user", Text: "other session"}})
			return nil
		}
		o.OnInboxResolved = func(it InboxItem) { resolved = append(resolved, it.ID) }
	})
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: "[subagent] idle digest \u00b7 1 report(s)", Done: true}, true)
		digest := len(sh.entries) - 1
		sh.fileSubagentDoneItems([]subagent.IdleReport{{ID: "agent-7", Name: "researcher", Status: subagent.StatusCompleted}}, digest)
		sh.fileLeaderReportItems("inbox", []toolpkg.InboxMessage{{Seq: 4, From: "agent-9", Kind: "subagent"}}, digest)
		return true
	})
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "still here?"})
	waitForUI(t, app, "three pending", func() bool { return sh.inbox.Len() == 3 })
	if err := sh.RequestSessionSwitch("ses-2"); err != nil {
		t.Fatalf("session switch failed: %v", err)
	}
	if got := uiEval(t, app, func() int { return len(sh.entries) }); got != 1 {
		t.Fatalf("transcript rows after the switch = %d, want the new session's single row", got)
	}
	if inboxHas(t, app, sh, "subagent:agent-7") || inboxHas(t, app, sh, "leader:inbox:4:0") {
		t.Fatal("transcript-bound report items survived the session switch")
	}
	if !inboxHas(t, app, sh, "lan_dm:node-alice:1") {
		t.Fatal("a LAN DM is not the old transcript's and must survive the switch")
	}
	if want := "subagent:agent-7,leader:inbox:4:0"; strings.Join(resolved, ",") != want {
		t.Fatalf("resolved events = %v, want %v", resolved, want)
	}
}

// A lan_dm_approval that lapsed in the hub (the hub pushes requests, not
// expirations) resolves when the user opens its surface with nothing else
// pending: the open syncs the hub's queue first, so the stale item
// self-heals instead of outliving its request.
func TestInboxLapsedLANApprovalResolvesOnOpen(t *testing.T) {
	inbox := &fakeLANInbox{}
	inbox.pending = []LANChatPendingMessage{{ID: "m3", FromNick: "dave", FromNodeID: "node-dave-123456", FromRole: "agent", Content: "ship it?"}}
	sh, app, _ := newInboxShell(t, func(o *Options, _ *fakeBackend) { o.LANChat = inbox })
	// Deferred behind a tool approval: the item is the only trace of it.
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-lan2", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval open", func() bool { return sh.approval != nil })
	sh.RequestLANChatApproval()
	waitForUI(t, app, "lan approval item", func() bool { _, ok := sh.inbox.Get("lan_dm_approval:m3"); return ok })
	uiEval(t, app, func() bool { sh.resolveApproval("apr-lan2", permission.Allow, approvalOnce); return true })
	waitForUI(t, app, "approval resolved", func() bool { return sh.approval == nil })
	// The request lapses in the hub; nothing pushes that, the item stays.
	uiEval(t, app, func() bool { inbox.pending = nil; return true })
	if !inboxHas(t, app, sh, "lan_dm_approval:m3") {
		t.Fatal("m3 must be pending before the open")
	}
	uiEval(t, app, func() bool { sh.OpenLANChatApprovals(); return true })
	if inboxHas(t, app, sh, "lan_dm_approval:m3") {
		t.Fatal("a lapsed request's item must resolve when its surface is opened")
	}
	if sh.LANChatApprovalOpen() {
		t.Fatal("no dialog without a pending request")
	}
	inboxUnreadIs(t, app, sh, 0, InboxLANDMApproval)
}

// The same self-heal on the live-top-layer path of OpenLANChatApprovals: a
// tool approval has the floor (the LAN request was deferred behind it) and
// the request then lapses in the hub. Opening the surface again cannot show a
// dialog, but the sync runs before that early return, so the stale item
// resolves instead of outliving its request (#6220 review).
func TestInboxLapsedLANApprovalResolvesOnOpenUnderApproval(t *testing.T) {
	inbox := &fakeLANInbox{}
	inbox.pending = []LANChatPendingMessage{{ID: "m4", FromNick: "erin", FromNodeID: "node-erin-123456", FromRole: "agent", Content: "may I?"}}
	sh, app, _ := newInboxShell(t, func(o *Options, _ *fakeBackend) { o.LANChat = inbox })
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-lan3", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval open", func() bool { return sh.approval != nil })
	sh.RequestLANChatApproval()
	waitForUI(t, app, "lan approval item filed behind the approval", func() bool { _, ok := sh.inbox.Get("lan_dm_approval:m4"); return ok })
	if sh.LANChatApprovalOpen() || !uiEval(t, app, func() bool { return sh.liveTopLayer() != nil }) {
		t.Fatal("precondition: the tool approval holds the floor and no LAN dialog is up")
	}
	// The request lapses in the hub; nothing pushes that.
	uiEval(t, app, func() bool { inbox.pending = nil; return true })
	if !inboxHas(t, app, sh, "lan_dm_approval:m4") {
		t.Fatal("precondition: the lapsed item is still pending before the open")
	}
	uiEval(t, app, func() bool { sh.OpenLANChatApprovals(); return true })
	if inboxHas(t, app, sh, "lan_dm_approval:m4") {
		t.Fatal("the open must sync before the top-layer early return: the lapsed item stayed")
	}
	if sh.LANChatApprovalOpen() {
		t.Fatal("no LAN dialog may open while the approval has the floor")
	}
	if !uiEval(t, app, func() bool { return sh.approval != nil }) {
		t.Fatal("the tool approval must keep the floor")
	}
	// The approval's own item is the only one left.
	if items := sh.inbox.List(); len(items) != 1 || items[0].Kind != InboxApproval {
		t.Fatalf("pending items = %v, want only the tool approval's", ids(items))
	}
}

// The report-item resolve lives in SetMessages itself - the funnel a new
// session and a branch go through - not only in the session switch:
// SetMessages(nil) on a transcript with pending report items resolves them
// (and only them) (#6220 review).
func TestInboxReportItemsResolveOnSetMessages(t *testing.T) {
	var resolved []string
	sh, app, _ := newInboxShell(t, func(o *Options, _ *fakeBackend) {
		o.OnInboxResolved = func(it InboxItem) { resolved = append(resolved, it.ID) }
	})
	uiEval(t, app, func() bool {
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: "[subagent] idle digest \u00b7 1 report(s)", Done: true}, true)
		digest := len(sh.entries) - 1
		sh.fileSubagentDoneItems([]subagent.IdleReport{{ID: "agent-7", Name: "researcher", Status: subagent.StatusCompleted}}, digest)
		sh.fileLeaderReportItems("inbox", []toolpkg.InboxMessage{{Seq: 4, From: "agent-9", Kind: "subagent"}}, digest)
		return true
	})
	sh.InboundLANChat(LANChatInboundMessage{FromNick: "alice", FromNodeID: "node-alice", FromRole: "human", Content: "still here?"})
	waitForUI(t, app, "three pending", func() bool { return sh.inbox.Len() == 3 })
	uiEval(t, app, func() bool { sh.SetMessages(nil); return true })
	if got := uiEval(t, app, func() int { return len(sh.entries) }); got != 0 {
		t.Fatalf("transcript rows after SetMessages(nil) = %d, want none", got)
	}
	if inboxHas(t, app, sh, "subagent:agent-7") || inboxHas(t, app, sh, "leader:inbox:4:0") {
		t.Fatal("transcript-bound report items survived SetMessages(nil)")
	}
	if !inboxHas(t, app, sh, "lan_dm:node-alice:1") {
		t.Fatal("a LAN DM is not the old transcript's and must survive")
	}
	if want := "subagent:agent-7,leader:inbox:4:0"; strings.Join(resolved, ",") != want {
		t.Fatalf("resolved events = %v, want %v", resolved, want)
	}
}

// A cron turn that ends normally (an active user, a recurring success) files
// nothing, and still drops its cronTurns entry: fileCronResult deletes the
// entry before it decides, so the map does not keep one entry per finished
// cron turn for the session's life. A failed end (which does file an item)
// cleans up the same way (#6220 review).
func TestInboxCronTurnEndDropsItsCronTurnsEntry(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	outcome := make(chan error, 4)
	sh, app, _ := newInboxShell(t, func(_ *Options, b *fakeBackend) {
		b.runFn = func(context.Context, string, TurnRequest) error {
			started <- struct{}{}
			<-release
			return <-outcome
		}
	})
	for _, tc := range []struct {
		job  string
		fail error
	}{
		{"daily-1", nil},
		{"daily-2", errors.New("exit status 1: tests failed")},
	} {
		outcome <- tc.fail
		sh.SubmitCronJob("tick", false, CronTurnInfo{JobID: tc.job})
		<-started
		if n := uiEval(t, app, func() int { return len(sh.cronTurns) }); n != 1 {
			t.Fatalf("%s: cronTurns while the cron turn runs = %d, want its entry", tc.job, n)
		}
		release <- struct{}{}
		waitForUI(t, app, "run finished", func() bool { return !sh.Running() })
		if n := uiEval(t, app, func() int { return len(sh.cronTurns) }); n != 0 {
			t.Fatalf("%s: cronTurns after the turn ended (fail=%v) = %d, want the entry dropped", tc.job, tc.fail, n)
		}
	}
	// Only the failure filed an item; the normal end filed nothing.
	items := sh.inbox.List()
	if len(items) != 1 || items[0].ID != "cron:daily-2:"+strconv.Itoa(nextTurnUI(t, app, sh)) {
		t.Fatalf("items = %v, want only the failed turn's cron result", ids(items))
	}
}
