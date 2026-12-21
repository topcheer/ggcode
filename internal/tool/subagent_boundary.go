package tool

import (
	"context"
	"strings"

	"github.com/topcheer/ggcode/internal/util"
)

// SubAgentBlocked marks tools that a child agent must never hold. These tools
// act on the orchestrating session itself: they change its permission mode,
// restart or reconfigure it, reach its chat/IM or collaboration channels,
// create nested or named agents, drive the team/review board, fork trials, or
// move the working tree out from under the parent.
//
// The marker is collected automatically by subAgentBlockedNames, so a new
// session-control tool is denied to children from the day it is registered
// instead of the day someone remembers to extend the static list. The
// subagent boundary audit test fails when a registered tool is neither
// marked here nor explicitly classified as child-safe.

func (t *SwitchModeTool) SubAgentBlocked() bool { return true }

func (t *RestartTool) SubAgentBlocked() bool { return true }

func (t ConfigTool) SubAgentBlocked() bool { return true }

func (t IMTool) SubAgentBlocked() bool { return true }

func (t DelegateTool) SubAgentBlocked() bool { return true }

func (t UseNamedAgentTool) SubAgentBlocked() bool { return true }

func (t CreateNamedAgentTool) SubAgentBlocked() bool { return true }

func (t ListNamedAgentTool) SubAgentBlocked() bool { return true }

func (t *WorktreeGCTool) SubAgentBlocked() bool { return true }

func (t DeleteNamedAgentTool) SubAgentBlocked() bool { return true }

func (t TeamRestoreTool) SubAgentBlocked() bool { return true }

func (t TeamListTool) SubAgentBlocked() bool { return true }

func (t TeamReviewDigestTool) SubAgentBlocked() bool { return true }

func (t TeamReviewDecideTool) SubAgentBlocked() bool { return true }

func (t *TrialForkTool) SubAgentBlocked() bool { return true }

func (t EnterWorktree) SubAgentBlocked() bool { return true }

func (t ExitWorktree) SubAgentBlocked() bool { return true }

func (t MergeWorktree) SubAgentBlocked() bool { return true }

func (t SubagentContextTool) SubAgentBlocked() bool { return true }

func (t TaskOutputTool) SubAgentBlocked() bool { return true }

func (t EnterPlanModeTool) SubAgentBlocked() bool { return true }

func (t ExitPlanModeTool) SubAgentBlocked() bool { return true }

func (t LeaderInboxTool) SubAgentBlocked() bool { return true }

// BlockSubAgentTools removes every child-denied tool from reg. Callers that
// hand a registry to a child agent (A2A full-task, custom host factories)
// must call it on their own clone: the parent's registry is shared and is
// never mutated here.
func BlockSubAgentTools(reg *Registry) {
	blockSubAgentTools(reg)
}

// isChildActorContext reports whether ctx belongs to a one-shot sub-agent
// (sa-*) or a swarm teammate (tm-*). Child runs carry the id stamped by
// subagent.Run / the swarm idle runner.
func isChildActorContext(ctx context.Context) bool {
	actor := strings.TrimSpace(util.ActorFromContext(ctx))
	return strings.HasPrefix(actor, "sa-") || strings.HasPrefix(actor, "tm-")
}
