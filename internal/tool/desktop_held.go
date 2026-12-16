package tool

// Session-held input tracking for desktop_control. A mouse_down leaves its
// button held across tool calls (press-and-hold, hover drags); if the
// sequence is interrupted the desktop would stay stuck with the button down.
// The registry remembers what is held and where the agent left the cursor,
// so action "release_all" can let go of everything deterministically.

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// desktopHeldButton is a mouse button mouse_down left pressed.
type desktopHeldButton struct {
	Button string
	X, Y   int // where the press happened
}

type desktopHeldRegistry struct {
	mu      sync.Mutex
	buttons map[string]desktopHeldButton
	// Last position the agent moved the cursor to (the release point).
	cursorX, cursorY int
	cursorOK         bool
}

var desktopHeld = &desktopHeldRegistry{buttons: map[string]desktopHeldButton{}}

func desktopButtonName(b string) string {
	switch strings.ToLower(strings.TrimSpace(b)) {
	case "", "left":
		return "left"
	case "right":
		return "right"
	case "middle":
		return "middle"
	}
	return strings.ToLower(strings.TrimSpace(b))
}

// desktopHeldNote records what a successful action left behind: the button a
// mouse_down holds (a mouse_up lets go of it) and the cursor position.
func desktopHeldNote(p desktopParams) {
	desktopHeld.mu.Lock()
	defer desktopHeld.mu.Unlock()
	switch p.Action {
	case "click", "double_click", "triple_click", "right_click", "middle_click",
		"move", "scroll", "modifier_click", "mouse_down", "mouse_up":
		desktopHeld.cursorX, desktopHeld.cursorY, desktopHeld.cursorOK = p.X, p.Y, true
	case "drag":
		desktopHeld.cursorX, desktopHeld.cursorY, desktopHeld.cursorOK = p.ToX, p.ToY, true
	}
	switch p.Action {
	case "mouse_down":
		name := desktopButtonName(p.Button)
		desktopHeld.buttons[name] = desktopHeldButton{Button: name, X: p.X, Y: p.Y}
	case "mouse_up":
		delete(desktopHeld.buttons, desktopButtonName(p.Button))
	}
}

func (r *desktopHeldRegistry) snapshot() []desktopHeldButton {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]desktopHeldButton, 0, len(r.buttons))
	for _, b := range r.buttons {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Button < out[j].Button })
	return out
}

func (r *desktopHeldRegistry) release(button string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.buttons, button)
}

// cursor returns the last position the agent moved the cursor to.
func (r *desktopHeldRegistry) cursor() (x, y int, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cursorX, r.cursorY, r.cursorOK
}

// desktopHeldDescribe renders what is held, for dry_run and the result line.
func desktopHeldDescribe() string {
	held := desktopHeld.snapshot()
	if len(held) == 0 {
		return "nothing is held"
	}
	parts := make([]string, 0, len(held))
	for _, b := range held {
		parts = append(parts, fmt.Sprintf("%s button (pressed at %d,%d)", b.Button, b.X, b.Y))
	}
	return strings.Join(parts, ", ")
}

// desktopReleaseAll lets go of every button mouse_down left held. The release
// is posted where the agent last moved the cursor to (a drag in progress then
// ends where the pointer is), or at the press position when it never moved.
// A button that cannot be released stays in the registry and is reported.
func desktopReleaseAll(ctx context.Context) (Result, error) {
	held := desktopHeld.snapshot()
	if len(held) == 0 {
		return Result{Content: "release_all: nothing is held"}, nil
	}
	cx, cy, cursorKnown := desktopHeld.cursor()
	var lines []string
	stuck := 0
	for _, b := range held {
		rx, ry := b.X, b.Y
		if cursorKnown {
			rx, ry = cx, cy
		}
		res, err := executeDesktopControl(ctx, desktopParams{Action: "mouse_up", X: rx, Y: ry, Button: b.Button})
		if err != nil || res.IsError {
			stuck++
			lines = append(lines, fmt.Sprintf("  %s button (pressed at %d,%d): release failed - %v", b.Button, b.X, b.Y, resultError(err, res)))
			continue
		}
		desktopHeld.release(b.Button)
		lines = append(lines, fmt.Sprintf("  %s button (pressed at %d,%d) released at %d,%d", b.Button, b.X, b.Y, rx, ry))
	}
	content := fmt.Sprintf("release_all: released %d of %d held button(s)\n%s", len(held)-stuck, len(held), strings.Join(lines, "\n"))
	if stuck > 0 {
		return Result{IsError: true, Content: content}, nil
	}
	return Result{Content: content}, nil
}

// desktopCancelReleaseTimeout bounds the detached release after a cancel.
const desktopCancelReleaseTimeout = 2 * time.Second

// releaseHeldIfCancelled is the kill switch: when the caller's context was
// cancelled (Esc twice / abort) and a mouse_down is still held, it lets go of
// the button on a short detached context - the cancelled one cannot post -
// and appends what happened to the result.
func releaseHeldIfCancelled(ctx context.Context, res Result) Result {
	if ctx.Err() == nil || len(desktopHeld.snapshot()) == 0 {
		return res
	}
	detached, cancel := context.WithTimeout(context.Background(), desktopCancelReleaseTimeout)
	defer cancel()
	rel, _ := desktopReleaseAll(detached)
	if res.Content == "" {
		res.Content = "cancelled: " + strings.TrimSpace(rel.Content)
		return res
	}
	res.Content += "\ncancelled: " + strings.TrimSpace(rel.Content)
	return res
}

// resultError flattens a failed action into one message.
func resultError(err error, res Result) string {
	if err != nil {
		return err.Error()
	}
	return strings.TrimSpace(res.Content)
}
