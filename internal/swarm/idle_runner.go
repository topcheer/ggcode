package swarm

import (
	"context"
	"errors"
	"fmt"
	runtimedebug "runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/util"
)

// teammateSegmentFlush is the max wall-clock window an open text/reasoning
// segment may buffer before it is cut into a ring event. Var so tests can shorten it.
var teammateSegmentFlush = 2 * time.Second

func runTeammateLoop(
	ctx context.Context,
	tm *Teammate,
	team *Team,
	agent AgentRunner,
	mgr *Manager,
	onEvent func(Event),
	taskTimeout time.Duration,
) {

	defer func() {
		if r := recover(); r != nil {
			debug.Log("swarm", "teammate panic recovered teammate=%s error=%v stack=%s", tm.ID, r, string(runtimedebug.Stack()))

			rollbackClaimedTask(mgr, team, tm)
			// Persistent teams P1: a panicked teammate gets a crashed journal
			// footer so RestoreTeam WARNs instead of assuming a clean exit.
			if mgr != nil {
				mgr.flushTeammateFooter(tm, "crashed")
				// 3b: a crashed teammate is gone for good from the loop's
				// point of view - return every other task it still owns to
				// the board so the team keeps making progress. The claimed
				// task was just rolled back above (owner cleared), so this
				// only touches queued/rework work.
				mgr.reassignTeammateTasks(team.ID, tm.ID, reassignReasonCrash)
			}
			tm.setStatus(TeammateShuttingDown)
			if onEvent != nil {
				onEvent(Event{
					Type:       "teammate_shutdown",
					TeamID:     team.ID,
					TeammateID: tm.ID,
					Error:      fmt.Errorf("teammate panic: %v", r),
					Timestamp:  time.Now(),
				})
			}
		}

		// #4367: record CurrentTaskID IMMEDIATELY after the claim succeeds,
		// before any code that can panic (probe consumption, onEvent external
		// callback, prompt building). The deferred rollbackClaimedTask reads
		// this field; with the old late write, a panic in that window rolled
		// back a no-op (ID still "" from the previous terminal clear) and the
		// task leaked in_progress forever (#1688 regression).

		tm.mu.Lock()
		if tm.done != nil {
			select {
			case <-tm.done:
			default:
				close(tm.done)
			}
		}
		tm.mu.Unlock()
	}()

	tm.mu.Lock()
	tm.StartedAt = time.Now()
	tm.LastActiveAt = tm.StartedAt
	tm.mu.Unlock()

	pollInterval := mgr.cfg.PollInterval
	if pollInterval <= 0 {
		pollInterval = 5 * time.Second
	}
	poller := time.NewTicker(pollInterval)
	defer poller.Stop()

	for {
		select {
		case <-ctx.Done():
			return

		case msg, ok := <-tm.Inbox:
			if !ok {

				return
			}
			switch msg.Type {
			case "shutdown":
				return
			case "task_available":
				if ctx.Err() != nil {
					return
				}

				if tm.getStatus() == TeammateIdle {
					tryClaimPendingTask(ctx, tm, team, agent, mgr, onEvent, taskTimeout)
				}
			case "task", "message", "":
				if ctx.Err() != nil {
					return
				}
				handleMessage(ctx, tm, team, agent, mgr, onEvent, taskTimeout, msg)
			}

		case <-poller.C:
			if ctx.Err() != nil {
				return
			}

			if tm.getStatus() != TeammateIdle {
				continue
			}
			tryClaimPendingTask(ctx, tm, team, agent, mgr, onEvent, taskTimeout)
		}
	}
}

