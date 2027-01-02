// open regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/subagent"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// ---- from zz_connect_setoptions_test.go ----

// SetModelOptions replaces the snapshot the picker and the status dropdown read:
// a model the host adds (a /connect save, a discovery result) becomes pickable
// in an open /model picker and in the composer's model dropdown without a
// restart. Mutation: drop the refresh and both waitTexts time out.
func TestConnectSetModelOptionsRefreshesOpenPickerAndDropdown(t *testing.T) {
	sim := newSim(t, 110, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	var switched []string
	fb := &fakeBackend{info: SessionInfo{Vendor: "zai", Model: "m-a", Mode: "supervised"}}
	sh := New(Options{
		App: app, SessionName: "connect-setopts", Backend: fb, Vendor: "zai", Model: "m-a",
		ModelOptions: []ModelOption{{Vendor: "zai", Model: "m-a"}, {Vendor: "zai", Model: "m-b"}},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			switched = append(switched, vendor+"/"+model)
			mu.Unlock()
			fb.mu.Lock()
			fb.info.Model = model
			fb.mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "m-a ▾")

	// Open picker: the discovered model is not there yet.
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitForUI(t, app, "picker open", func() bool { return sh.modelOpen && len(sh.modelHits) == 2 })
	if screen := uiText(t, app, sim); strings.Contains(screen, "m-discovered") {
		t.Fatalf("m-discovered listed before SetModelOptions:\n%s", screen)
	}
	// The host calls from its callback (UI thread here); the call is marshalled
	// through s.ui so a background caller would be safe too.
	sh.SetModelOptions([]ModelOption{
		{Vendor: "zai", Model: "m-a"},
		{Vendor: "zai", Model: "m-b"},
		{Vendor: "zai", Model: "m-discovered"},
	})
	waitText(t, app, sim, "m-discovered")
	waitForUI(t, app, "picker re-filtered with the new option", func() bool {
		return len(sh.modelHits) == 3 && len(sh.modelSel.Items) == 3
	})
	// The new option is switchable from the still-open picker.
	sim.InjectKeyBytes([]byte("m-disc"))
	waitForUI(t, app, "filtered to the discovered model", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "switched to the discovered model", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(switched) == 1 && switched[0] == "zai/m-discovered"
	})
	waitNoText(t, app, sim, "Switch model")

	// The composer's status dropdown lists the new option as well.
	waitText(t, app, sim, "m-discovered ▾")
	clickStatusSegment(t, app, sim, sh.modelText.Node)
	waitForUI(t, app, "model dropdown open", func() bool { return sh.liveTopLayer() != nil && sh.modelDropdown != nil })
	sh.SetModelOptions([]ModelOption{
		{Vendor: "zai", Model: "m-discovered"},
		{Vendor: "openai", Model: "gpt-late"},
	})
	waitText(t, app, sim, "gpt-late")
	waitForUI(t, app, "dropdown rows rebuilt in place", func() bool {
		// two models plus the "Search models" picker entry
		return sh.modelDropdown != nil && len(sh.modelDropdown.Select.Items) == 3 &&
			sh.modelDropdown.Select.Items[1].Label == "gpt-late"
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "dropdown closed and tracked pointer cleared", func() bool { return sh.modelDropdown == nil })
}

// SetModelOptions keeps a nil-safe path for a host that calls it before the
// app started (no ready channel yet): the snapshot is applied inline.
func TestConnectSetModelOptionsBeforeRunAppliesInline(t *testing.T) {
	sim := newSim(t, 80, 24)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "connect-setopts-early", Backend: &fakeBackend{}})
	sh.SetModelOptions([]ModelOption{{Vendor: "v", Model: "late-model"}})
	if len(sh.modelOptions) != 1 || sh.modelOptions[0].Model != "late-model" {
		t.Fatalf("modelOptions not applied inline before run: %+v", sh.modelOptions)
	}
}

// ---- from zz_inbox_shell_test.go ----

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

