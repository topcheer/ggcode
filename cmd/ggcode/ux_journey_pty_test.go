package main

// UX journeys on a real pty (opt-in: GGCODE_UX=1). The UX self-review loop
// (owner request 2026-12-29: "模拟人类的真实操作进行不断的用户体验自我改进"):
// the real binary runs on a pty with the real provider config in a throwaway
// HOME, a journey types like a person (rune by rune, pauses between steps),
// and every step's screen is written to GGCODE_UX_OUT as a file - the
// reviewer reads the screens the way the human saw them and files what is
// wrong, the fix is verified by running the journey again.
//
//	GGCODE_UX=1 GGCODE_E2E_BIN=$PWD/bin/ggcode GGCODE_UX_OUT=/tmp/ggcode-ux \
//	go test -tags goolm ./cmd/ggcode -run TestUXJourney -v -timeout 40m
//
// GGCODE_UX_HOLD_SECS keeps the TUI alive (Room up, WebUI on) for that long
// after the chat step, with the WebUI URL in GGCODE_UX_OUT/webui.url, so a
// browser-driven journey can run against the same process meanwhile.

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty/v2"
	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
)

type uxJourney struct {
	t    *testing.T
	ptmx *os.File // pty driver
	sc   *roomE2EScreen
	tmux string // tmux driver: the session name
	out  string
	step int
	log  *os.File
}

// rows is the screen the human sees now, one string per row.
func (j *uxJourney) rows() []string {
	if j.tmux != "" {
		return tmuxCapture(j.tmux)
	}
	return j.sc.rows(roomE2ECols, roomE2ERows)
}

func (j *uxJourney) text() string { return strings.Join(j.rows(), "\n") }

// tmuxCapture renders the pane through tmux: a real terminal's view, wide
// characters and clipping included (the pty emulator is a fallback).
func tmuxCapture(sess string) []string {
	out, err := exec.Command("tmux", "capture-pane", "-p", "-t", sess).Output()
	if err != nil {
		return []string{"(capture failed: " + err.Error() + ")"}
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return lines
}

// shot renders the screen the human sees now and files it under out.
func (j *uxJourney) shot(name string) string {
	j.step++
	rows := j.rows()
	text := strings.Join(rows, "\n")
	file := filepath.Join(j.out, fmt.Sprintf("%02d-%s.txt", j.step, name))
	_ = os.WriteFile(file, []byte(text), 0o644)
	nonEmpty := roomE2ENonEmpty(rows)
	if len(nonEmpty) > 32 {
		nonEmpty = nonEmpty[len(nonEmpty)-32:]
	}
	fmt.Fprintf(j.log, "\n===== %02d %s =====\n%s\n", j.step, name, strings.Join(nonEmpty, "\n"))
	return text
}

func (j *uxJourney) note(format string, args ...interface{}) {
	fmt.Fprintf(j.log, "--- "+format+"\n", args...)
}

// expect waits for cond on the screen; a timeout is filed, not fatal: the
// journey goes on so one dead end does not hide the rest.
func (j *uxJourney) expect(what string, timeout time.Duration, cond func(string) bool) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if txt := j.text(); cond(txt) {
			return txt, true
		}
		time.Sleep(200 * time.Millisecond)
	}
	j.note("TIMEOUT (%s) waiting for %s", timeout, what)
	return j.text(), false
}

func (j *uxJourney) has(s string) func(string) bool {
	return func(txt string) bool { return strings.Contains(txt, s) }
}

// working matches the header's "◆ n" whatever the UI language: the status
// word after it is translated (i18n 2026-12-29), the glyph and the count are
// not.
// lang is the UI language the journey's HOME runs with (GGCODE_UX_LANG;
// zh like the copied config by default). Every fixed string the journey
// looks for goes through the catalog (tr / hasf), so one run proves any
// language (owner question 2026-12-29: Room mode had no i18n).
func (j *uxJourney) lang() string {
	if l := strings.TrimSpace(os.Getenv("GGCODE_UX_LANG")); l != "" {
		return l
	}
	return "zh"
}

func (j *uxJourney) tr(key string) string { return tui2.TrUILang(j.lang(), key) }

// trLead is the start of a translated placeholder: the composer may cut it
// at the width, so the check reads the first runes only.
func (j *uxJourney) trLead(key string) string {
	r := []rune(j.tr(key))
	return string(r[:min(7, len(r))])
}

// hasf is has for a catalog format string: the args given are literal, a
// nil arg and the rest of the sentence are a wildcard (the path, the model,
// the reason: the agent's own data).
func (j *uxJourney) hasf(key string, args ...any) func(string) bool {
	f := j.tr(key)
	var re strings.Builder
	i := 0
	for {
		k := strings.Index(f[i:], "%")
		if k < 0 {
			re.WriteString(flex(f[i:]))
			break
		}
		re.WriteString(flex(f[i : i+k]))
		verb := f[i+k+1 : i+k+2]
		i += k + 2
		if len(args) > 0 && args[0] != nil {
			re.WriteString(flex(fmt.Sprintf("%"+verb, args[0])))
			args = args[1:]
			continue
		}
		break
	}
	pat := regexp.MustCompile(re.String())
	return func(s string) bool { return pat.MatchString(s) }
}

// flex quotes a literal for a regex with one difference: a space matches any
// run of whitespace, so a notice wrapped in the stream still matches.
func flex(s string) string {
	parts := strings.Split(s, " ")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return strings.Join(parts, `\s+`)
}

func (j *uxJourney) joined(name string) func(string) bool {
	return j.hasf("%s joined: %s · %s", name, nil)
}

func (j *uxJourney) left(name string) func(string) bool {
	return j.hasf("%s left (by %s)", name, nil)
}

func (j *uxJourney) working(n int) func(string) bool {
	re := regexp.MustCompile(`◆ ` + strconv.Itoa(n) + `\b`)
	return func(t string) bool { return re.MatchString(t) }
}

// type types like a person (rune by rune); the slash strip and the @ strip
// react on the way, as they would for a human.
func (j *uxJourney) typeText(s string) {
	if j.tmux != "" {
		for _, r := range s {
			_ = exec.Command("tmux", "send-keys", "-t", j.tmux, "-l", string(r)).Run()
			time.Sleep(25 * time.Millisecond)
		}
		return
	}
	for _, r := range s {
		_, _ = j.ptmx.WriteString(string(r))
		time.Sleep(18 * time.Millisecond)
	}
}