func handleMessage(
	ctx context.Context,
	tm *Teammate,
	team *Team,
	agent AgentRunner,
	mgr *Manager,
	onEvent func(Event),
	taskTimeout time.Duration,
	msg MailMessage,
) {
	tm.touchActive()
	if agent == nil {
		if onEvent != nil {
			onEvent(Event{
				Type:       "teammate_error",
				TeamID:     team.ID,
				TeammateID: tm.ID,
				Error:      fmt.Errorf("teammate %q has no agent (factory or toolBuilder may be nil)", tm.ID),
				Timestamp:  time.Now(),
			})
		}

		if msg.ReplyTo != nil {
			select {
			case msg.ReplyTo <- TaskResult{Error: fmt.Errorf("teammate %q has no agent", tm.ID)}:
			case <-ctx.Done():
			}
		}
		return
	}

	tm.mu.Lock()
	currentTaskID := tm.CurrentTaskID
	tm.CurrentTaskID = ""
	tm.mu.Unlock()
	tm.setStatus(TeammateWorking)
	tm.setCurrentTask(util.Truncate(msg.Content, 100))

	if onEvent != nil {
		onEvent(Event{
			Type:         "teammate_working",
			TeamID:       team.ID,
			TeammateID:   tm.ID,
			TeammateName: tm.Name,
			Timestamp:    time.Now(),
		})
	}

	result, taskErr := executeTask(ctx, agent, msg, tm, onEvent, team, taskTimeout)

	// Direct-delivered board tasks (swarm_task_create with assignee) carry
	// their task ID on the message. Mark the board task delivered here -
	// historically this path only replied to the leader and never touched
	// the board, so finished direct tasks stayed pending forever and every
	// restart re-claimed and re-ran them.
	//
	// Review gate: a successful delivery is NOT acceptance. The task enters
	// pending_review and dependents stay blocked until a reviewer approves.
	deliveredForReview := false
	if msg.TaskID != "" && taskErr == nil && ctx.Err() == nil {
		if board := mgr.GetTaskManager(team.ID); board != nil {
			pending := task.StatusPending
			inProgress := task.StatusInProgress
			if existing, ok := board.Get(msg.TaskID); ok &&
				(existing.Status == pending || existing.Status == inProgress) {
				if strings.TrimSpace(result) == "" {
					// Empty output is not a delivery: never queue it for review.
					parkEmptyDirectDelivery(board, tm, msg.TaskID, existing)
				} else {
					owner := tm.ID
					pendingReview := task.StatusPendingReview
					// CAS from the observed status first, then the two legal
					// pre-delivery states (claimed / never claimed). Either way
					// the task lands in pending_review with the delivering
					// teammate as owner.
					moved := false
					for _, from := range []task.TaskStatus{existing.Status, inProgress, pending} {
						fromStatus := from
						if _, uerr := board.Update(msg.TaskID, task.UpdateOptions{
							ExpectedStatus: &fromStatus,
							Owner:          &owner,
							Status:         &pendingReview,
							Metadata:       map[string]string{"review_state": "pending_review"},
						}); uerr == nil {
							moved = true
							break
						}
					}
					if moved {
						deliveredForReview = true
						// Stale-results fix: the direct-delivery path
						// historically only flipped the board status and never
						// archived the output, while the claim path
						// (persistTaskResult above) did. GetTeammateTaskResult
						// prefers the newest board-archived result, so once ONE
						// task had a stored result every later direct-delivered
						// task reported that old output forever. Archive here to
						// keep both paths equivalent.
						persistTaskResult(board, msg.TaskID, result)
						debug.Log("swarm", "teammate %s direct-task %s delivered (pending_review)", tm.ID, msg.TaskID)
					} else {
						debug.Log("swarm", "teammate %s direct-task %s delivery transition failed (task changed externally)", tm.ID, msg.TaskID)
					}
				}
			}
		}
	}

	if msg.ReplyTo != nil {
		select {
		case msg.ReplyTo <- TaskResult{Output: result, Error: taskErr}:
		case <-ctx.Done():

		}
	}

	tm.setLastResult(result)

	debug.Log("swarm", "teammate %s setLastResult len=%d", tm.ID, len(result))

	tm.touchActive()

	// Auto done-summary back-report: after a successful task, drop a short
	// completion note into the leader's inbox so persistent-team leads see
	// finished work without polling teammate_results. Empty output is a failed
	// delivery, not completion: no done note. Direct-inbox board tasks carry
	// their id on the message (CurrentTaskID is only set by the claim path),
	// so fall back to msg.TaskID.
	if taskErr == nil && ctx.Err() == nil && strings.TrimSpace(result) != "" {
		summaryTaskID := currentTaskID
		if summaryTaskID == "" {
			summaryTaskID = msg.TaskID
		}
		sendDoneSummaryToLeader(mgr, team, tm, summaryTaskID, result, deliveredForReview)
	}

	if ctx.Err() != nil {
		tm.setStatus(TeammateShuttingDown)
		return
	}
	tm.setStatus(TeammateIdle)
	tm.setCurrentTask("")

	if onEvent != nil {
		onEvent(Event{
			Type:         "teammate_idle",
			TeamID:       team.ID,
			TeammateID:   tm.ID,
			TeammateName: tm.Name,
			Result:       util.Truncate(result, 500),
			Error:        taskErr,
			Timestamp:    time.Now(),
		})
	}
}

