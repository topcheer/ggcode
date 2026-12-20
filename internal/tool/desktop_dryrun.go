package tool

// dry_run support for desktop_control: validate the action, render what the
// safety gate would say and the OS events the action plans, and post nothing.

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/screen"
)

// dryRunPlan is the outcome of planning one action without executing it.
type dryRunPlan struct {
	Events []screen.Event
	Note   string // prose for actions that drive the platform instead of events
}

// desktopDryRunResult describes what a desktop_control action would do
// without posting input or capturing a screenshot. A risky action renders as
// "would ask confirm_risky" instead of failing, so a planner can preview.
func desktopDryRunResult(p desktopParams) Result {
	var sb strings.Builder
	if p.Mode == "guide" {
		fmt.Fprintf(&sb, "guide mode: %s not executed (mode=drive to act)", p.Action)
	} else if p.Mode == "background" {
		fmt.Fprintf(&sb, "background mode %s: no pointer events, nothing raised (dry_run)", p.Action)
	} else {
		fmt.Fprintf(&sb, "dry_run %s: nothing posted or captured", p.Action)
	}
	if reason, denied := desktopDeniedAction(p); denied {
		fmt.Fprintf(&sb, "\n  gate: would deny outright (confirm_risky does not override) - %s", reason)
	} else if reason, risky := desktopRiskyAction(p); risky {
		fmt.Fprintf(&sb, "\n  gate: would require confirm_risky - %s", reason)
	} else {
		sb.WriteString("\n  gate: would run (no confirmation needed)")
	}
	if reason, risky := desktopHeuristicRisk(desktopTargetLabel(p)); risky {
		fmt.Fprintf(&sb, "\n  target risk: would require confirm_risky - %s", reason)
	}
	plan, err := desktopDryRunPlan(p)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("dry_run %s: %v", p.Action, err)}
	}
	if len(plan.Events) > 0 {
		fmt.Fprintf(&sb, "\n  planned %d event(s): %s", len(plan.Events), screen.DescribeEvents(plan.Events))
	}
	if plan.Note != "" {
		sb.WriteString("\n  " + plan.Note)
	}
	return Result{Content: sb.String()}
}

// desktopDryRunPlan plans the OS events an action would post, or explains in
// prose why the action has no event plan (window/app/menu actions).
func desktopDryRunPlan(p desktopParams) (dryRunPlan, error) {
	if p.Mode == "background" {
		// Background actions have no input events: say what accessibility
		// would do, or why the action is refused in this mode.
		if reason, refuse := desktopBackgroundRefuses(p); refuse {
			return dryRunPlan{Note: "background mode: " + reason}, nil
		}
		if note := desktopBackgroundDryRunNote(p); note != "" {
			return dryRunPlan{Note: note}, nil
		}
	}
	switch p.Action {
	case "modifier_click":
		return desktopDryRunModifierClick(p)
	case "hold_key":
		return desktopDryRunHold(p)
	case "scroll":
		// Same shape as the native path: move to the point, then one line
		// scroll (down negates the CGEvent line sign).
		lines := p.Amount
		if lines < 1 {
			lines = 1
		}
		if strings.ToLower(strings.TrimSpace(p.Direction)) == "down" {
			lines = -lines
		}
		return dryRunPlan{Events: []screen.Event{
			{Kind: screen.EventMouseMove, HasPos: true, X: float64(p.X), Y: float64(p.Y)},
			{Kind: screen.EventScroll, HasPos: true, X: float64(p.X), Y: float64(p.Y), DY: lines},
		}}, nil
	}
	cmd, ok := desktopDryRunCommand(p)
	if !ok {
		return dryRunPlan{Note: desktopDryRunNote(p)}, nil
	}
	evs, err := screen.PlanEvents(cmd, directDryRunMapping(), &screen.HeldState{})
	if err != nil {
		return dryRunPlan{}, err
	}
	return dryRunPlan{Events: evs}, nil
}

func directDryRunMapping() *screen.Mapping {
	dm := screen.DirectMapping(1, 1)
	return &dm
}