// badgeValue reads the inbox's sidebar row text on the UI thread (for wait
// conditions): the unread count with its top kind, empty without unread items.
// (The status bar badge became this dashboard row - owner report 2027-01-02.)
func badgeValue(sh *Shell) string {
	return sh.inboxBadgeTextValue()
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

// ---- from zz_mcp_oauth_restart_test.go ----

// registerWaitingFlow registers a login flow the way mcpOAuthStart does, minus
// the goroutine, so a test can drive the flow's transitions itself. The ctx is
// the one cancel ends; the test must cancel it (t.Cleanup) when it is done.
func registerWaitingFlow(t *testing.T, sh *Shell, name string) (*mcpOAuthFlow, context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	fl := &mcpOAuthFlow{cancel: cancel, state: mcpOAuthWaiting, startedAt: time.Now()}
	if sh.mcpOAuth == nil {
		sh.mcpOAuth = map[string]*mcpOAuthFlow{}
	}
	sh.mcpOAuth[name] = fl
	t.Cleanup(cancel)
	return fl, ctx
}

func lastToastMessage(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

// A4 (#6224 review): `l` on an authorized flow was a dead key. When the
// post-save reconnect is refused and the host still reports OAuthRequired, the
// banner stays "authorized · reconnecting..." - `l` now restarts the login
// like it does for an expired one. Once the server no longer asks for a login
// the key stays silent.
func TestMCPOAuthLoginKeyRestartsAuthorizedFlowWhenServerStillRequiresAuth(t *testing.T) {
	cases := []struct {
		name         string
		info         MCPInfo
		wantRestarts int32
	}{
		{"still OAuth-required: l restarts", MCPInfo{Name: "srv", Transport: "http", OAuthRequired: true, Pending: true}, 1},
		{"not asking for a login: l stays silent", MCPInfo{Name: "srv", Transport: "http", Pending: true}, 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 100, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			var calls atomic.Int32
			sh := New(Options{
				App: app, SessionName: "mcp-oauth-restart", Backend: &fakeBackend{},
				MCPProvider: func() []MCPInfo { return []MCPInfo{tc.info} },
				OnMCPOAuthLogin: func(ctx context.Context, _ string, _ func(MCPOAuthPrompt)) error {
					calls.Add(1)
					<-ctx.Done() // a login that waits for the panel
					return ctx.Err()
				},
			})
			stop := startRun(t, app)
			defer stop()
			uiEval(t, app, func() bool { sh.OpenMCP(); return true })
			waitForUI(t, app, "/mcp open", func() bool { return sh.liveTopLayer() != nil })
			t.Cleanup(func() { sh.mcpOAuthCancelAll() })

			// The login succeeded; the server is still parked. (mcpOAuthFinished
			// releases the finished flow's ctx itself, so the restart is pinned
			// by the flow object and the login call, not by the old ctx.)
			fl, _ := registerWaitingFlow(t, sh, "srv")
			uiEval(t, app, func() bool { sh.mcpOAuthFinished("srv", fl, nil); return true })
			if fl.state != mcpOAuthAuthorized {
				t.Fatalf("precondition: state = %q, want authorized", fl.state)
			}
			if got := lastToastMessage(sh); !strings.Contains(got, "authenticated successfully") {
				t.Fatalf("precondition: toast = %q", got)
			}
			toastsBefore := len(sh.toastHistorySnapshot())

			uiEval(t, app, func() bool { sh.mcpOAuthLoginKey("srv"); return true })
			if tc.wantRestarts == 0 {
				if n := calls.Load(); n != 0 {
					t.Fatalf("login calls = %d, want 0: a connected server has nothing to log in to", n)
				}
				if got := sh.mcpOAuth["srv"]; got != fl || fl.state != mcpOAuthAuthorized {
					t.Fatalf("flow = %+v, want the authorized flow untouched", got)
				}
				if n := len(sh.toastHistorySnapshot()); n != toastsBefore {
					t.Fatalf("a silent key toasted %q", lastToastMessage(sh))
				}
				return
			}
			waitForUI(t, app, "the restarted login to start", func() bool { return calls.Load() == 1 })
			got := sh.mcpOAuth["srv"]
			if got == nil || got == fl {
				t.Fatalf("flow = %p, want a fresh flow (old %p)", got, fl)
			}
			if got.state != mcpOAuthWaiting {
				t.Fatalf("state = %q, want waiting", got.state)
			}
			if n := len(sh.toastHistorySnapshot()); n != toastsBefore {
				t.Fatalf("the restart toasted %q; the new flow's own status line is enough", lastToastMessage(sh))
			}
		})
	}
}

// A5 (#6224 review): OpenMCPForm closes the panel with the keep flag so a
// login survives the edit round trip. When the server is not found the form
// does not open and nothing reopens the panel - the kept flows used to keep
// polling with no panel to cancel or show them. They are now cancelled like a
// plain panel close would have; the existing-server round trip keeps them.
func TestOpenMCPFormMissingServerCancelsKeptFlows(t *testing.T) {
	cases := []struct {
		name          string
		edit          string
		wantCancelled bool
	}{
		{"missing server: the kept flows end", "ghost", true},
		{"existing server: the keep-flag contract holds", "srv", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 100, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			cancelled := make(chan struct{}, 1)
			sh := New(Options{
				App: app, SessionName: "mcp-oauth-form", Backend: &fakeBackend{},
				MCPProvider: func() []MCPInfo {
					return []MCPInfo{{Name: "srv", Transport: "http", OAuthRequired: true}}
				},
				MCPConfigProvider: func() []MCPServerConfigInfo {
					return []MCPServerConfigInfo{{Name: "srv", Type: "http", URL: "http://127.0.0.1:1/mcp"}}
				},
				OnMCPSave: func(MCPServerConfigInfo) error { return nil },
				OnMCPOAuthLogin: func(ctx context.Context, _ string, _ func(MCPOAuthPrompt)) error {
					<-ctx.Done() // the device poll, from the panel's point of view
					select {
					case cancelled <- struct{}{}:
					default:
					}
					return ctx.Err()
				},
			})
			stop := startRun(t, app)
			defer stop()
			uiEval(t, app, func() bool { sh.OpenMCP(); return true })
			waitForUI(t, app, "/mcp open", func() bool { return sh.liveTopLayer() != nil })
			uiEval(t, app, func() bool { sh.mcpOAuthStart("srv"); return true })
			waitForUI(t, app, "the login to start", func() bool { return sh.mcpOAuth["srv"] != nil })
			t.Cleanup(func() { sh.mcpOAuthCancelAll() })

			uiEval(t, app, func() bool { sh.OpenMCPForm(tc.edit); return true })
			if !tc.wantCancelled {
				// The form opened on top of the closed panel; the flow and its
				// ctx live on until the form closes and the panel reopens.
				select {
				case <-cancelled:
					t.Fatal("the edit round trip cancelled a kept flow")
				case <-time.After(300 * time.Millisecond):
				}
				if sh.mcpForm == nil {
					t.Fatal("the edit form did not open")
				}
				if fl := sh.mcpOAuth["srv"]; fl == nil || fl.state != mcpOAuthWaiting {
					t.Fatalf("flow = %+v, want the waiting flow kept", fl)
				}
				uiEval(t, app, func() bool { sh.mcpForm.dlg.Close(); return true })
				waitForUI(t, app, "the panel to reopen", func() bool { return sh.mcpPanel != nil })
				return
			}
			select {
			case <-cancelled:
			case <-time.After(2 * time.Second):
				t.Fatal("the kept flow kept polling with no panel to cancel it")
			}
			waitForUI(t, app, "the flows to be forgotten", func() bool { return len(sh.mcpOAuth) == 0 })
			if sh.mcpForm != nil {
				t.Fatal("a form for a missing server must not open")
			}
			if sh.mcpPanel != nil {
				t.Fatal("the panel must stay closed: the form was the reason it closed")
			}
			if got := lastToastMessage(sh); got != "MCP server not found" {
				t.Fatalf("toast = %q, want the missing-server notice", got)
			}
		})
	}
}