func tryClaimPendingTask(
	ctx context.Context,
	tm *Teammate,
	team *Team,
	agent AgentRunner,
	mgr *Manager,
	onEvent func(Event),
	taskTimeout time.Duration,
) {

	if agent == nil {
		return
	}

	if !teammateClaimAllowed(tm.ID) {
		return
	}

	tmMgr := mgr.GetTaskManager(team.ID)
	if tmMgr == nil {
		return
	}

	pending := task.StatusPending
	inProgress := task.StatusInProgress
	eligible := make([]task.Task, 0, 8)
	for _, tk := range tmMgr.List() {
		if tk.Status != pending {
			continue
		}
		// A permanent failure parked the task with permanent_error; a pending
		// status keeps it visible on the board, but it must never be re-run
		// (empty deliveries and other exhausted retries park this way).
		if _, parked := tk.Metadata["permanent_error"]; parked {
			continue
		}

		if assignee, ok := tk.Metadata["assignee"]; ok && assignee != "" && assignee != tm.ID {
			continue
		}

		if !allBlockersComplete(tmMgr, tk) {
			continue
		}
		eligible = append(eligible, tk)
	}
	if len(eligible) == 0 {
		return
	}
	now := time.Now()
	for _, tk := range eligible {
		markStarved(tmMgr, tk, now)
	}
	sortClaimable(eligible, now)

	for _, tk := range eligible {

		owner := tm.ID
		claimed, err := tmMgr.Update(tk.ID, task.UpdateOptions{
			ExpectedStatus: &pending,
			Status:         &inProgress,
			Owner:          &owner,
		})
		if err != nil {

			continue
		}

		tm.mu.Lock()
		tm.CurrentTaskID = claimed.ID
		tm.mu.Unlock()
		tm.touchActive()

		teammateConsumeProbe(tm.ID)
		if onEvent != nil {
			onEvent(Event{Type: "team_board_updated", TeamID: team.ID, Timestamp: time.Now()})
		}

		prompt := buildTaskPrompt(claimed) + depFindingsPrompt(tmMgr, claimed)

		tm.setStatus(TeammateWorking)
		tm.setCurrentTask(util.Truncate(claimed.Subject, 100))

		if onEvent != nil {
			onEvent(Event{
				Type:         "teammate_working",
				TeamID:       team.ID,
				TeammateID:   tm.ID,
				TeammateName: tm.Name,
				Timestamp:    time.Now(),
			})
		}

		msg := MailMessage{Content: prompt, Type: "task"}
		result, taskErr := executeTask(ctx, agent, msg, tm, onEvent, team, taskTimeout)

		tm.setLastResult(result)

		if ctx.Err() != nil {
			ctxCancelRollbackTask(tmMgr, claimed, tm)
			if onEvent != nil {
				onEvent(Event{Type: "team_board_updated", TeamID: team.ID, Timestamp: time.Now()})
			}
			tm.setStatus(TeammateShuttingDown)
			return
		}

		if taskErr != nil && errors.Is(taskErr, errTaskTimeout) {
			// A timeout is not transient: the task needed more than
			// teammate_timeout, and the transient retry ladder re-ran it to the
			// same wall maxTransientTaskRetries times (3x tokens). Park it for the
			// leader, who can re-dispatch with a larger timeout if the work is real.
			parkTimedOutTask(tmMgr, tm, claimed, taskErr)
		} else if taskErr != nil {

			fc := provider.ClassifyLLMError(taskErr)
			if fc == provider.FailureQuota || fc == provider.FailureAuth {

				completed := task.StatusCompleted
				errMsg := util.Truncate(taskErr.Error(), 200)
				meta := map[string]string{"permanent_error": fc.String(), "error": errMsg}
				meta = attachAttribution(meta, buildFailureAttribution(tm, claimed.ID, taskErr))
				if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{

					// #4672: CAS guard - an external terminal write (team review
					// approve, manual /task, RestoreJSON) during execution must not
					// be overwritten; mirrors rollbackClaimedTask (#2579).

					ExpectedStatus: &inProgress,
					Status:         &completed,
					Metadata:       meta,
				}); uerr != nil {
					debug.Log("swarm", "teammate %s permanent-failure park of %s failed: %v", tm.ID, claimed.ID, uerr)
				}
				debug.Log("swarm", "teammate %s task %s permanently failed (%s): %v",
					tm.ID, claimed.ID, fc, taskErr)
			} else {

				attempts := 0
				if v, ok := claimed.Metadata["retry_attempts"]; ok {
					if n, err := strconv.Atoi(v); err == nil {
						attempts = n
					}
				}
				attempts++
				if attempts >= maxTransientTaskRetries {
					completed := task.StatusCompleted
					errMsg := util.Truncate(taskErr.Error(), 200)
					meta := map[string]string{
						"permanent_error": "max_retries_exceeded",
						"error":           errMsg,
						"retry_attempts":  strconv.Itoa(attempts),
					}
					meta = attachAttribution(meta, buildFailureAttribution(tm, claimed.ID, taskErr))
					if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
						ExpectedStatus: &inProgress,
						Status:         &completed,
						Metadata:       meta,
					}); uerr != nil {
						debug.Log("swarm", "teammate %s max-retries park of %s failed: %v", tm.ID, claimed.ID, uerr)
					}
					debug.Log("swarm", "teammate %s task %s exceeded %d transient retries, parking as completed(max_retries): %v",
						tm.ID, claimed.ID, maxTransientTaskRetries, taskErr)
				} else {
					pending := task.StatusPending
					owner := ""
					if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
						ExpectedStatus: &inProgress,
						Status:         &pending,
						Owner:          &owner,
						Metadata:       map[string]string{"retry_attempts": strconv.Itoa(attempts)},
					}); uerr != nil {
						debug.Log("swarm", "teammate %s transient rollback of %s failed: %v", tm.ID, claimed.ID, uerr)
					}
				}
			}
		} else if strings.TrimSpace(result) == "" {
			// Empty output is a failed delivery, not a reviewable one.
			parkEmptyDelivery(tmMgr, tm, claimed)
		} else {
			pendingReview := task.StatusPendingReview
			if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
				ExpectedStatus: &inProgress,
				Status:         &pendingReview,
				Metadata:       map[string]string{"review_state": "pending_review"},
			}); uerr != nil {
				debug.Log("swarm", "teammate %s delivery of %s into pending_review failed: %v", tm.ID, claimed.ID, uerr)
			}

			persistTaskResult(tmMgr, claimed.ID, result)

			// Board tasks carry a real task ID: mail the same done-summary
			// note to the leader as the direct-inbox path does.
			sendDoneSummaryToLeader(mgr, team, tm, claimed.ID, result, true)
		}
		if onEvent != nil {
			onEvent(Event{Type: "team_board_updated", TeamID: team.ID, Timestamp: time.Now()})
		}
		tm.setStatus(TeammateIdle)
		tm.setCurrentTask("")

		tm.mu.Lock()
		tm.CurrentTaskID = ""
		tm.mu.Unlock()
		tm.touchActive()

		if onEvent != nil {
			onEvent(Event{
				Type:         "teammate_idle",
				TeamID:       team.ID,
				TeammateID:   tm.ID,
				TeammateName: tm.Name,
				Result:       util.Truncate(result, 500),
				Error:        taskErr,
				Timestamp:    time.Now(),
			})
		}

		return
	}
}

