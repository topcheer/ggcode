package swarm

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/task"
	"github.com/topcheer/ggcode/internal/util"
)

// TaskResultMetadataKey is the Metadata key that archives a task's delivery
// result on the board. Exported so the review tools can render the same text
// the runner stored.
const TaskResultMetadataKey = "result"

const resultMetaKey = TaskResultMetadataKey

// TaskDeliveryResult returns the archived delivery result of a board task, or "".
func TaskDeliveryResult(tk task.Task) string {
	return strings.TrimSpace(tk.Metadata[TaskResultMetadataKey])
}

const boardResultMaxRunes = 2000

const (
	maxDepFindings      = 6
	depFindingMaxRunes  = 800
	depFindingsMaxTotal = 4800
)

func persistTaskResult(board *task.Manager, taskID, result string) {
	if board == nil || taskID == "" {
		return
	}
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return
	}
	if _, err := board.Update(taskID, task.UpdateOptions{
		Metadata: map[string]string{resultMetaKey: util.Truncate(trimmed, boardResultMaxRunes)},
	}); err != nil {

		debug.Log("swarm", "persistTaskResult: task=%s update failed: %v", taskID, err)
	}
}

func depFindingsPrompt(board *task.Manager, tk task.Task) string {
	if board == nil || len(tk.BlockedBy) == 0 {
		return ""
	}
	var sb strings.Builder
	total := 0
	entries := 0
	for _, depID := range tk.BlockedBy {
		if entries >= maxDepFindings || total >= depFindingsMaxTotal {
			break
		}
		dep, ok := board.Get(depID)
		if !ok || !task.IsAcceptedStatus(dep.Status) {
			continue
		}
		if _, parked := dep.Metadata["permanent_error"]; parked {
			continue
		}
		result := strings.TrimSpace(dep.Metadata[resultMetaKey])
		if result == "" {
			continue
		}
		if entries == 0 {
			sb.WriteString("\n\nFindings from completed dependency tasks (team task board):\n")
		}
		entry := fmt.Sprintf("[%s] %s: %s\n", dep.ID, dep.Subject,
			util.Truncate(result, depFindingMaxRunes))
		if total+len(entry) > depFindingsMaxTotal {

			continue
		}
		sb.WriteString(entry)
		total += len(entry)
		entries++
	}
	return sb.String()
}