// #6228 review: the missing-server notice goes through trUI.
func TestOpenMCPFormMissingServerToastLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-oauth-form-zh", Backend: &fakeBackend{}, Language: "zh",
		MCPProvider: func() []MCPInfo {
			return []MCPInfo{{Name: "srv", Transport: "http"}}
		},
		MCPConfigProvider: func() []MCPServerConfigInfo {
			return []MCPServerConfigInfo{{Name: "srv", Type: "http", URL: "http://127.0.0.1:1/mcp"}}
		},
		OnMCPSave: func(MCPServerConfigInfo) error { return nil },
	})
	stop := startRun(t, app)
	defer stop()
	uiEval(t, app, func() bool { sh.OpenMCPForm("ghost"); return true })
	waitForUI(t, app, "the missing-server toast", func() bool { return lastToastMessage(sh) != "" })
	if got := lastToastMessage(sh); got != "未找到 MCP 服务器" {
		t.Fatalf("toast = %q, want the zh missing-server notice", got)
	}
}

// A2 on the finished path (#6224 review): the host's expired text lands the
// flow in its expired state (the `l` retry) with no endpoint in the status
// line or the toast; a cancelled login never reads as expired - on a live
// flow it is a plain failure, and after the panel close dropped the flows the
// late result is a no-op. A1: the generic login-failure text reaches the
// status line and the toast verbatim, with nothing appended.
func TestMCPOAuthFinishedExpiredTextAndCancelledError(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-oauth-finished", Backend: &fakeBackend{},
		MCPProvider: func() []MCPInfo { return []MCPInfo{{Name: "srv", Transport: "http", OAuthRequired: true}} },
	})
	stop := startRun(t, app)
	defer stop()

	finish := func(err error) *mcpOAuthFlow {
		t.Helper()
		fl, _ := registerWaitingFlow(t, sh, "srv")
		uiEval(t, app, func() bool { sh.mcpOAuthFinished("srv", fl, err); return true })
		return fl
	}

	fl := finish(errors.New("Device code expired, please try again"))
	if fl.state != mcpOAuthExpired {
		t.Fatalf("state = %q, want expired", fl.state)
	}
	const expiredStatus = "MCP OAuth failed for srv: Device code expired, please try again"
	if sh.statusRaw != expiredStatus || lastToastMessage(sh) != expiredStatus {
		t.Fatalf("status %q / toast %q, want %q", sh.statusRaw, lastToastMessage(sh), expiredStatus)
	}

	// A1: the host's generic text, exactly as sent.
	if fl := finish(errors.New("Login failed; see the debug log for details")); fl.state != mcpOAuthFailed {
		t.Fatalf("state = %q, want failed", fl.state)
	}
	if want := "MCP OAuth failed for srv: Login failed; see the debug log for details"; sh.statusRaw != want || lastToastMessage(sh) != want {
		t.Fatalf("status %q / toast %q, want %q", sh.statusRaw, lastToastMessage(sh), want)
	}
	for _, text := range []string{sh.statusRaw, lastToastMessage(sh)} {
		if strings.Contains(text, "://") || strings.Contains(text, "dial tcp") {
			t.Fatalf("%q carries an endpoint", text)
		}
	}

	// A raw cancel on a flow the panel still holds: never the expired state.
	if fl := finish(context.Canceled); fl.state != mcpOAuthExpired {
		t.Logf("cancel on a live flow lands in %q (not expired), as wanted", fl.state)
	} else {
		t.Fatal("a cancelled login must not read as expired")
	}
	if strings.Contains(strings.ToLower(sh.statusRaw+lastToastMessage(sh)), "expired") {
		t.Fatalf("a cancelled login reads as expired: %q", sh.statusRaw)
	}

	// The real close path: the panel close cancelled and dropped the flows;
	// the goroutine's late result finds no flow and does nothing.
	sh.mcpOAuthCancelAll()
	statusBefore, toastsBefore := sh.statusRaw, len(sh.toastHistorySnapshot())
	uiEval(t, app, func() bool { sh.mcpOAuthFinished("srv", fl, context.Canceled); return true })
	if len(sh.mcpOAuth) != 0 {
		t.Fatalf("a late result resurrected the flows: %v", sh.mcpOAuth)
	}
	if sh.statusRaw != statusBefore || len(sh.toastHistorySnapshot()) != toastsBefore {
		t.Fatalf("a late cancelled result reached the UI: status %q, toast %q", sh.statusRaw, lastToastMessage(sh))
	}
}