const maxTransientTaskRetries = 3

// errTaskTimeout marks a teammate task that hit teammate_timeout (executeTask
// wraps the run error with it); the claim path parks such a task instead of
// retrying it.
var errTaskTimeout = errors.New("teammate task exceeded time limit")

// parkTimedOutTask parks a task that hit teammate_timeout as completed with
// permanent_error=timeout. A timeout is not a transient failure: re-running the
// task spends the same tokens to hit the same wall, so the transient retry
// ladder only multiplied the cost; the idle poller skips permanent_error tasks,
// and the leader re-dispatches with a larger timeout if the work is real.
func parkTimedOutTask(tmMgr *task.Manager, tm *Teammate, claimed task.Task, taskErr error) {
	completed := task.StatusCompleted
	inProgress := task.StatusInProgress
	errMsg := util.Truncate(taskErr.Error(), 200)
	meta := map[string]string{"permanent_error": "timeout", "error": errMsg}
	meta = attachAttribution(meta, buildFailureAttribution(tm, claimed.ID, taskErr))
	if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
		ExpectedStatus: &inProgress,
		Status:         &completed,
		Metadata:       meta,
	}); uerr != nil {
		debug.Log("swarm", "teammate %s timeout park of %s failed: %v", tm.ID, claimed.ID, uerr)
	}
	debug.Log("swarm", "teammate %s task %s exceeded teammate_timeout, parked as completed(timeout): %v", tm.ID, claimed.ID, taskErr)
}

// emptyDeliveryError is recorded on the board when a teammate returns no usable
// output. Empty output is never a delivery: it must not enter pending_review
// (or be reported as completed), so it follows the transient retry path.
const emptyDeliveryError = "empty result: teammate returned no output"

