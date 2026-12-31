package im

import (
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

// VisionTurnHooks is the one-turn vision switch every IM bridge shares - the
// daemon's DaemonBridge.SetVisionTurnHook and the tui2 IM bridge install the
// same pair. Select picks a vision-capable model on the active endpoint for a
// turn that carries images ("" = none; agentruntime.VisionTurnModel), Switch
// applies a model to the live agent for the turn without saving the config.
type VisionTurnHooks struct {
	Select func() string
	Switch func(model string) error
}

// BeginVisionTurn decides an inbound turn's vision handling. A message
// without image blocks, or an active model that already sees images, changes
// nothing (switched = false). Otherwise a comparable vision model on the
// endpoint is switched in for the turn and the returned restore puts the
// user's model back afterwards - once; without a user model (an unattached
// session) the vision model stays, as the daemon always did. When no vision
// model is available, or the switch fails, switched is false and the caller
// strips the image blocks (text-only degradation).
func (h VisionTurnHooks) BeginVisionTurn(ag *agent.Agent, userModel string, content []provider.ContentBlock) (restore func(), switched bool) {
	noop := func() {}
	hasImage := false
	for _, c := range content {
		if c.Type == "image" {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return noop, false
	}
	if h.Select == nil || h.Switch == nil {
		debug.Log("im-vision-turn", "vision turn: hooks not installed - degrading to text-only")
		return noop, false
	}
	if ag == nil || ag.SupportsVision() {
		return noop, false
	}
	vm := h.Select()
	if vm == "" {
		debug.Log("im-vision-turn", "vision turn: no comparable vision model on endpoint (user model: %s) - degrading to text-only", userModel)
		return noop, false
	}
	if vm == userModel {
		return noop, false
	}
	if err := h.Switch(vm); err != nil {
		debug.Log("im-vision-turn", "vision turn switch to %s failed: %v - degrading to text-only", vm, err)
		return noop, false
	}
	debug.Log("im-vision-turn", "vision turn: switched to %s for this turn (user model: %s)", vm, userModel)
	var once bool
	return func() {
		if once {
			return
		}
		once = true
		if userModel == "" {
			return
		}
		if err := h.Switch(userModel); err != nil {
			debug.Log("im-vision-turn", "vision turn restore to %s failed: %v", userModel, err)
		}
	}, true
}
