package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/swarm"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	// maxReviewRejections is the rework budget of one board task: the
	// maxReviewRejections-th changes/reject parks it instead of looping
	// forever. Constant on purpose (3b adds no CLI flag/config).
	maxReviewRejections = 3
	// permanentErrorReviewExceeded marks a task parked for exhausting its
	// rework budget. An approve still clears permanent_error (3a).
	permanentErrorReviewExceeded = "review_rejections_exceeded"
)

// reviewBudgetExhausted reports whether incrementing the rejection count to
// rejections consumes the last rework slot and must park the task.
func reviewBudgetExhausted(rejections int) bool {
	return rejections >= maxReviewRejections
}

// parkReviewExhaustedTask moves a delivery that exhausted its rework budget
// out of the rework loop: status stays pending (dependents remain blocked)
// but permanent_error=review_rejections_exceeded makes the idle claimer skip
// it forever, and the owner is cleared because there is no rework left to
// assign. CAS-guarded by the observed delivery status.
func parkReviewExhaustedTask(tm *task.Manager, boardTask task.Task, rejections int, note, reviewer, reviewedAt string) (task.Task, error) {
	expected := boardTask.Status
	pending := task.StatusPending
	owner := ""
	return tm.Update(boardTask.ID, task.UpdateOptions{
		ExpectedStatus: &expected,
		Status:         &pending,
		Owner:          &owner,
		Metadata: map[string]string{
			"review_state":      "changes_requested",
			"review_rejections": strconv.Itoa(rejections),
			"review_note":       note,
			"reviewed_by":       reviewer,
			"reviewed_at":       reviewedAt,
			"permanent_error":   permanentErrorReviewExceeded,
		},
	})
}