// emptyDeliveryMetadata increments the retry counter and records why the task
// did not reach review. At the retry cap the task is parked with
// permanent_error=empty_result; the idle poller skips permanent_error tasks, so
// it stays visible but is not re-run forever.
func emptyDeliveryMetadata(previous map[string]string) (map[string]string, int) {
	attempts := 0
	if v, ok := previous["retry_attempts"]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			attempts = n
		}
	}
	attempts++
	meta := map[string]string{
		"empty_result":   "true",
		"error":          emptyDeliveryError,
		"retry_attempts": strconv.Itoa(attempts),
	}
	if attempts >= maxTransientTaskRetries {
		meta["permanent_error"] = "empty_result"
	}
	return meta, attempts
}

// parkEmptyDelivery applies the transient retry path to a claimed run that
// produced no output: back to pending (never pending_review/completed), with
// the reason on the board.
func parkEmptyDelivery(tmMgr *task.Manager, tm *Teammate, claimed task.Task) {
	meta, attempts := emptyDeliveryMetadata(claimed.Metadata)
	inProgress := task.StatusInProgress
	pending := task.StatusPending
	owner := ""
	if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
		ExpectedStatus: &inProgress,
		Status:         &pending,
		Owner:          &owner,
		Metadata:       meta,
	}); uerr != nil {
		debug.Log("swarm", "teammate %s empty-delivery rollback of %s failed: %v", tm.ID, claimed.ID, uerr)
		return
	}
	debug.Log("swarm", "teammate %s task %s returned an empty result (attempt %d/%d): back to pending, not reviewed",
		tm.ID, claimed.ID, attempts, maxTransientTaskRetries)
}

// parkEmptyDirectDelivery is the direct-inbox twin of parkEmptyDelivery: the
// task returns to pending for a retry and never enters review.
func parkEmptyDirectDelivery(board *task.Manager, tm *Teammate, taskID string, existing task.Task) {
	meta, attempts := emptyDeliveryMetadata(existing.Metadata)
	inProgress := task.StatusInProgress
	pending := task.StatusPending
	owner := ""
	for _, from := range []task.TaskStatus{existing.Status, inProgress, pending} {
		fromStatus := from
		if _, uerr := board.Update(taskID, task.UpdateOptions{
			ExpectedStatus: &fromStatus,
			Status:         &pending,
			Owner:          &owner,
			Metadata:       meta,
		}); uerr == nil {
			debug.Log("swarm", "teammate %s direct-task %s returned an empty result (attempt %d/%d): back to pending, not reviewed",
				tm.ID, taskID, attempts, maxTransientTaskRetries)
			return
		}
	}
	debug.Log("swarm", "teammate %s direct-task %s empty-delivery reset failed (task changed externally)", tm.ID, taskID)
}

// buildDoneSummary renders the one-line completion note mailed to the team
// leader when a teammate finishes a task: "[done <name>] task <id> pending
// review: <first line of result>". The task segment is omitted for ad-hoc
// inbox work that carries no board task ID; the result line is capped at 120
// characters.
func buildDoneSummary(teammateName, taskID, result string, pendingReview bool) string {
	head := fmt.Sprintf("[done %s]", teammateName)
	if taskID != "" {
		head += fmt.Sprintf(" task %s", taskID)
	}
	if pendingReview {
		head += " pending review"
	}
	if first := firstResultLine(result); first != "" {
		head += ": " + first
	}
	return head
}

// firstResultLine returns the first non-empty line of a task result,
// truncated to 120 characters.
func firstResultLine(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return ""
	}
	if idx := strings.IndexByte(result, '\n'); idx >= 0 {
		result = result[:idx]
	}
	return util.Truncate(strings.TrimSpace(result), 120)
}

// sendDoneSummaryToLeader delivers the completion note to the team leader
// after a successful task. When the team leader is a teammate (team.LeaderID
// resolves to a member) the note goes to that teammate's inbox. When the
// leader is empty or not a member of this team - the default team's leader is
// the session agent, not a teammate - the note falls back to the host's
// done-summary sink (the session leader inbox), so it is not silently
// dropped. A note is never delivered twice: the sink is used only when the
// teammate path cannot deliver. Delivery problems remain advisory and never
// fail the task itself.
func sendDoneSummaryToLeader(mgr *Manager, team *Team, tm *Teammate, taskID, result string, pendingReview bool) {
	if mgr == nil || team == nil || team.LeaderID == tm.ID {
		return
	}
	summary := buildDoneSummary(tm.Name, taskID, result, pendingReview)
	if team.LeaderID == "" {
		if !mgr.deliverDoneSummaryToSink(team.ID, tm.ID, taskID, summary) {
			debug.Log("swarm", "teammate %s done-summary dropped: team %s has no leader and no leader-inbox sink is wired", tm.ID, team.ID)
		}
		return
	}
	if _, isTeammate := team.getTeammate(team.LeaderID); !isTeammate {
		if !mgr.deliverDoneSummaryToSink(team.ID, tm.ID, taskID, summary) {
			debug.Log("swarm", "teammate %s done-summary to leader %s not delivered: leader is not a teammate in team %s and no leader-inbox sink is wired", tm.ID, team.LeaderID, team.ID)
		}
		return
	}
	if err := mgr.SendToTeammate(team.ID, team.LeaderID, MailMessage{
		From:    tm.ID,
		Content: summary,
		Summary: summary,
		Type:    "message",
	}); err != nil {
		debug.Log("swarm", "teammate %s done-summary to leader %s not delivered: %v", tm.ID, team.LeaderID, err)
		if mgr.deliverDoneSummaryToSink(team.ID, tm.ID, taskID, summary) {
			return
		}
	}
}