// key presses one key: Enter, Tab, Escape, Down, C-c, M-r (tmux names; the
// pty driver takes the raw bytes).
func (j *uxJourney) key(name string) {
	if j.tmux != "" {
		_ = exec.Command("tmux", "send-keys", "-t", j.tmux, name).Run()
		return
	}
	raw := map[string]string{"Enter": "\r", "Tab": "\t", "Escape": "\x1b", "Down": "\x1b[B", "Up": "\x1b[A", "C-c": "\x03", "M-r": "\x1br", "BSpace": "\x7f"}[name]
	_, _ = j.ptmx.WriteString(raw)
}

func (j *uxJourney) pause(d time.Duration) { time.Sleep(d) }

// command types a slash command the way a careful human does: in pieces,
// glancing at the composer after each one. Under load the terminal can
// deliver only part of a piece, or the composer can lose the keyboard
// mid-way (UX journey runs 10, 13, 14, 17: a spawn command cut at 40-88
// runes, the rest never arriving); a human looks, clicks back into the
// composer and types what is missing. Then Enter, and the composer must be
// empty - otherwise Enter again, as a human would.
func (j *uxJourney) command(cmd string) {
	for attempt := 0; attempt < 4; attempt++ {
		cur := j.composerText()
		if cur == cmd {
			break
		}
		if !strings.HasPrefix(cmd, cur) {
			j.note("composer holds %q, not a prefix of %q: clearing with C-u and typing again", cur, cmd)
			j.key("C-u")
			j.pause(300 * time.Millisecond)
			cur = j.composerText()
			if cur != "" {
				j.note("composer still holds %q after C-u", cur)
			}
		}
		j.typeText(cmd[len(cur):])
		if j.waitComposer(len([]rune(cmd)), 4*time.Second) {
			break
		}
		now := j.composerText()
		j.note("composer received %d of %d runes (attempt %d): focusing the composer again", len([]rune(now)), len([]rune(cmd)), attempt+1)
		j.focusComposer()
	}
	j.pause(350 * time.Millisecond)
	j.key("Enter")
	j.pause(900 * time.Millisecond)
	// A human sees whether Enter went through: the composer empties.
	if cur := j.composerText(); cur != "" && strings.HasPrefix(cmd, cur) {
		j.note("composer still holds %d runes after Enter; pressing Enter again", len([]rune(cur)))
		j.key("Enter")
		j.pause(900 * time.Millisecond)
		if cur = j.composerText(); cur != "" {
			j.note("composer not cleared: %q", cur)
		}
	}
}