// reviewConfidenceRes match a delivery's claim that it verified its work in
// the tail of its result - the digest's VERIFIED flag is a tail-of-result
// word check. Whole words only: the former substring test flagged "not
// VERIFIED" and even "unverified", the digest's own word for an unchecked
// delivery. "ok" keeps the tab it had in the go-test output it was added
// for ("ok\tpkg\t0.1s"), so prose "ok, next" does not count.
var reviewConfidenceRes = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bverified\b`),
	regexp.MustCompile(`(?i)\b(?:pass|passes|passed|passing)\b`),
	regexp.MustCompile(`(?i)\bgreen\b`),
	regexp.MustCompile(`(?i)\ball tests\b`),
	regexp.MustCompile(`(?i)\bok\t`),
}

// reviewNegationRe matches a negation or failure that directly precedes a
// confidence word: "not VERIFIED", "tests did not pass", "unable to verify",
// "has not been verified".
var reviewNegationRe = regexp.MustCompile(`(?i)\b(?:not|never|no|fails?|failed|failing|unable|cannot|can't|couldn't|didn't|doesn't|don't|without)(?:\s+(?:to|been|yet))*\s*[:\-]?\s*$`)

func resultClaimsVerification(result string) bool {
	tail := result
	if len(tail) > 400 {
		tail = tail[len(tail)-400:]
	}
	for _, re := range reviewConfidenceRes {
		for _, loc := range re.FindAllStringIndex(tail, -1) {
			if !precededByNegation(tail[:loc[0]]) {
				return true
			}
		}
	}
	return false
}

// precededByNegation reports whether the text right before a confidence
// word negates it.
func precededByNegation(before string) bool {
	const window = 24
	if len(before) > window {
		before = before[len(before)-window:]
	}
	return reviewNegationRe.MatchString(before)
}

type teamReviewItem struct {
	TaskID    string
	Owner     string
	Subject   string
	Summary   string
	HasResult bool
	Confident bool
}

func renderTeamReviewDigest(items []teamReviewItem) string {
	if len(items) == 0 {
		return "No tasks pending review.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Review digest: %d task(s) pending review\n\n", len(items))
	for _, it := range items {
		owner := it.Owner
		if owner == "" {
			owner = "(unowned)"
		}
		conf := "unverified"
		if it.Confident {
			conf = "VERIFIED"
		}
		fmt.Fprintf(&b, "─── %s [%s] owner: %s ───\n", it.TaskID, conf, owner)
		if it.Subject != "" {
			fmt.Fprintf(&b, "task: %s\n", it.Subject)
		}
		if it.HasResult {
			fmt.Fprintf(&b, "%s\n", it.Summary)
		} else {
			b.WriteString("(no result archived)\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("Decide each task with team_review_decide{team_id, task_id, verdict: approve|changes|reject, note}.\n")
	return b.String()
}

func summarizeResult(result string, maxLines, maxChars int) string {
	if maxLines <= 0 {
		maxLines = 3
	}
	lines := strings.Split(strings.TrimRight(result, "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	s := strings.Join(lines, "\n")
	if len(s) > maxChars {
		s = s[:maxChars] + "..."
	}
	return s
}

func latestTeammateTask(tm *task.Manager, teammateID string) (task.Task, bool) {
	if tm == nil {
		return task.Task{}, false
	}
	tasks := tm.List()
	var best task.Task
	found := false
	for _, t := range tasks {
		if t.Owner != teammateID {
			continue
		}
		if !found || t.UpdatedAt.After(best.UpdatedAt) {
			best = t
			found = true
		}
	}
	return best, found
}

type TeamReviewDigestTool struct {
	Manager *swarm.Manager
}

func (t TeamReviewDigestTool) Name() string { return "team_review_digest" }
func (t TeamReviewDigestTool) Description() string {
	return "List every board task currently in pending_review for a team - one entry per task with task_id, owner, subject, the first lines of its archived result, and a VERIFIED/unverified confidence flag (tail-of-result word check). " +
		"Use it to review deliveries, then decide each task with team_review_decide{team_id, task_id, ...}. Per-task review is required: a teammate may own several deliveries, and approving one must not accept another."
}
func (t TeamReviewDigestTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"team_id": {"type": "string", "description": "Team ID"},
			"description": {
				"type": "string",
				"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
			}
		},
		"required": ["team_id", "description"]
	}`)
}
func (t TeamReviewDigestTool) Execute(_ context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "team_review_digest: swarm manager not available"}, nil
	}
	var args struct {
		TeamID string `json:"team_id"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if _, ok := t.Manager.GetTeam(args.TeamID); !ok {
		return Result{IsError: true, Content: fmt.Sprintf("team %q not found", args.TeamID)}, nil
	}
	tm := t.Manager.GetTaskManager(args.TeamID)
	if tm == nil {
		return Result{Content: renderTeamReviewDigest(nil)}, nil
	}

	var items []teamReviewItem
	for _, tk := range tm.List() {
		if !task.IsAwaitingReview(tk.Status) {
			continue
		}
		item := teamReviewItem{
			TaskID:  tk.ID,
			Owner:   tk.Owner,
			Subject: tk.Subject,
		}
		if result := swarm.TaskDeliveryResult(tk); result != "" {
			item.HasResult = true
			item.Summary = summarizeResult(result, 3, 600)
			item.Confident = resultClaimsVerification(result)
		}
		items = append(items, item)
	}
	return Result{Content: renderTeamReviewDigest(items)}, nil
}

type TeamReviewDecideTool struct {
	Manager *swarm.Manager
}

func (t TeamReviewDecideTool) Name() string { return "team_review_decide" }
func (t TeamReviewDecideTool) Description() string {
	return "Apply a review verdict to one delivered board task: approve|changes|reject (optionally with a note). " +
		"Pass task_id (preferred; works even after the teammate shut down) or teammate_id for the legacy latest-task lookup. " +
		"approve accepts a pending_review delivery, records reviewed_by/reviewed_at and clears any permanent_error - only approved tasks unblock dependents. " +
		"changes/reject require a note, keep the original owner, increment review_rejections and put the task back to pending for rework; at 3 rejections the task is parked (permanent_error=review_rejections_exceeded, owner cleared, dependents stay blocked) instead of reworked forever."
}
func (t TeamReviewDecideTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"team_id": {"type": "string", "description": "Team ID"},
			"task_id": {"type": "string", "description": "Board task to review (preferred; required for per-task decisions and for tasks whose owner is gone)"},
			"teammate_id": {"type": "string", "description": "Optional owner filter / legacy selector. Without task_id, reviews this teammate's latest board task"},
			"verdict": {"type": "string", "enum": ["approve", "changes", "reject"], "description": "approve = accept the delivery (pending_review -> approved); changes = request rework (note sent back, task returns to pending with the owner retained); reject = refuse delivery (same routing as changes)."},
			"note": {"type": "string", "description": "Verdict rationale. Required for changes/reject so the teammate knows what to fix; optional for approve."},
			"description": {
				"type": "string",
				"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
			}
		},
		"required": ["team_id", "verdict", "description"]
	}`)
}
func (t TeamReviewDecideTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Manager == nil {
		return Result{IsError: true, Content: "team_review_decide: swarm manager not available"}, nil
	}
	var args struct {
		TeamID     string `json:"team_id"`
		TaskID     string `json:"task_id"`
		TeammateID string `json:"teammate_id"`
		Verdict    string `json:"verdict"`
		Note       string `json:"note"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if args.Verdict != "approve" && args.Verdict != "changes" && args.Verdict != "reject" {
		return Result{IsError: true, Content: fmt.Sprintf("invalid verdict %q (want approve|changes|reject)", args.Verdict)}, nil
	}
	if strings.TrimSpace(args.TaskID) == "" && strings.TrimSpace(args.TeammateID) == "" {
		return Result{IsError: true, Content: "task_id is required (or teammate_id for the legacy latest-task lookup)"}, nil
	}
	team, ok := t.Manager.GetTeam(args.TeamID)
	if !ok {
		return Result{IsError: true, Content: fmt.Sprintf("team %q not found", args.TeamID)}, nil
	}
	tm := t.Manager.GetTaskManager(args.TeamID)
	if tm == nil {
		return Result{IsError: true, Content: fmt.Sprintf("team %q has no task board", args.TeamID)}, nil
	}

	var boardTask task.Task
	var found bool
	if args.TaskID != "" {
		// Per-task review: the board lookup is the authority. The teammate
		// may have shut down and been removed from the team map - the review
		// must still work.
		boardTask, found = tm.Get(args.TaskID)
		if !found {
			return Result{IsError: true, Content: fmt.Sprintf("task %s not found on team %q's board", args.TaskID, args.TeamID)}, nil
		}
		if args.TeammateID != "" {
			owner := boardTask.Owner
			if owner == "" {
				owner = boardTask.Metadata["assignee"]
			}
			if owner != "" && owner != args.TeammateID {
				return Result{IsError: true, Content: fmt.Sprintf(
					"task %s belongs to %q, not teammate %q - pass the matching task_id/teammate_id", args.TaskID, owner, args.TeammateID)}, nil
			}
		}
	} else {
		known := false
		for _, ts := range team.Teammates {
			if ts.ID == args.TeammateID {
				known = true
				break
			}
		}
		if !known {
			return Result{IsError: true, Content: fmt.Sprintf("teammate %q not found in team %q (pass task_id to review a task whose owner is gone)", args.TeammateID, args.TeamID)}, nil
		}
		boardTask, found = latestTeammateTask(tm, args.TeammateID)
		if !found {
			return Result{IsError: true, Content: fmt.Sprintf("no board task owned by %q - nothing to review; if work was ad-hoc (send_message), just acknowledge directly", args.TeammateID)}, nil
		}
	}

	reviewer := util.ActorFromContext(ctx)
	if reviewer == "" {
		reviewer = "leader"
	}
	reviewedAt := time.Now().UTC().Format(time.RFC3339)
	ownerLabel := boardTask.Owner
	if ownerLabel == "" {
		ownerLabel = boardTask.Metadata["assignee"]
	}
	if ownerLabel == "" {
		ownerLabel = args.TeammateID
	}
	if ownerLabel == "" {
		ownerLabel = "(unowned)"
	}

	switch args.Verdict {
	case "approve":
		if boardTask.Status != task.StatusPendingReview {
			return Result{IsError: true, Content: fmt.Sprintf(
				"task %s is %s, not pending_review - approve only accepts a delivered task (use swarm_task_complete for explicit leader acceptance of queued work)",
				boardTask.ID, boardTask.Status)}, nil
		}
		expected := task.StatusPendingReview
		approved := task.StatusApproved
		meta := map[string]string{
			"reviewed_by": reviewer,
			"reviewed_at": reviewedAt,
		}
		if strings.TrimSpace(args.Note) != "" {
			meta["review_note"] = args.Note
		}
		updated, err := tm.Update(boardTask.ID, task.UpdateOptions{
			ExpectedStatus: &expected,
			Status:         &approved,
			Metadata:       meta,
			// An approve is the acceptance event: a prior permanent failure
			// marker must not keep dependents blocked afterwards.
			RemoveMetadata: []string{"permanent_error", "review_state"},
		})
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("approve task %s: %v", boardTask.ID, err)}, nil
		}
		t.Manager.EmitBoardUpdated(args.TeamID)
		return Result{Content: fmt.Sprintf("APPROVED %s: task %s approved (reviewed_by=%s).\n", ownerLabel, updated.ID, reviewer)}, nil

	default:
		if strings.TrimSpace(args.Note) == "" {
			return Result{IsError: true, Content: fmt.Sprintf("%s needs a note so the teammate knows what to fix", args.Verdict)}, nil
		}
		if _, parked := boardTask.Metadata["permanent_error"]; parked {
			return Result{IsError: true, Content: fmt.Sprintf(
				"task %s is parked with permanent_error=%q - it is a failed run, not a delivery; create a fresh task instead of reworking it",
				boardTask.ID, boardTask.Metadata["permanent_error"])}, nil
		}
		if boardTask.Status != task.StatusPendingReview && boardTask.Status != task.StatusCompleted {
			return Result{IsError: true, Content: fmt.Sprintf(
				"task %s is %s, not a delivered task - changes/reject only apply to pending_review (legacy completed) deliveries",
				boardTask.ID, boardTask.Status)}, nil
		}

		rejections := 0
		if v, ok := boardTask.Metadata["review_rejections"]; ok {
			if n, err := strconv.Atoi(v); err == nil {
				rejections = n
			}
		}
		rejections++

		// 3b rejection cap: the maxReviewRejections-th changes/reject ends the
		// rework loop. Park the task as pending (dependents stay blocked) with
		// permanent_error so the idle claimer never re-runs it, clear the
		// owner (there is no rework left to assign) and tell the leader.
		if reviewBudgetExhausted(rejections) {
			updated, err := parkReviewExhaustedTask(tm, boardTask, rejections, args.Note, reviewer, reviewedAt)
			if err != nil {
				return Result{IsError: true, Content: fmt.Sprintf("park task %s after %d rejections: %v", boardTask.ID, rejections, err)}, nil
			}
			t.Manager.EmitBoardUpdated(args.TeamID)
			t.Manager.NotifyLeader(args.TeamID, updated.ID, fmt.Sprintf(
				"[review] task %s parked after %d review rejections (%s): %s. Owner cleared; dependencies stay blocked - open a fresh task or accept/replace it explicitly.",
				updated.ID, rejections, permanentErrorReviewExceeded, firstLine(args.Note)))
			title := strings.ToUpper(args.Verdict[:1]) + args.Verdict[1:]
			return Result{Content: fmt.Sprintf(
				"%s %s: task %s parked after %d review rejections (permanent_error=%s, owner cleared, dependencies stay blocked). Open a fresh task with the accumulated notes instead of reworking it again.\n",
				title, ownerLabel, updated.ID, rejections, permanentErrorReviewExceeded)}, nil
		}

		expected := boardTask.Status
		pending := task.StatusPending
		updated, err := tm.Update(boardTask.ID, task.UpdateOptions{
			ExpectedStatus: &expected,
			Status:         &pending,
			// No Owner in the options: rework keeps the original owner so the
			// task does not become an unowned/foreign pending task.
			Metadata: map[string]string{
				"review_state":      "changes_requested",
				"review_rejections": strconv.Itoa(rejections),
				"review_note":       args.Note,
				"reviewed_by":       reviewer,
				"reviewed_at":       reviewedAt,
			},
		})
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("reset task %s for rework: %v", boardTask.ID, err)}, nil
		}

		reworkOwner := updated.Owner
		if reworkOwner == "" {
			reworkOwner = updated.Metadata["assignee"]
		}
		delivery := " (no owner to notify)"
		if reworkOwner != "" {
			msg := fmt.Sprintf("[review %s] %s", args.Verdict, args.Note)
			if err := t.Manager.SendToTeammate(args.TeamID, reworkOwner, swarm.MailMessage{
				From: "reviewer", Content: msg,
				Summary: fmt.Sprintf("review %s: %s", args.Verdict, firstLine(args.Note)), Type: "message",
			}); err != nil {
				// A shut-down/removed teammate must not block the verdict:
				// the board state is the source of truth and rework ownership
				// stays with the original teammate (reassignment is 3b).
				debug.Log("swarm", "review note for task %s to %s not delivered: %v", updated.ID, reworkOwner, err)
				delivery = fmt.Sprintf(" (note not delivered: %v)", err)
			} else {
				delivery = " (note delivered)"
			}
		}
		t.Manager.EmitBoardUpdated(args.TeamID)
		title := strings.ToUpper(args.Verdict[:1]) + args.Verdict[1:]
		return Result{Content: fmt.Sprintf("%s %s: task %s back to pending for rework (owner %s retained, review_rejections=%d)%s.\n",
			title, ownerLabel, updated.ID, reworkOwnerOrNone(reworkOwner), rejections, delivery)}, nil
	}
}

func reworkOwnerOrNone(owner string) string {
	if owner == "" {
		return "(unowned)"
	}
	return owner
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	if len(s) > 120 {
		return s[:120]
	}
	return s
}