func buildTaskPrompt(tk task.Task) string {
	var sb strings.Builder
	sb.WriteString("You have claimed a task from the team's task board.\n\n")
	sb.WriteString(fmt.Sprintf("Task: %s\n", tk.Subject))
	if tk.Description != "" {
		sb.WriteString(fmt.Sprintf("Description: %s\n", tk.Description))
	}
	if tk.ActiveForm != "" {
		sb.WriteString(fmt.Sprintf("Active form: %s\n", tk.ActiveForm))
	}
	for k, v := range tk.Metadata {
		sb.WriteString(fmt.Sprintf("%s: %s\n", k, v))
	}
	sb.WriteString("\nComplete this task now and return the final result. The teammate runner will update the task board when you finish.")
	return sb.String()
}

func rollbackClaimedTask(mgr *Manager, team *Team, tm *Teammate) {
	if mgr == nil || team == nil {
		return
	}
	tm.mu.Lock()
	taskID := tm.CurrentTaskID
	tm.mu.Unlock()
	if taskID == "" {
		return
	}
	board := mgr.GetTaskManager(team.ID)
	if board == nil {
		return
	}

	current, ok := board.Get(taskID)
	if !ok {
		debug.Log("swarm", "panic rollback: task=%s vanished from board", taskID)
		return
	}

	// #2579: guard both updates with ExpectedStatus=in_progress — the
	// rollback must only ever act on a task THIS teammate is still running.
	// A completed (or otherwise terminal) task fails the guard and the
	// rollback is a no-op, mirroring the claim's guard semantics.
	inProgress := task.StatusInProgress
	attempts := 0
	if v, ok := current.Metadata["retry_attempts"]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			attempts = n
		}
	}
	attempts++
	if attempts >= maxTransientTaskRetries {
		completed := task.StatusCompleted
		meta := map[string]string{
			"permanent_error": "max_retries_exceeded",
			"error":           "teammate panicked repeatedly",
			"retry_attempts":  strconv.Itoa(attempts),
		}
		meta = attachAttribution(meta, buildFailureAttribution(tm, taskID, fmt.Errorf("teammate panicked repeatedly")))
		if _, uerr := board.Update(taskID, task.UpdateOptions{
			ExpectedStatus: &inProgress,
			Status:         &completed,
			Metadata:       meta,
		}); uerr != nil {
			debug.Log("swarm", "panic rollback failed task=%s err=%v", taskID, uerr)
		}
		debug.Log("swarm", "panic rollback: task=%s exceeded %d retries (teammate panic), parking as completed(max_retries)", taskID, maxTransientTaskRetries)
		return
	}
	pending := task.StatusPending
	owner := ""
	if _, uerr := board.Update(taskID, task.UpdateOptions{ExpectedStatus: &inProgress, Status: &pending, Owner: &owner, Metadata: map[string]string{"retry_attempts": strconv.Itoa(attempts)}}); uerr != nil {
		debug.Log("swarm", "panic rollback failed task=%s err=%v", taskID, uerr)
	}
}