// desktopDryRunModifierClick plans hold(modifiers) + click + release-all,
// matching what the native path posts.
func desktopDryRunModifierClick(p desktopParams) (dryRunPlan, error) {
	mods, err := normalizeModifiers(p.Text)
	if err != nil {
		return dryRunPlan{}, err
	}
	dm := directDryRunMapping()
	held := &screen.HeldState{}
	var out []screen.Event
	for _, m := range mods {
		evs, perr := screen.PlanEvents(screen.Command{Verb: "hold", Key: m}, dm, held)
		if perr != nil {
			return dryRunPlan{}, perr
		}
		out = append(out, evs...)
	}
	btn := p.Button
	if btn == "" {
		btn = "left"
	}
	evs, perr := screen.PlanEvents(screen.Command{Verb: "click", X: float64(p.X), Y: float64(p.Y), Button: btn, Count: 1}, dm, held)
	if perr != nil {
		return dryRunPlan{}, perr
	}
	out = append(out, evs...)
	out = append(out, screen.ReleaseAll(held)...)
	return dryRunPlan{Events: out}, nil
}

// desktopDryRunHold plans hold(modifier) + sleep(duration) + release-all.
func desktopDryRunHold(p desktopParams) (dryRunPlan, error) {
	keys := desktopDryRunSplitKeys(p.Text)
	if len(keys) == 0 {
		return dryRunPlan{}, fmt.Errorf("hold_key requires at least one modifier key")
	}
	dm := directDryRunMapping()
	held := &screen.HeldState{}
	var out []screen.Event
	for _, k := range keys {
		evs, perr := screen.PlanEvents(screen.Command{Verb: "hold", Key: k}, dm, held)
		if perr != nil {
			return dryRunPlan{}, perr
		}
		out = append(out, evs...)
	}
	out = append(out, screen.Event{Kind: screen.EventSleep, MS: p.Duration})
	out = append(out, screen.ReleaseAll(held)...)
	return dryRunPlan{Events: out}, nil
}

// desktopDryRunCommand maps the input verbs onto the core planner's
// commands. Actions that drive the platform (windows, apps, menus, waiting)
// report ok=false and get a prose note instead.
func desktopDryRunCommand(p desktopParams) (screen.Command, bool) {
	switch p.Action {
	case "click", "double_click", "triple_click":
		count := 1
		switch p.Action {
		case "double_click":
			count = 2
		case "triple_click":
			count = 3
		}
		return screen.Command{Verb: "click", X: float64(p.X), Y: float64(p.Y), Button: p.Button, Count: count}, true
	case "right_click":
		return screen.Command{Verb: "click", X: float64(p.X), Y: float64(p.Y), Button: "right", Count: 1}, true
	case "middle_click":
		return screen.Command{Verb: "click", X: float64(p.X), Y: float64(p.Y), Button: "middle", Count: 1}, true
	case "move":
		return screen.Command{Verb: "move", X: float64(p.X), Y: float64(p.Y)}, true
	case "drag":
		return screen.Command{Verb: "drag", X: float64(p.X), Y: float64(p.Y), X2: float64(p.ToX), Y2: float64(p.ToY)}, true
	case "type":
		return screen.Command{Verb: "type", Text: p.Text}, true
	case "key_press", "key_combo":
		return screen.Command{Verb: "press", Keys: desktopDryRunSplitKeys(p.Text)}, true
	}
	return screen.Command{}, false
}

func desktopDryRunSplitKeys(combo string) []string {
	parts := strings.Split(combo, "+")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if k := strings.TrimSpace(part); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// desktopDryRunNote describes platform-driven actions in words.
func desktopDryRunNote(p desktopParams) string {
	switch p.Action {
	case "observe":
		return "would capture the screen and list the frontmost app's elements"
	case "wait_for":
		return "would poll the frontmost app's elements until the text condition holds"
	case "menu_items":
		return fmt.Sprintf("would list menu items of menu bar item %q (open=%v)", p.Text, p.Open)
	case "menu_select":
		return fmt.Sprintf("would click the menu path %q in the frontmost app", p.Text)
	case "release_all":
		return "would release every held button - " + desktopHeldDescribe()
	case "find_element", "find_and_click", "wait_and_click":
		return fmt.Sprintf("would search the element tree for %q at (%d,%d)", p.Text, p.X, p.Y)
	case "launch_app", "quit_app":
		return fmt.Sprintf("would ask the OS to %s %q", p.Action, p.Text)
	case "focus_window", "close_window", "minimize_window", "maximize_window", "set_window_bounds":
		return fmt.Sprintf("would drive the frontmost window (%s %q)", p.Action, p.Text)
	case "open":
		return fmt.Sprintf("would open %q with the default handler", p.Text)
	case "mouse_down", "mouse_up":
		return "would post a raw mouse button event at the given coordinates"
	case "list_windows", "list_apps", "active_app", "display_info", "mouse_position":
		return "would query the OS (read-only)"
	}
	return ""
}