// The generic text the host sends for an unmapped failure is an exact zh table
// key, so a zh session sees it translated in the status line and the toast.
func TestMCPOAuthGenericFailureTextLocalizedZh(t *testing.T) {
	cases := []struct{ key, want string }{
		{"Login failed; see the debug log for details", "登录失败；详情见调试日志"},
		{"Device code expired, please try again", "设备码已过期，请重试"},
		{"Login timed out; check the connection and try again", "登录超时；请检查网络连接后重试"},
		{"MCP server not found", "未找到 MCP 服务器"},
	}
	for _, tc := range cases {
		sh := &Shell{language: "zh"}
		if got := sh.trUI(tc.key); got != tc.want {
			t.Fatalf("trUI(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

// D7 (#6232 A8b-4): the create / update toasts after an MCP form save are
// translated (they used to be "Created MCP server <name>" verbatim); the
// status line reads its key through SetStatus, which needed the catalog entry.
func TestOpenMCPFormSaveToastsLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-form-save-zh", Backend: &fakeBackend{}, Language: "zh",
		MCPProvider: func() []MCPInfo { return nil },
		MCPConfigProvider: func() []MCPServerConfigInfo {
			return []MCPServerConfigInfo{{Name: "srv", Type: "stdio", Command: "npx"}}
		},
		OnMCPSave: func(MCPServerConfigInfo) error { return nil },
	})
	stop := startRun(t, app)
	defer stop()

	status := func() string {
		var got string
		uiEval(t, app, func() bool { got = sh.statusText.Value; return true })
		return got
	}
	uiEval(t, app, func() bool { sh.OpenMCPForm(""); return true })
	waitForUI(t, app, "create form open", func() bool { return sh.mcpForm != nil })
	uiEval(t, app, func() bool {
		sh.mcpForm.name.SetValue("demo")
		sh.mcpForm.command.SetValue("npx")
		sh.saveMCPForm(sh.mcpForm)
		return true
	})
	waitForUI(t, app, "create toast", func() bool { return lastToastMessage(sh) != "" })
	if got := lastToastMessage(sh); got != "已创建 MCP 服务器 demo" {
		t.Fatalf("create toast = %q, want the zh text", got)
	}
	if got := status(); got != "MCP 服务器已创建" {
		t.Fatalf("create status = %q, want the zh text", got)
	}

	uiEval(t, app, func() bool { sh.OpenMCPForm("srv"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.mcpForm != nil && sh.mcpForm.editName == "srv" })
	uiEval(t, app, func() bool {
		sh.saveMCPForm(sh.mcpForm)
		return true
	})
	waitForUI(t, app, "update toast", func() bool {
		return lastToastMessage(sh) != "" && lastToastMessage(sh) != "已创建 MCP 服务器 demo"
	})
	if got := lastToastMessage(sh); got != "已更新 MCP 服务器 srv" {
		t.Fatalf("update toast = %q, want the zh text", got)
	}
	if got := status(); got != "MCP 服务器已更新" {
		t.Fatalf("update status = %q, want the zh text", got)
	}
}