func ctxCancelRollbackTask(tmMgr *task.Manager, claimed task.Task, tm *Teammate) {
	inProgress := task.StatusInProgress
	pending := task.StatusPending
	owner := ""
	attempts := 0
	if v, ok := claimed.Metadata["retry_attempts"]; ok {
		if n, err := strconv.Atoi(v); err == nil {
			attempts = n
		}
	}
	attempts++
	// Park at the same retry ceiling as the failure (:345) and panic
	// (:518) paths. Without this branch, a restart storm (each shutdown
	// cancels ctx -> rollback -> re-claim after boot) re-ran the same
	// task forever: attempts kept climbing past maxTransientTaskRetries
	// but ctx-cancel never parked. This was the "teammate redoing old
	// tasks after every restart" loop.
	if attempts >= maxTransientTaskRetries {
		completed := task.StatusCompleted
		meta := map[string]string{
			"permanent_error": "max_retries_exceeded",
			"error":           "teammate repeatedly interrupted by restarts (ctx cancelled)",
			"retry_attempts":  strconv.Itoa(attempts),
		}
		meta = attachAttribution(meta, buildFailureAttribution(tm, claimed.ID, fmt.Errorf("teammate repeatedly interrupted by restarts")))
		if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
			ExpectedStatus: &inProgress,
			Status:         &completed,
			Metadata:       meta,
		}); uerr != nil {
			debug.Log("swarm", "teammate %s ctx-cancel park of %s failed: %v", tm.ID, claimed.ID, uerr)
		}
		debug.Log("swarm", "teammate %s ctx-cancel rollback of %s exceeded %d retries, parking as completed(max_retries)", tm.ID, claimed.ID, maxTransientTaskRetries)
		return
	}
	if _, uerr := tmMgr.Update(claimed.ID, task.UpdateOptions{
		ExpectedStatus: &inProgress,
		Status:         &pending,
		Owner:          &owner,
		Metadata:       map[string]string{"retry_attempts": strconv.Itoa(attempts)},
	}); uerr != nil {
		debug.Log("swarm", "teammate %s ctx-cancel rollback of %s skipped: %v (task changed externally)", tm.ID, claimed.ID, uerr)
	}
}

