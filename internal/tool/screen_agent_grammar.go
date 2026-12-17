package tool

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// agentCommand is one parsed line of the screen_agent planner grammar.
type agentCommand struct {
	Kind   string // click | double_click | right_click | move | drag | type | press | scroll | menu | wait | done | note
	Line   string // canonical text, for the transcript and the repeat guard
	Params desktopParams
	Text   string // type text / note text / done summary
	Wait   time.Duration
}

// agentMaxPlanLines bounds how many commands one planner answer may carry;
// the loop re-observes after a batch, so a long plan would run blind.
const agentMaxPlanLines = 4

// agentTarget parses the click-family target: an element ref (@e3), a point
// (412 88) or a quoted / bare label ("Save", Save).
func agentTarget(rest string, p *desktopParams) error {
	rest = strings.TrimSpace(rest)
	switch {
	case rest == "":
		return fmt.Errorf("missing target")
	case strings.HasPrefix(rest, "@"):
		p.Ref = rest
		p.Action = "click"
	case isAgentPoint(rest):
		x, y, _ := strings.Cut(rest, " ")
		p.X, _ = strconv.Atoi(x)
		p.Y, _ = strconv.Atoi(y)
		p.Action = "click"
	default:
		p.Text = unquoteAgent(rest)
		p.Action = "find_and_click"
	}
	return nil
}

func isAgentPoint(rest string) bool {
	a, b, ok := strings.Cut(rest, " ")
	if !ok {
		return false
	}
	_, err1 := strconv.Atoi(a)
	_, err2 := strconv.Atoi(b)
	return err1 == nil && err2 == nil
}

func unquoteAgent(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

func agentNum(s string) (int, bool) {
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// parseAgentLines turns a planner answer into commands. Blank lines and
// lines starting with '#' are dropped; every other line must be a known verb,
// and the first unknown one is reported (the loop stops on it rather than
// guessing what the model meant).
func parseAgentLines(out string) ([]agentCommand, error) {
	var cmds []agentCommand
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "```") {
			continue
		}
		cmd, err := parseAgentLine(line)
		if err != nil {
			return cmds, fmt.Errorf("line %q: %w", line, err)
		}
		cmds = append(cmds, cmd)
		if len(cmds) > agentMaxPlanLines {
			return cmds[:agentMaxPlanLines], nil
		}
	}
	return cmds, nil
}

func parseAgentLine(line string) (agentCommand, error) {
	verb, rest, _ := strings.Cut(line, " ")
	rest = strings.TrimSpace(rest)
	cmd := agentCommand{Kind: verb, Line: line}
	p := desktopParams{}
	switch verb {
	case "click", "double_click", "right_click", "middle_click":
		if err := agentTarget(rest, &p); err != nil {
			return cmd, fmt.Errorf("%s needs a target (@ref, x y or label)", verb)
		}
		if verb != "click" {
			// find_and_click is left-click only: a labelled right/double click
			// is resolved by the planner through find_element first.
			if p.Action == "find_and_click" {
				return cmd, fmt.Errorf("%s needs @ref or x y (labels resolve to a left click)", verb)
			}
			p.Action = verb
		}
	case "move":
		if !isAgentPoint(rest) {
			return cmd, fmt.Errorf("move needs x y")
		}
		x, y, _ := strings.Cut(rest, " ")
		p.Action = "move"
		p.X, _ = strconv.Atoi(x)
		p.Y, _ = strconv.Atoi(y)
	case "drag":
		f := strings.Fields(rest)
		if len(f) != 4 {
			return cmd, fmt.Errorf("drag needs x1 y1 x2 y2")
		}
		nums := make([]int, 4)
		for i, s := range f {
			n, ok := agentNum(s)
			if !ok {
				return cmd, fmt.Errorf("drag needs numeric x1 y1 x2 y2")
			}
			nums[i] = n
		}
		p = desktopParams{Action: "drag", X: nums[0], Y: nums[1], ToX: nums[2], ToY: nums[3]}
	case "type":
		if rest == "" {
			return cmd, fmt.Errorf("type needs text")
		}
		p = desktopParams{Action: "type", Text: unquoteAgent(rest)}
	case "press":
		if rest == "" {
			return cmd, fmt.Errorf("press needs a key chord such as cmd+s or return")
		}
		p = desktopParams{Action: "key_press", Text: unquoteAgent(rest)}
	case "scroll":
		p = desktopParams{Action: "scroll", Direction: "down", Amount: 3}
		f := strings.Fields(rest)
		if len(f) > 0 && (strings.EqualFold(f[0], "up") || strings.EqualFold(f[0], "down")) {
			p.Direction = strings.ToLower(f[0])
			f = f[1:]
		}
		if len(f) > 0 {
			if n, ok := agentNum(f[0]); ok {
				p.Amount = n
				f = f[1:]
			}
		}
		if len(f) > 0 {
			// optional "at x y" (the "at" may be omitted); anything else is a slip
			if strings.EqualFold(f[0], "at") {
				f = f[1:]
			}
			if len(f) != 2 {
				return cmd, fmt.Errorf("scroll takes [up|down] [lines] [at x y]")
			}
			x, ok1 := agentNum(f[0])
			y, ok2 := agentNum(f[1])
			if !ok1 || !ok2 {
				return cmd, fmt.Errorf("scroll at needs x y")
			}
			p.X, p.Y = x, y
		}
	case "menu":
		if rest == "" {
			return cmd, fmt.Errorf("menu needs a path such as File > Save")
		}
		p = desktopParams{Action: "menu_select", Text: unquoteAgent(rest)}
	case "wait":
		ms, ok := agentNum(rest)
		if !ok || ms < 0 {
			return cmd, fmt.Errorf("wait needs a number of milliseconds")
		}
		if ms > 5000 {
			ms = 5000
		}
		cmd.Wait = time.Duration(ms) * time.Millisecond
	case "done", "note", "say":
		cmd.Text = unquoteAgent(rest)
	default:
		return cmd, fmt.Errorf("unknown verb %q", verb)
	}
	cmd.Params = p
	return cmd, nil
}