// waitComposer waits for the composer to show at least n runes (of the
// command being typed) and reports whether it did.
func (j *uxJourney) waitComposer(n int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len([]rune(j.composerText())) >= n {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// composerText is the composer row without the prompt ("" when no row).
func (j *uxJourney) composerText() string {
	line := j.composerLine()
	line = strings.TrimPrefix(line, "❯")
	// The placeholder is not text.
	if strings.Contains(line, "…") && (strings.Contains(line, j.trLead("Post to the Room (@agent names one; otherwise the room host takes it)…")) || strings.Contains(line, j.trLead("Message or /command…  (enter send · ctrl+j newline · ctrl+p palette)"))) {
		return ""
	}
	return strings.TrimSpace(line)
}

var uxURLRE = regexp.MustCompile(`https?://[A-Za-z0-9.\-]+(?::\d+)?(?:/[^\s│▌]*)?`)

func TestUXJourneyRoomFromScratch(t *testing.T) {
	if os.Getenv("GGCODE_UX") != "1" {
		t.Skip("opt-in: set GGCODE_UX=1 (real binary, real provider)")
	}
	srcHome := os.Getenv("GGCODE_E2E_HOME")
	if srcHome == "" {
		// TestMain points HOME at a throwaway dir: the real user's home instead.
		if u, err := user.Current(); err == nil {
			srcHome = u.HomeDir
		}
	}
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	tmp := t.TempDir()
	bin := os.Getenv("GGCODE_E2E_BIN")
	if bin == "" {
		bin = filepath.Join(root, "bin", "ggcode")
	}
	out := os.Getenv("GGCODE_UX_OUT")
	if out == "" {
		out = filepath.Join(os.TempDir(), "ggcode-ux", time.Now().Format("20060102-150405"))
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Logf("UX_OUT=%s", out)

	// A throwaway git workspace and a HOME that is a copy of the configured
	// one: nothing of the real ~/.ggcode is touched.
	ws := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(ws, "README.md"), []byte("# ux journey\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("# AGENTS.md\n\nAnswer in one short line.\n"), 0o644)
	gitEnv := append(os.Environ(), "GIT_AUTHOR_NAME=ux", "GIT_AUTHOR_EMAIL=ux@local", "GIT_COMMITTER_NAME=ux", "GIT_COMMITTER_EMAIL=ux@local")
	roomE2ERun(t, ws, gitEnv, "git", "init", "-q")
	roomE2ERun(t, ws, gitEnv, "git", "add", "README.md", "AGENTS.md")
	roomE2ERun(t, ws, gitEnv, "git", "commit", "-qm", "init")
	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ggcode.yaml", "keys.env"} {
		body, err := os.ReadFile(filepath.Join(srcHome, ".ggcode", name))
		if err != nil {
			t.Skipf("no %s to copy (set GGCODE_E2E_HOME): %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(home, ".ggcode", name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// GGCODE_UX_LANG runs the journey in another UI language: the config's
	// language line is the one the binary reads.
	if lang := strings.TrimSpace(os.Getenv("GGCODE_UX_LANG")); lang != "" {
		cfgPath := filepath.Join(home, ".ggcode", "ggcode.yaml")
		body, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		text := string(body)
		if re := regexp.MustCompile(`(?m)^language:.*$`); re.MatchString(text) {
			text = re.ReplaceAllString(text, "language: "+lang)
		} else {
			text += "\nlanguage: " + lang + "\n"
		}
		if err := os.WriteFile(cfgPath, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var ptmx *os.File
	sc := &roomE2EScreen{}
	var exited chan error
	var cmd *exec.Cmd
	sess := ""
	useTmux := os.Getenv("GGCODE_UX_PTY") != "1" && exec.Command("tmux", "-V").Run() == nil
	if useTmux {
		// The human's terminal: the real binary inside a detached tmux session,
		// every screen captured through tmux (a faithful terminal view).
		sess = fmt.Sprintf("ggcode-ux-%d", time.Now().UnixNano()%1000000)
		env := []string{"env", "HOME=" + home, "TERM=xterm-256color"}
		for _, e := range os.Environ() {
			if !strings.HasPrefix(e, "HOME=") && !strings.HasPrefix(e, "TERM=") && !strings.HasPrefix(e, "TMUX=") {
				env = append(env, e)
			}
		}
		args := append([]string{"new-session", "-d", "-s", sess, "-x", fmt.Sprint(roomE2ECols), "-y", fmt.Sprint(roomE2ERows), "-c", ws}, append(env, bin)...)
		if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
			t.Skipf("tmux cannot start the TUI: %v\n%s", err, out)
		}
		defer exec.Command("tmux", "kill-session", "-t", sess).Run()
	} else {
		cmd = exec.Command(bin)
		cmd.Dir = ws
		for _, e := range os.Environ() {
			if strings.HasPrefix(e, "HOME=") || strings.HasPrefix(e, "TERM=") {
				continue
			}
			cmd.Env = append(cmd.Env, e)
		}
		cmd.Env = append(cmd.Env, "HOME="+home, "TERM=xterm-256color")
		var err error
		ptmx, err = pty.StartWithSize(cmd, &pty.Winsize{Cols: roomE2ECols, Rows: roomE2ERows})
		if err != nil {
			t.Skipf("cannot start a pty here: %v", err)
		}
		defer ptmx.Close()
		exited = make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		go func() {
			buf := make([]byte, 8192)
			for {
				n, err := ptmx.Read(buf)
				if n > 0 {
					_, _ = sc.Write(buf[:n])
				}
				if err != nil {
					return
				}
			}
		}()
	}

	log, err := os.Create(filepath.Join(out, "journey.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	j := &uxJourney{t: t, ptmx: ptmx, sc: sc, tmux: sess, out: out, log: log}
	driver := "tmux (" + sess + ")"
	if sess == "" {
		driver = "pty"
	}
	j.note("binary %s\nworkspace %s\nhome %s\ndriver %s", bin, ws, home, driver)

	// 0. The single-agent screen.
	j.expect("the composer", 90*time.Second, j.has("Message or /command"))
	j.pause(1500 * time.Millisecond)
	j.shot("home")
	j.focusComposer()

	// 1. /room from the home composer.
	j.command("/room")
	j.expect("the Room header after /room", 30*time.Second, j.has("Alt+B board"))
	j.pause(1500 * time.Millisecond)
	j.shot("room-on")

	// 2. /webui typed in the Room: the home panel opens with the WebUI panel.
	j.command("/webui")
	_, ok := j.expect("the WebUI URL", 60*time.Second, func(s string) bool { return uxURLRE.MatchString(s) })
	txt := j.shot("webui")
	if m := uxExtractURL(txt); m != "" {
		_ = os.WriteFile(filepath.Join(out, "webui.url"), []byte(m+"\n"), 0o600)
		j.note("WEBUI_URL=%s (found=%v)", strings.SplitN(m, "#", 2)[0], ok)
	} else {
		j.note("WEBUI_URL not found on screen (found=%v)", ok)
	}
	if m := uxExtractURL(txt); m != "" {
		_ = os.WriteFile(filepath.Join(out, "webui.url"), []byte(m+"\n"), 0o600)
		j.wsProbe(m)
	}
	j.pause(2000 * time.Millisecond)
	// Close the panel, back to the Room (Alt+R), as the hints promise.
	j.key("Escape")
	j.pause(800 * time.Millisecond)
	j.key("M-r")
	j.pause(1200 * time.Millisecond)
	j.shot("after-webui-alt-r")

	// The browser half: a real headless Chrome drives the WebUI of this very
	// process while the TUI shows the Room (the WebUI mirrors the TUI's
	// focus, so the browser lands on the Room console) - GGCODE_UX_WEB=1.
	if os.Getenv("GGCODE_UX_WEB") == "1" {
		j.runWebJourney()
		// The browser's last command (/webui) opened the dialog on the TUI's
		// home panel; a human closes it and comes back to the Room.
		j.key("Escape")
		j.pause(800 * time.Millisecond)
		j.key("M-r")
		j.pause(1200 * time.Millisecond)
		txt := j.shot("after-web-journey")
		if !strings.Contains(txt, j.tr("Tab agent · enter open · Alt+B board")) {
			// Still on the home panel: a human presses Alt+R again.
			j.note("after the browser's /webui: Escape + Alt+R left the home panel on screen; pressing Alt+R again")
			j.key("M-r")
			j.pause(1200 * time.Millisecond)
			j.shot("after-web-journey-2")
		}
	}

	// 3. Spawn an agent from the Room composer.
	j.focusComposer()
	j.command(`/agent spawn ux-worker --workspace . --new --charter "You are ux-worker, a test agent. Reply in one short line."`)
	j.expect("ux-worker joined", 180*time.Second, func(s string) bool {
		for _, l := range j.rows() {
			if j.joined("ux-worker")(l) {
				return true
			}
		}
		return false
	})
	j.pause(2500 * time.Millisecond)
	j.shot("spawned")

	// 4. /agent list and /help in the Room: readable, every line.
	j.focusComposer()
	j.command("/agent list")
	j.expect("the agent list", 20*time.Second, j.has("- ux-worker"))
	j.pause(800 * time.Millisecond)
	j.shot("agent-list")
	j.command("/help")
	j.pause(1200 * time.Millisecond)
	j.shot("room-help")

	// 5. The AGENTS list: Tab, Down, Enter - open an agent, Alt+R back.
	j.key("Tab")
	j.pause(600 * time.Millisecond)
	j.shot("agents-focused")
	j.key("Down")
	j.pause(300 * time.Millisecond)
	j.key("Enter")
	j.pause(2500 * time.Millisecond)
	j.shot("agent-panel")
	j.key("M-r")
	j.pause(1200 * time.Millisecond)
	j.shot("back-from-panel")

	// 6. A human post: the Room host routes it, an agent answers here.
	j.focusComposer()
	j.typeText("hello, please reply in one short line")
	j.pause(400 * time.Millisecond)
	j.key("Enter")
	j.pause(1500 * time.Millisecond)
	j.shot("posted")
	// "working" is read from the header only: the stream keeps older
	// `/agent list` rows that say "working" too.
	j.expect("an agent working", 60*time.Second, j.working(1))
	j.shot("working")
	j.expect("the agents idle again (answer arrived)", 240*time.Second, j.working(0))
	j.pause(1500 * time.Millisecond)
	j.shot("answered")

	// 6b. A human resizes the terminal: the Room must re-lay out, the
	//      composer and the agents column stay (tmux driver only).
	if j.tmux != "" {
		_ = exec.Command("tmux", "resize-window", "-t", j.tmux, "-x", "120", "-y", "36").Run()
		j.pause(1500 * time.Millisecond)
		txt = j.shot("resized-120")
		j.note("after a resize to 120x36: header=%v composer=%v agents=%v", strings.Contains(txt, "Room ·"), strings.Contains(txt, "❯"), strings.Contains(txt, "AGENTS"))
		_ = exec.Command("tmux", "resize-window", "-t", j.tmux, "-x", fmt.Sprint(roomE2ECols), "-y", fmt.Sprint(roomE2ERows)).Run()
		j.pause(1500 * time.Millisecond)
		j.shot("resized-back")
	}

	// 6c. The command palette (Ctrl+P): a human browses the commands;
	//      Escape hands the keyboard back.
	j.focusComposer()
	j.key("C-p")
	j.expect("the command strip after Ctrl+P", 5*time.Second, j.has("/agent"))
	txt = j.shot("palette")
	j.note("Ctrl+P on the Room: composer=%q strip shows commands=%v", j.composerText(), strings.Contains(txt, "/agent"))
	// A human picks nothing here: Esc closes the strip, the text stays.
	j.key("Escape")
	j.pause(600 * time.Millisecond)
	j.key("C-u")
	j.pause(600 * time.Millisecond)
	j.shot("palette-closed")
	j.focusComposer()

	// 6d. The Board (Alt+B) with its empty state, and back the same way.
	j.key("M-b")
	j.pause(1500 * time.Millisecond)
	txt = j.shot("board")
	j.note("board open=%v", strings.Contains(txt, "Board"))
	j.key("M-b")
	j.pause(1200 * time.Millisecond)
	j.shot("board-closed")
	j.focusComposer()

	// 6e. A worktree agent: spawn with the default worktree, read the
	//      relative path in the list, close it from the Room, and the
	//      keyboard stays in the composer.
	j.command(`/agent spawn dev --new --charter "You are dev, a test agent. Reply in one short line."`)
	j.expect("dev joined", 180*time.Second, j.joined("dev"))
	j.command("/agent list")
	j.expect("the worktree path in the list", 20*time.Second, j.has(".ggcode/worktrees/dev"))
	txt = j.shot("worktree-agent")
	j.note("worktree agent listed relatively: %v", strings.Contains(txt, ".ggcode/worktrees/dev"))
	// The join row in the stream reads the same way, not as an absolute
	// temp path wrapping the Room.
	for _, l := range j.rows() {
		if j.joined("dev")(l) {
			j.note("the join row prints an absolute path: %s", strings.TrimSpace(l))
		}
	}
	// @dev from the Room wakes exactly that agent; its answer is a row
	// with dev's own name as the speaker.
	j.focusComposer()
	j.typeText("@dev hello dev, please reply in one short line")
	j.pause(400 * time.Millisecond)
	j.key("Enter")
	j.expect("dev working after the mention", 60*time.Second, j.working(1))
	j.shot("mention-dev-working")
	j.expect("dev idle again (answer arrived)", 240*time.Second, j.working(0))
	j.pause(1500 * time.Millisecond)
	txt = j.shot("mention-dev-answered")
	// dev's own words reach the Room as its speaker rows (dev via room_say,
	// dev_main via the panel mirror), not only into its own panel.
	answered := false
	for _, l := range j.rows() {
		l = strings.TrimSpace(l)
		if (strings.HasPrefix(l, "dev ") || strings.HasPrefix(l, "dev_main ")) && !strings.Contains(l, "hello dev") {
			answered = true
		}
	}
	j.note("dev's answer in the stream as its own row: %v", answered)
	// /all reaches every agent; each answers under its own name.
	j.focusComposer()
	j.command("/all everyone, please reply in one short line")
	// /all names home too: two or three of them may be working at once, and
	// the turns may not overlap at all - then "◆ 1" is the proof.
	j.expect("agents working after /all", 60*time.Second, func(t string) bool {
		return j.working(1)(t) || j.working(2)(t) || j.working(3)(t)
	})
	j.shot("all-working")
	j.expect("all idle again", 300*time.Second, j.working(0))
	j.pause(1500 * time.Millisecond)
	txt = j.shot("all-answered")
	for _, name := range []string{"ux-worker", "dev"} {
		said := false
		for _, l := range j.rows() {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, name+" ") || strings.HasPrefix(l, name+"_") {
				said = true
			}
		}
		j.note("/all: %s answered in the Room: %v", name, said)
	}
	// 6g'. Agent to agent: the human asks dev to get a word from ux-worker;
	//       dev mentions ux-worker through the Room (room_say), ux-worker
	//       wakes and answers under its own name - the conversation between
	//       the two is the human's to read.
	j.focusComposer()
	j.command("@dev please ask ux-worker to say hello back to the Room: use room_say with a message that mentions @ux-worker, nothing else")
	j.expect("dev working for ux-worker", 60*time.Second, j.working(1))
	j.expect("dev idle again", 240*time.Second, j.working(0))
	// ux-worker's turn may start right after dev's ends (dev's room_say
	// wakes it) or be over already: wait for its row after dev's mention.
	workerAnswered := false
	seenDevAsk := false
	for i := 0; i < 60 && !workerAnswered; i++ {
		seenDevAsk = false
		for _, l := range j.rows() {
			l = strings.TrimSpace(l)
			// A speaker row reads "name_role  text" (dev_main: spawned without
			// --role); system notices start with "system ".
			if (strings.HasPrefix(l, "dev ") || strings.HasPrefix(l, "dev_")) && strings.Contains(l, "@ux-worker") {
				seenDevAsk = true
			} else if seenDevAsk && (strings.HasPrefix(l, "ux-worker ") || strings.HasPrefix(l, "ux-worker_")) {
				workerAnswered = true
			}
		}
		if !workerAnswered {
			j.pause(5 * time.Second)
		}
	}
	txt = j.shot("agent-to-agent")
	j.note("dev mentioned ux-worker through the Room: %v; ux-worker answered after it: %v", seenDevAsk, workerAnswered)
	j.focusComposer()

	// 6g''. The Board with real content: dev plans one task for itself and
	//        delivers it; the human accepts it on the Board (Alt+B, Enter).
	j.focusComposer()
	j.command("@dev please use plan_create to create a plan with one task for yourself, task_assign it to dev, task_start it, then task_done it")
	j.expect("dev working on the plan", 60*time.Second, j.working(1))
	j.expect("dev idle again (task delivered)", 300*time.Second, j.working(0))
	j.key("M-b")
	j.pause(2500 * time.Millisecond)
	txt = j.shot("board-task")
	j.note("the Board lists dev's task: %v", strings.Contains(txt, "dev"))
	delivered := strings.Contains(txt, "delivered")
	j.note("the task waits for acceptance (delivered): %v", delivered)
	if delivered {
		j.key("Enter")
		j.pause(2000 * time.Millisecond)
		txt = j.shot("board-accepted")
		j.note("the task accepted on the Board: %v", !strings.Contains(txt, "delivered"))
	}
	j.key("M-b")
	j.pause(1500 * time.Millisecond)
	j.focusComposer()

	// 6h. A question back: a hidden agent's ask_user opens over the Room as
	//      a modal titled with the agent's name, the badge counts it, and
	//      the keyboard answers it right there (Space picks, Enter submits);
	//      the agent's reply lands in the Room and the composer has the
	//      keys again.
	j.focusComposer()
	j.typeText(`@ux-worker please call ask_user with ONE single-choice question titled "Tea or coffee?" with choices "tea" and "coffee"; then reply in one short line with my answer`)
	j.pause(400 * time.Millisecond)
	j.key("Enter")
	// The title is the request's title (the model may leave it empty: the
	// dialog says "Clarification") with the agent's name appended; the
	// question text is the prompt below it. The modal covers the whole
	// screen, header included.
	j.expect("the question over the Room, naming the agent", 180*time.Second, j.has("· ux-worker"))
	j.expect("the question text", 5*time.Second, j.has("Tea or coffee?"))
	txt = j.shot("ask-pending")
	j.note("ask_user from a hidden agent over the Room: title names the agent=%v", strings.Contains(txt, "· ux-worker"))
	j.key("Space")
	j.pause(500 * time.Millisecond)
	txt = j.shot("ask-picked")
	j.note("Space picks the choice: %v", strings.Contains(txt, "1/1 answered"))
	j.key("Enter")
	j.pause(1500 * time.Millisecond)
	j.shot("ask-answered")
	j.focusComposer()
	j.expect("ux-worker idle after the answer", 240*time.Second, j.working(0))
	j.pause(1500 * time.Millisecond)
	txt = j.shot("ask-reply")
	replied := false
	for _, l := range j.rows() {
		l = strings.TrimSpace(l)
		if (strings.HasPrefix(l, "ux-worker ") || strings.HasPrefix(l, "ux-worker_")) && strings.Contains(l, "tea") {
			replied = true
		}
	}
	j.note("ux-worker's reply with the answer in the Room: %v", replied)
	j.focusComposer()

	// 6i. Output an agent produced while the human was elsewhere counts on
	//      the Room (① N on its row) and is cleared by looking at the agent
	//      (`/agent <name>` opens the panel; the list's cursor is wherever
	//      the browser left it), and output while the panel is shown is
	//      not unread (the focus is the fleet's, not the clients').
	txt = j.text()
	j.note("unread badge on ux-worker's row before looking: %v", strings.Contains(txt, "ux-worker ①"))
	j.focusComposer()
	j.command("/agent ux-worker")
	j.pause(2500 * time.Millisecond)
	txt = j.shot("unread-panel")
	j.note("ux-worker's panel open: %v", strings.Contains(txt, "ux-worker"))
	j.key("M-r")
	j.pause(1500 * time.Millisecond)
	txt = j.shot("unread-cleared")
	j.note("unread badge gone after looking: %v", !strings.Contains(txt, "ux-worker ①"))
	j.focusComposer()

	j.command("/agent close dev")
	j.expect("dev left", 60*time.Second, j.left("dev"))
	j.pause(1000 * time.Millisecond)
	j.shot("worktree-agent-closed")
	j.focusComposer()
	// The agents column (the "│▌" rows) must not list the closed agent any
	// more; the stream keeps the history rows, as it should.
	still := false
	for _, l := range j.rows() {
		if strings.Contains(l, "│▌") && strings.Contains(l, "dev") {
			still = true
		}
	}
	j.note("closed agent gone from the agents column=%v", !still)

	// Hold with the Room live and the WebUI on, for the browser journey.
	if hold := os.Getenv("GGCODE_UX_HOLD_SECS"); hold != "" {
		var secs int
		if _, err := fmt.Sscanf(hold, "%d", &secs); err == nil && secs > 0 {
			_ = os.WriteFile(filepath.Join(out, "HOLD_START"), []byte("1"), 0o644)
			j.note("HOLD %ds (Room live, WebUI on)", secs)
			time.Sleep(time.Duration(secs) * time.Second)
		}
	}

	// 6f. Spawn without --new asks which session to load: the picker must
	//      be readable from the Room (an overlay, not the hidden home panel)
	//      and Esc cancels back to a composer that has the keys.
	j.focusComposer()
	j.command("/agent spawn qa")
	j.expect("the session picker from the Room", 15*time.Second, j.has("agent qa · "))
	txt = j.shot("spawn-picker")
	j.note("session picker from the Room: visible=%v", strings.Contains(txt, "New session"))
	// A live agent's own session (the Room host's wake-up session, locked)
	// is not offered to a newcomer.
	j.note("picker offers a live agent's locked session=%v", strings.Contains(txt, "【Room】"))
	j.key("Escape")
	j.pause(900 * time.Millisecond)
	j.shot("spawn-picker-closed")
	j.focusComposer()
	if txt = j.text(); j.joined("qa")(txt) {
		j.note("Esc on the picker still spawned the agent")
	}

	// 6f'. Spawn error paths read like the rest of the Room: a duplicate
	//       name and an impossible name are refused in the UI's language,
	//       nothing spawns.
	j.focusComposer()
	j.command("/agent spawn ux-worker --new")
	// The roster pre-check answers first ("agent ux-worker already exists");
	// the spawnFailure wording needs a race the fleet loses.
	j.expect("a duplicate name refused", 30*time.Second, func(s string) bool {
		return j.hasf("agent %s already exists", "ux-worker")(s) || j.hasf("%s already exists (/agent list for the roster, or another name)", "ux-worker")(s)
	})
	j.focusComposer()
	j.command(`/agent spawn "bad name!" --new`)
	j.expect("an impossible name refused", 30*time.Second, j.hasf("Name %q will not do: 1-32 characters, letters, digits, _ and -", "bad name!"))
	j.shot("spawn-errors")
	j.focusComposer()

	// 6f'''. A session somebody else holds is never opened by a newcomer:
	//         --session at a held session (whatever the store holds a lock
	//         for) starts a fresh one, and the Room says why (owner question
	//         2026-12-29: the same session in two Rooms).
	if held := oldestHeldSession(home); held != "" {
		j.focusComposer()
		j.command("/agent spawn hijack --session " + held)
		j.expect("the held session refused with a reason", 60*time.Second, j.hasf("%s wanted to load session %s, which another instance holds (PID %d); started a fresh one (%s) instead", "hijack", nil))
		j.expect("the newcomer joined on a fresh session", 180*time.Second, j.joined("hijack"))
		txt = j.shot("held-session-refused")
		j.note("hijack started a fresh session instead of %s", held)
		j.focusComposer()
		j.command("/agent close hijack")
		j.pause(3000 * time.Millisecond)
		j.focusComposer()
	} else {
		j.note("no held session in the store; the held-session step was skipped")
	}

	// 6f''. An agent that cannot work: spawn with a model nobody has. The
	//        human must see why without opening a panel.
	j.focusComposer()
	j.command("/agent spawn broken --new --model no-such-model-xyz")
	j.pause(5000 * time.Millisecond)
	txt = j.shot("broken-spawn")
	brokenJoined := j.joined("broken")(txt)
	j.note("spawn with an unknown model: joined=%v refused=%v", brokenJoined, strings.Contains(txt, j.tr("Could not create: ")))
	if brokenJoined {
		j.focusComposer()
		j.command("@broken please reply in one short line")
		j.pause(30000 * time.Millisecond)
		txt = j.shot("broken-after-mention")
		for _, l := range j.rows() {
			if strings.Contains(l, "broken") {
				j.note("broken row: %s", strings.TrimSpace(l))
			}
		}
		j.focusComposer()
		j.command("/agent close broken")
		j.pause(3000 * time.Millisecond)
	}

	// 6f''''. Add agents by picking old sessions: the dialog lists the
	//         directories on the left and the sessions of the highlighted
	//         one on the right; two clicks join two agents with one card
	//         (owner request 2026-12-29: pick old sessions from another
	//         directory inside the add-agent dialog, no command to type).
	seedJourneySessions(t, home, ws, "Journey old session one", "Journey old session two")
	// Alt+N on the Room opens it too (the + on the AGENTS title row is
	// the mouse way); Escape closes without adding.
	j.key("M-n")
	if _, ok := j.expect("Alt+N opens the add-agents dialog", 15*time.Second, func(s string) bool {
		return strings.Contains(s, j.tr("Add agents · pick sessions"))
	}); !ok {
		j.note("Alt+N did not open the picker (the + and /agent add remain)")
	}
	j.key("Escape")
	j.pause(1500 * time.Millisecond)
	j.focusComposer()
	j.command("/agent add")
	j.expect("the add-agents dialog", 30*time.Second, func(s string) bool {
		return strings.Contains(s, j.tr("Add agents · pick sessions")) && strings.Contains(s, j.tr("+ Browse a directory…")) &&
			strings.Contains(slex(s), slex("Journey old session two"))
	})
	// The pinned "New session" row (an agent that starts fresh in the
	// workspace, named after the directory) and the two old sessions.
	j.key("Enter")
	j.expect("the new-session row checked", 15*time.Second, j.hasf("%d selected · tab pane · enter pick · ctrl+enter add · esc close", 1))
	j.key("Down")
	j.pause(400 * time.Millisecond)
	j.key("Enter")
	j.key("Down")
	j.pause(400 * time.Millisecond)
	j.key("Enter")
	j.expect("three picked", 15*time.Second, j.hasf("%d selected · tab pane · enter pick · ctrl+enter add · esc close", 3))
	j.shot("add-agents-dialog")
	j.key("Tab") // the Add 3 button
	j.pause(400 * time.Millisecond)
	j.key("Enter")
	j.expect("the batch card", 240*time.Second, j.hasf("Added %d agents: %s", 3, "ws journey-old-session-two journey-old-session-one"))
	txt = j.shot("add-agents-joined")
	j.note("add agents: new=%v two=%v one=%v", strings.Contains(txt, "ws "), strings.Contains(txt, "journey-old-session-two"), strings.Contains(txt, "journey-old-session-one"))
	for _, name := range []string{"ws", "journey-old-session-two", "journey-old-session-one"} {
		j.focusComposer()
		j.command("/agent close " + name)
	}
	j.pause(3000 * time.Millisecond)
	j.focusComposer()

	// 7. /room close lands on the home panel (skipped on the restart run:
	//    the human quits with the Room on and expects it back).
	restart := os.Getenv("GGCODE_UX_RESTART") == "1" && sess != ""
	if restart {
		// A human redoes a closed agent under the same name before quitting:
		// the respawn must work with the old worktree still on disk, and the
		// restart brings the worktree agent back with the others.
		j.focusComposer()
		j.command(`/agent spawn dev --new --charter "You are dev, a test agent. Reply in one short line."`)
		j.expect("dev respawned", 180*time.Second, func(s string) bool {
			return j.joined("dev")(s) || j.has("dev ")(s) && j.hasf("%s failed: %s", "dev", nil)(s)
		})
		txt = j.shot("respawn")
		j.note("respawn after close: joined=%v error=%v", j.joined("dev")(txt), j.hasf("%s failed: %s", "dev", nil)(txt) || j.hasf("%s already exists (/agent list for the roster, or another name)", "dev")(txt))
		j.focusComposer()
	}
	if !restart {
		j.focusComposer()
		j.command("/room close")
		j.expect("the home panel after /room close", 30*time.Second, j.has("AI CODING CLI TOOL"))
		j.pause(1500 * time.Millisecond)
		j.shot("room-closed")
		// The home composer must have the keyboard right after the switch.
		j.focusComposer()
	}

	// 8. Leave like a human: Ctrl+C twice.
	j.key("C-c")
	j.pause(500 * time.Millisecond)
	j.key("C-c")
	if ptmx != nil {
		select {
		case <-exited:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
		}
	}
	j.pause(1500 * time.Millisecond)
	j.shot("exit")

	// 9. Restart in the same HOME and workspace (GGCODE_UX_RESTART=1, tmux
	//    driver): the saved Room must come back and be the landing screen,
	//    with the composer ready - the human continues where they left off.
	if restart {
		j.restart(sess, bin, ws, home)
	}

	files, _ := filepath.Glob(filepath.Join(out, "*.txt"))
	sort.Strings(files)
	j.note("screens: %d", len(files))
}

// composerLine returns the composer row (the one with the ❯ prompt).
func (j *uxJourney) composerLine() string {
	for _, l := range j.rows() {
		if strings.HasPrefix(strings.TrimSpace(l), "❯") {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

// focusComposer makes sure the composer really takes keys before a command
// is typed into it: the TUI can come up with keyboard focus on nothing (the
// first keystrokes then go to the sidebar filter), so a probe rune must show
// up at the end of the composer line, or Tab moves the focus on.
func (j *uxJourney) focusComposer() {
	if j.probeComposer() {
		return
	}
	// A real attached terminal reports focus-in (CSI I) when the app enables
	// focus tracking; a detached tmux session or a bare pty sends nothing.
	// Try what the real terminal would send before any Tab.
	j.raw("\x1b[I")
	j.pause(400 * time.Millisecond)
	if j.probeComposer() {
		j.note("the composer took keyboard focus after the focus-in report (a real terminal sends it)")
		return
	}
	j.note("composer not focused: Tab cycling (a human's first keystrokes go nowhere)")
	for i := 0; i < 10; i++ {
		j.key("Tab")
		j.pause(400 * time.Millisecond)
		if j.probeComposer() {
			j.note("composer needed %d Tab(s) to take keyboard focus", i+1)
			return
		}
	}
	j.note("composer never took keyboard focus")
}

// probeComposer types a probe rune and erases it when it reached the
// composer line (true then).
func (j *uxJourney) probeComposer() bool {
	j.typeText("q")
	deadline := time.Now().Add(2 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		if line := j.composerLine(); line != "" && strings.HasSuffix(line, "q") {
			ok = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if ok {
		j.key("BSpace")
		j.pause(300 * time.Millisecond)
	} else {
		// The probe went somewhere else (the sidebar filter): take it back
		// there too, or the sidebar stays filtered for the rest of the run.
		for _, l := range j.rows() {
			if t := strings.TrimSpace(l); t != "" && uxProbeRow.MatchString(t) && !strings.Contains(t, "❯") {
				j.note("probe q landed on: %s", t)
				break
			}
		}
		j.key("BSpace")
		j.pause(150 * time.Millisecond)
	}
	return ok
}

// raw sends raw bytes to the terminal (pty driver) or literal text through
// tmux.
func (j *uxJourney) raw(s string) {
	if j.tmux != "" {
		_ = exec.Command("tmux", "send-keys", "-t", j.tmux, "-l", s).Run()
		return
	}
	_, _ = j.ptmx.WriteString(s)
}

// uxExtractURL joins a URL the dialog wrapped over two rows (the token is a
// second row of hex) and returns it whole; borders are stripped.
func uxExtractURL(text string) string {
	rows := strings.Split(text, "\n")
	for i, l := range rows {
		if k := strings.Index(l, "http://127.0.0.1:"); k >= 0 {
			u := uxURLStart.FindString(l[k:])
			if m := uxTokenHead.FindStringSubmatch(u); m != nil && i+1 < len(rows) {
				head := m[1]
				next := strings.TrimLeft(strings.TrimSpace(rows[i+1]), "│ ")
				if tail := uxHexRun.FindString(next); tail != "" && len(head) < 64 {
					u += tail
				}
			}
			return u
		}
	}
	return ""
}

var uxProbeRow = regexp.MustCompile(`(^|\s)q(\s|$)`)

var (
	uxURLStart  = regexp.MustCompile(`^http://127\.0\.0\.1:\d+(?:#token=[0-9a-f]+)?`)
	uxTokenHead = regexp.MustCompile(`^http://127\.0\.0\.1:\d+#token=([0-9a-f]+)$`)
)

var (
	uxHexRow  = regexp.MustCompile(`^[0-9a-f]{8,}$`)
	uxHexRun  = regexp.MustCompile(`^[0-9a-f]{8,}`)
	uxURLDone = regexp.MustCompile(`#token=[0-9a-f]{64}$`)
)

// wsProbe opens the chat WebSocket the way the browser does (token in the
// query, an Origin header) and reports how long the handshake took and
// which first frame arrived - the browser journey depends on this socket.
func (j *uxJourney) wsProbe(rawURL string) {
	host := strings.TrimPrefix(strings.SplitN(rawURL, "#", 2)[0], "http://")
	token := ""
	if k := strings.Index(rawURL, "#token="); k >= 0 {
		token = rawURL[k+len("#token="):]
	}
	wsURL := "ws://" + host + "/api/chat/ws?token=" + token
	header := http.Header{"Origin": []string{"http://" + host}}
	start := time.Now()
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		j.note("WS PROBE: handshake failed after %s: %v", time.Since(start).Round(time.Millisecond), err)
		return
	}
	defer conn.Close()
	j.note("WS PROBE: open in %s", time.Since(start).Round(time.Millisecond))
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, first, err := conn.ReadMessage()
	if err != nil {
		j.note("WS PROBE: no first frame: %v", err)
		return
	}
	j.note("WS PROBE: first frame (%d bytes): %s", len(first), strings.ReplaceAll(string(first[:min(160, len(first))]), "\n", " "))
}

// runWebJourney runs TestUXJourneyWebUI against this process (same out dir).
func (j *uxJourney) runWebJourney() {
	start := time.Now()
	cmd := exec.Command("go", "test", "-tags", "goolm", "./cmd/ggcode", "-run", "^TestUXJourneyWebUI$", "-count=1", "-v", "-timeout", "6m")
	// The test binary runs with the package dir as cwd: go to the module root.
	if root, err := filepath.Abs(filepath.Join("..", "..")); err == nil {
		cmd.Dir = root
	}
	cmd.Env = append(os.Environ(), "GGCODE_UX=1", "GGCODE_UX_OUT="+j.out)
	out, err := cmd.CombinedOutput()
	status := "ok"
	if err != nil {
		status = "FAILED: " + err.Error()
	}
	j.note("WEB JOURNEY %s in %s", status, time.Since(start).Round(time.Second))
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "--- ") || strings.Contains(l, "ux_webui") || strings.HasPrefix(l, "=== RUN") || strings.HasPrefix(l, "--- ") {
			j.note("  web| %s", l)
		}
	}
}

// restart relaunches the binary in a fresh tmux session (same HOME and
// workspace) and walks the first screen a returning human sees.
func (j *uxJourney) restart(sess, bin, ws, home string) {
	_ = exec.Command("tmux", "kill-session", "-t", sess).Run()
	time.Sleep(1200 * time.Millisecond)
	sess2 := sess + "-restart"
	env := []string{"env", "HOME=" + home, "TERM=xterm-256color"}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "HOME=") && !strings.HasPrefix(e, "TERM=") && !strings.HasPrefix(e, "TMUX=") {
			env = append(env, e)
		}
	}
	args := append([]string{"new-session", "-d", "-s", sess2, "-x", fmt.Sprint(roomE2ECols), "-y", fmt.Sprint(roomE2ERows), "-c", ws}, append(env, bin)...)
	if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
		j.note("restart: tmux cannot start the TUI: %v %s", err, out)
		return
	}
	defer exec.Command("tmux", "kill-session", "-t", sess2).Run()
	j.tmux = sess2
	j.note("RESTART: relaunched in the same HOME/workspace")
	j.expect("the composer after restart", 90*time.Second, func(s string) bool {
		return strings.Contains(s, "❯")
	})
	j.pause(4000 * time.Millisecond)
	txt := j.shot("restart")
	j.note("restart lands on the Room: %v (agents restored: ux-worker=%v dev=%v)", strings.Contains(txt, j.tr("Tab agent · enter open · Alt+B board")), strings.Contains(txt, "ux-worker"), strings.Contains(txt, " dev"))
	// The returning human posts into the restored Room right away.
	j.focusComposer()
	j.command("/agent list")
	j.expect("the roster after restart", 30*time.Second, j.has("ux-worker"))
	j.shot("restart-roster")
	j.focusComposer()
	_ = exec.Command("tmux", "send-keys", "-t", sess2, "C-c").Run()
	time.Sleep(500 * time.Millisecond)
	_ = exec.Command("tmux", "send-keys", "-t", sess2, "C-c").Run()
}

// oldestHeldSession is the id of the oldest locked session in the journey
// HOME's store - the home panel's own (the store fills with the seats'
// sessions later).
func oldestHeldSession(home string) string {
	locks, _ := filepath.Glob(filepath.Join(home, ".ggcode", "sessions", "*.lock"))
	oldest, id := time.Time{}, ""
	for _, l := range locks {
		if st, err := os.Stat(l); err == nil && (oldest.IsZero() || st.ModTime().Before(oldest)) {
			oldest, id = st.ModTime(), strings.TrimSuffix(filepath.Base(l), ".lock")
		}
	}
	return id
}

// TestUXJourneyHasfReadsTheCatalog pins the journey's language-neutral
// checks (i18n 2026-12-29): a notice matches in zh and in en, and a notice
// the stream wrapped between two words matches too.
// seedJourneySessions writes sessions into the journey HOME's store so the
// add-agents dialog has old sessions to pick (the real binary lists them
// from disk).
func seedJourneySessions(t *testing.T, home, ws string, titles ...string) {
	t.Helper()
	dir := filepath.Join(home, ".ggcode", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("sessions dir: %v", err)
	}
	store, err := session.NewJSONLStore(dir)
	if err != nil {
		t.Fatalf("session store: %v", err)
	}
	for _, title := range titles {
		s := session.NewSession("zai", "https://example.invalid", "glm-5.3")
		s.Workspace = ws
		s.Title = title
		if err := store.Save(s); err != nil {
			t.Fatalf("save session: %v", err)
		}
		msg := provider.Message{Role: "user", Content: []provider.ContentBlock{{Type: "text", Text: title}}}
		if err := store.AppendMessageToDisk(s, msg); err != nil {
			t.Fatalf("append session message: %v", err)
		}
	}
}

// slex squeezes the blanks a wide-glyph terminal echoes between letters,
// for checks that must survive both spacings.
func slex(s string) string { return strings.ReplaceAll(s, " ", "") }

func TestUXJourneyHasfReadsTheCatalog(t *testing.T) {
	j := &uxJourney{}
	t.Setenv("GGCODE_UX_LANG", "")
	if !j.joined("qa")("system  qa 加入：/host/ws/.ggcode/worktrees/qa · default model") {
		t.Fatal("zh join notice must match")
	}
	t.Setenv("GGCODE_UX_LANG", "en")
	if !j.joined("qa")("system  qa joined: /host/ws/.ggcode/worktrees/qa · default model") {
		t.Fatal("en join notice must match")
	}
	if j.joined("qa")("system  qa 加入：/host/ws · default model") {
		t.Fatal("the zh notice must not match an en run")
	}
	held := j.hasf("%s wanted to load session %s, which another instance holds (PID %d); started a fresh one (%s) instead", "hijack", nil)
	if !held("system  hijack wanted to load session d3665e27, which another instance holds (PID 38)\n           ; started a fresh one (9b1c0f2a) instead") {
		t.Fatal("a notice wrapped in the stream must match")
	}
	if !j.hasf("agent %s already exists", "ux-worker")("agent ux-worker already exists") {
		t.Fatal("the roster pre-check wording must match")
	}
	if j.hasf("agent %s already exists", "ux-worker")("agent dev already exists") {
		t.Fatal("another name must not match")
	}
	if j.tr("Room mode is not on") != "Room mode is not on" {
		t.Fatalf("tr = %q", j.tr("Room mode is not on"))
	}
}