func executeTask(
	ctx context.Context,
	agent AgentRunner,
	msg MailMessage,
	tm *Teammate,
	onEvent func(Event),
	team *Team,
	timeout time.Duration,
) (string, error) {

	var subCtx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		subCtx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		subCtx, cancel = context.WithCancel(ctx)
	}

	subCtx = util.WithActor(subCtx, tm.ID)
	defer cancel()

	prompt := msg.Content
	if msg.Summary != "" {
		prompt = fmt.Sprintf("Summary: %s\n%s", msg.Summary, msg.Content)
	}

	var output strings.Builder
	var textBuf strings.Builder
	lastToolName := ""
	// toolNames maps call ID -> tool name so a result is attributed to the
	// call it belongs to. With parallel tool calls every call is announced
	// before any result arrives, so "most recent call" mislabels results
	// (live: the echo output was tagged [result] read_file).
	toolNames := map[string]string{}

	var streamErr error
	// teammateSegmentFlush bounds how long an open text/reasoning segment may
	// buffer before it is cut into a ring event, so a long thinking or
	// writing phase still shows up as progress in subagent_context instead
	// of "no events recorded yet" for a minute (observed live: working 70s,
	// empty ring).
	var textSegStart time.Time
	flushText := func() {
		if textBuf.Len() == 0 {
			return
		}
		text := textBuf.String()
		textBuf.Reset()
		textSegStart = time.Time{}
		tm.appendEvent(TeammateEvent{Type: TeammateEventText, Text: text})
	}
	// Reasoning deltas arrive per token; coalesce them into one ring event
	// per segment. Otherwise a single answer floods the 200-entry ring (a
	// live probe dropped 1581 events and evicted every tool call/result),
	// which defeats subagent_context's "is it stuck?" view of a teammate.
	var reasoningBuf strings.Builder
	var reasoningSegStart time.Time
	flushReasoning := func() {
		if reasoningBuf.Len() == 0 {
			return
		}
		text := reasoningBuf.String()
		reasoningBuf.Reset()
		reasoningSegStart = time.Time{}
		tm.appendEvent(TeammateEvent{Type: TeammateEventReasoning, Text: text})
	}
	// segmentOverdue reports whether the open segment exceeded the flush window.
	segmentOverdue := func(started time.Time) bool {
		return !started.IsZero() && time.Since(started) >= teammateSegmentFlush
	}
	err := agent.RunStream(subCtx, prompt, func(event provider.StreamEvent) {
		switch event.Type {
		case provider.StreamEventText:
			flushReasoning()
			if segmentOverdue(textSegStart) {
				flushText()
			}
			if textSegStart.IsZero() {
				textSegStart = time.Now()
			}
			output.WriteString(event.Text)
			textBuf.WriteString(event.Text)
			if onEvent != nil {
				onEvent(Event{
					Type:         "teammate_text",
					TeamID:       team.ID,
					TeammateID:   tm.ID,
					TeammateName: tm.Name,
					Result:       event.Text,
					Timestamp:    time.Now(),
				})
			}
		case provider.StreamEventReasoning:
			if event.Text == "" {
				return
			}
			flushText()
			if segmentOverdue(reasoningSegStart) {
				flushReasoning()
			}
			if reasoningSegStart.IsZero() {
				reasoningSegStart = time.Now()
			}
			// keep whitespace-only deltas in the ring buffer (they separate
			// words once coalesced); the live TUI stream keeps skipping them.
			reasoningBuf.WriteString(event.Text)
			if onEvent != nil && strings.TrimSpace(event.Text) != "" {
				onEvent(Event{
					Type:         "teammate_reasoning",
					TeamID:       team.ID,
					TeammateID:   tm.ID,
					TeammateName: tm.Name,
					Result:       event.Text,
					Timestamp:    time.Now(),
				})
			}
		case provider.StreamEventToolCallDone:
			flushText()
			flushReasoning()
			debug.Log("swarm", "teammate %s tool call done", tm.ID)
			lastToolName = event.Tool.Name
			if event.Tool.ID != "" {
				toolNames[event.Tool.ID] = event.Tool.Name
			}
			tm.appendEvent(TeammateEvent{
				Type:     TeammateEventToolCall,
				ToolName: event.Tool.Name,
				ToolID:   event.Tool.ID,
				ToolArgs: string(event.Tool.Arguments),
			})
			if onEvent != nil {
				onEvent(Event{
					Type:         "teammate_tool_call",
					TeamID:       team.ID,
					TeammateID:   tm.ID,
					TeammateName: tm.Name,
					CurrentTool:  event.Tool.Name,
					ToolID:       event.Tool.ID,
					ToolArgs:     string(event.Tool.Arguments),
					Timestamp:    time.Now(),
				})
			}
		case provider.StreamEventToolResult:
			flushText()
			flushReasoning()
			resultTool := toolNames[event.Tool.ID]
			if resultTool == "" {
				resultTool = lastToolName
			}
			tm.appendEvent(TeammateEvent{
				Type:     TeammateEventToolResult,
				ToolName: resultTool,
				ToolID:   event.Tool.ID,
				Result:   event.Result,
				IsError:  event.IsError,
			})
			if onEvent != nil {

				onEvent(Event{
					Type:         "teammate_tool_result",
					TeamID:       team.ID,
					TeammateID:   tm.ID,
					TeammateName: tm.Name,
					CurrentTool:  resultTool,
					ToolID:       event.Tool.ID,
					Result:       event.Result,
					IsError:      event.IsError,
					Timestamp:    time.Now(),
				})
			}
		case provider.StreamEventError:
			flushText()
			flushReasoning()
			output.WriteString(fmt.Sprintf("\n[error: %v]", event.Error))
			if streamErr == nil {
				streamErr = event.Error
			}
			tm.appendEvent(TeammateEvent{
				Type:    TeammateEventError,
				Text:    fmt.Sprintf("%v", event.Error),
				IsError: true,
			})
		}
	})
	flushText()
	flushReasoning()

	if err == nil && streamErr != nil {
		err = streamErr
	}

	if err != nil {
		debug.Log("swarm", "teammate %s RunStream error: %v output_len=%d", tm.ID, err, output.Len())
		if subCtx.Err() == context.DeadlineExceeded {
			output.WriteString("\n[timeout: task exceeded time limit]")
			err = fmt.Errorf("%w: %w", errTaskTimeout, err)
		} else if subCtx.Err() == context.Canceled {
			output.WriteString("\n[cancelled]")
		} else if streamErr == nil {

			output.WriteString(fmt.Sprintf("\n[error: %v]", err))
		}
	}

	debug.Log("swarm", "teammate %s task complete output_len=%d", tm.ID, output.Len())

	recordTeammateTaskResult(tm.ID, err != nil && !errors.Is(subCtx.Err(), context.Canceled))
	return output.String(), err
}

func allBlockersComplete(tmMgr *task.Manager, tk task.Task) bool {
	if len(tk.BlockedBy) == 0 {
		return true
	}
	for _, blockerID := range tk.BlockedBy {
		blocker, ok := tmMgr.Get(blockerID)
		if !ok {

			return false
		}
		// Review gate: only accepted work unblocks dependents. A delivery in
		// pending_review/changes_requested is not accepted yet, and a parked
		// permanent_error must never run downstream work.
		if !task.IsAcceptedStatus(blocker.Status) {
			return false
		}

		if _, parked := blocker.Metadata["permanent_error"]; parked {
			return false
		}
	}
	return true
}