// agentNoChangeHint is appended to an observation when a click produced no
// visible change; the repeat guard reads it.
const agentNoChangeHint = "[no visible screen change"

// agentRepeatGuardProgressCap bounds identical lines that each change the
// screen. Legitimate tasks repeat a line on purpose ("click + three times",
// scrolling a long page) and the screen changes every time; the old rule
// stopped on the third identical line regardless and ended both of those
// runs early (seen live through screen-eval). The cap still ends a run on
// a busy screen that changes whatever the planner does.
const agentRepeatGuardProgressCap = 8

// agentRepeatGuard stops a loop that keeps issuing the same line without the
// screen ever responding: the second identical line in a row with no change
// is already a miss.
type agentRepeatGuard struct {
	last    string
	count   int
	stopped bool
}

func (g *agentRepeatGuard) note(line string, changed bool) string {
	if line == g.last {
		g.count++
	} else {
		g.last, g.count = line, 1
	}
	switch {
	case g.count >= 2 && !changed:
		g.stopped = true
		return fmt.Sprintf("repeat guard: %q repeated with no screen change - stopping", line)
	case g.count >= agentRepeatGuardProgressCap:
		g.stopped = true
		return fmt.Sprintf("repeat guard: %q issued %d times in a row - stopping", line, g.count)
	}
	return ""
}

// agentInstantSimple keeps the instant grammar to single-purpose phrases: a
// "find" that names another action ("find the file and delete it") belongs
// to the planner. Seen live: the whole sentence was typed into the find
// field because the prefix match was greedy.
func agentInstantSimple(text string) bool {
	if len(strings.Fields(text)) > 8 {
		return false
	}
	for _, w := range []string{" and ", " then ", " or ", " after ", " before ", " so ", ";", ",", "并且", "然后", "之后再"} {
		if strings.Contains(strings.ToLower(text), w) {
			return false
		}
	}
	for _, v := range []string{"delete", "remove", "open", "click", "press", "type", "send", "save", "close", "quit", "rename", "copy", "move", "删除", "打开", "点击", "发送", "保存", "关闭"} {
		if strings.Contains(strings.ToLower(text), v) {
			return false
		}
	}
	return true
}

// instantAgentCommands recognises a task that needs no planning at all and
// maps it to desktop commands (the instant grammar). Only whole-phrase tasks
// match, so "scroll down and open the menu" still goes to the planner.
func instantAgentCommands(task string) ([]agentCommand, bool) {
	t := strings.ToLower(strings.TrimSpace(task))
	t = strings.Trim(t, ".!")
	one := func(line string, p desktopParams) ([]agentCommand, bool) {
		return []agentCommand{{Kind: p.Action, Line: line, Params: p}}, true
	}
	press := func(key string) ([]agentCommand, bool) {
		return one("press "+key, desktopParams{Action: "key_press", Text: key})
	}
	switch t {
	case "reload", "refresh", "reload page", "refresh page":
		return press("cmd+r")
	case "back", "go back", "browser back":
		return press("cmd+[")
	case "forward", "go forward":
		return press("cmd+]")
	case "new tab", "open new tab":
		return press("cmd+t")
	case "close tab":
		return press("cmd+w")
	case "next tab":
		return press("ctrl+tab")
	case "previous tab", "prev tab":
		return press("ctrl+shift+tab")
	case "zoom in":
		return press("cmd+=")
	case "zoom out":
		return press("cmd+-")
	case "page down", "pagedown":
		return press("pagedown")
	case "page up", "pageup":
		return press("pageup")
	case "minimize", "minimise", "minimize window":
		return press("cmd+m")
	case "fullscreen", "full screen", "toggle fullscreen":
		return press("ctrl+cmd+f")
	}
	scroll := func(dir string, rest string) ([]agentCommand, bool) {
		p := desktopParams{Action: "scroll", Direction: dir, Amount: 3}
		if rest != "" {
			if n, ok := agentNum(rest); ok && n > 0 && n <= 50 {
				p.Amount = n
			} else {
				return nil, false
			}
		}
		return one(strings.TrimSpace("scroll "+dir+" "+rest), p)
	}
	if dir, rest, ok := strings.Cut(t, " "); ok && dir == "scroll" && (rest == "up" || strings.HasPrefix(rest, "up ") || rest == "down" || strings.HasPrefix(rest, "down ")) {
		d, n, _ := strings.Cut(rest, " ")
		return scroll(d, n)
	}
	if text, ok := strings.CutPrefix(t, "find "); ok && strings.TrimSpace(text) != "" && agentInstantSimple(text) {
		return []agentCommand{
			{Kind: "key_press", Line: "press cmd+f", Params: desktopParams{Action: "key_press", Text: "cmd+f"}},
			{Kind: "type", Line: "type " + strings.TrimSpace(text), Params: desktopParams{Action: "type", Text: strings.TrimSpace(text)}},
		}, true
	}
	return nil, false
}
