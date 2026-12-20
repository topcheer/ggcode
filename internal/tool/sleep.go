package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type SleepTool struct{}

// sleepShortPollMax is the soft threshold above which a wait should be routed
// to a one-shot cron instead of holding the session with sleep. It is a
// guidance threshold, not a new hard cap (the hard cap stays 180s).
const sleepShortPollMax = 60 * time.Second

// sleepCronHint returns the copyable long-wait routing hint appended to
// successful sleeps of at least 60s. Shorter sleeps are ordinary short
// polling and get no hint.
func sleepCronHint(d time.Duration) string {
	if d < sleepShortPollMax {
		return ""
	}
	return `Long wait: sleeps are for short polls only (<=60s). For an external wait expected to exceed 60s, schedule cron_create(one_shot=true, after="3m", prompt="Re-check CI/review/tests and continue", description="Re-check") and end this turn instead of sleeping; do not chain sleeps for the same event.`
}

func (t SleepTool) Name() string { return "sleep" }
func (t SleepTool) Description() string {
	return "Sleep a SHORT interval (15-60s), then re-check the result - never sleep the full expected duration in one call: external tasks often fail early, and a blind long sleep wastes the whole window. Hard cap 3 minutes per call. Sleep is for short polling only (<=60s): for an external wait expected to exceed 60s (CI run, PR review, tests, human approval), create a durable one-shot cron with cron_create(one_shot=true, after=\"3m\", prompt=\"Re-check CI and continue\", description=\"Re-check CI\") and end the current turn - do not chain sleeps for the same event. Commands expected to run over 2 minutes must use start_command (background) instead; prefer wait_command when you have a job ID."
}
func (t SleepTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
			"seconds": {
				"type": "integer",
				"description": "Seconds to sleep (combined with milliseconds). Sleep is for short polls only (<=60s); external waits over 60s should use cron_create(one_shot=true, after=\"3m\", ...) and end the turn instead of sleeping. Hard cap 180s. Commands expected to take over 2 minutes: use start_command."
			},
			"milliseconds": {
				"type": "integer",
				"description": "Additional milliseconds to sleep (combined with seconds). Total must not exceed 180s; longer external waits belong in a one-shot cron (cron_create one_shot=true, after=\"3m\")."
			},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"seconds",
		"description"
	]
}`)
}
func (t SleepTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Seconds      int `json:"seconds"`
		Milliseconds int `json:"milliseconds"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	if args.Seconds < 0 {
		return Result{IsError: true, Content: "seconds must be non-negative"}, nil
	}
	if args.Milliseconds < 0 {
		return Result{IsError: true, Content: "milliseconds must be non-negative"}, nil
	}

	if args.Seconds > 180 {
		return Result{IsError: true, Content: "sleep duration exceeds the 3-minute cap. Use start_command (background) for commands expected to run over 2 minutes; for an external wait over 60s schedule cron_create(one_shot=true, after=\"3m\", prompt=\"Re-check and continue\") and end the turn instead of sleeping."}, nil
	}
	if args.Milliseconds > 180*1000 {
		return Result{IsError: true, Content: "sleep duration exceeds the 3-minute cap. For an external wait over 60s schedule cron_create(one_shot=true, after=\"3m\", prompt=\"Re-check and continue\") and end the turn instead of sleeping."}, nil
	}

	d := time.Duration(args.Seconds)*time.Second + time.Duration(args.Milliseconds)*time.Millisecond
	if d <= 0 {
		return Result{Content: "Slept for 0s"}, nil
	}
	if d > 3*time.Minute {
		return Result{IsError: true, Content: "sleep duration exceeds the 3-minute cap. For an external wait over 60s schedule cron_create(one_shot=true, after=\"3m\", prompt=\"Re-check and continue\") and end the turn instead of sleeping."}, nil
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		content := fmt.Sprintf("Sleep for %s ... Done", d)
		if hint := sleepCronHint(d); hint != "" {
			content += "\n\n" + hint
		}
		return Result{Content: content}, nil
	case <-ctx.Done():
		return Result{Content: fmt.Sprintf("Sleep interrupted after context cancellation")}, ctx.Err()
	}
}
