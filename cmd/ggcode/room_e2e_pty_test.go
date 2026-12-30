package main

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty/v2"
)

// Opt-in end-to-end run of the mobile Room over a real share: the real TUI
// binary on a pty issues the share on a real relay, and a real phone (the
// Flutter app on a simulator) joins through the link this test prints.
//
//	(cd ggcode-relay && PORT=8080 go run .) &
//	GGCODE_E2E_ROOM=1 GGCODE_SHARE_RELAY_URL=ws://127.0.0.1:8080 \
//	go test -tags goolm ./cmd/ggcode -run TestRoomShareE2E -v -timeout 30m
//
// The relay is the real one (ggcode-relay/run-local.sh). The TUI runs with a
// copy of $GGCODE_E2E_HOME/.ggcode (default: the real user's) so the agents
// can answer, in a throwaway git workspace. The test passes once the phone
// has posted GGCODE_E2E_PHONE_MARKER (default "e2e-phone-ping") to the Room
// and the TUI transcript shows it. GGCODE_E2E_URL_OUT, when set, receives the
// share URL so an external driver (an agent on the simulator) can pick it up.

// roomE2EURLCont matches a wrapped continuation row of a connect URL.
var roomE2EURLCont = regexp.MustCompile(`^[A-Za-z0-9_\-&=?.:%/+=]+$`)

// roomE2EDoneURL matches a fully rendered connect URL: it ends with the
// 32-hex room id, so a row-by-row half-rendered URL is never taken.
var roomE2EDoneURL = regexp.MustCompile(`(?:^|&)room_id=[0-9a-f]{32}$`)

// roomE2EPanelText strips a framed panel row: the leading and trailing │
// borders and the padding around them.
func roomE2EPanelText(l string) string {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "│"))
	if i := strings.LastIndex(t, "│"); i >= 0 {
		t = t[:i]
	}
	return strings.TrimSpace(t)
}

// roomE2EExtractURL finds the share's connect URL on the rendered screen. The
// share panel prints it as a ws:// URL wrapped over several rows of its
// frame, so the rows after the one that starts with ws:// are appended while
// they still look like URL bytes.
func roomE2EExtractURL(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		t := roomE2EPanelText(l)
		idx := strings.Index(t, "ws://")
		if idx < 0 || !strings.Contains(t, "auth_ticket") {
			continue
		}
		u := t[idx:]
		for j := i + 1; j < len(lines) && j < i+8; j++ {
			n := roomE2EPanelText(lines[j])
			if n == "" || !roomE2EURLCont.MatchString(n) {
				break
			}
			u += n
		}
		return u
	}
	return ""
}

type roomE2EScreen struct {
	mu  sync.Mutex
	buf []byte
}

func (s *roomE2EScreen) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, b...)
	return len(b), nil
}

func (s *roomE2EScreen) raw() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.buf...)
}

// rows renders the byte stream into a rows x cols character grid, the way the
// terminal would show it, so the test reads the screen instead of the
// escape-stream.
func (s *roomE2EScreen) rows(cols, rows int) []string { return roomE2ERender(s.raw(), cols, rows) }

func (s *roomE2EScreen) text(cols, rows int) string { return strings.Join(s.rows(cols, rows), "\n") }

func roomE2ERender(raw []byte, cols, rows int) []string {
	grid := make([][]rune, rows)
	for i := range grid {
		grid[i] = make([]rune, cols)
		for j := range grid[i] {
			grid[i][j] = ' '
		}
	}
	s := string(raw)
	r, c := 0, 0
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			if i+1 < len(s) && s[i+1] == '[' {
				j := i + 2
				for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
					j++
				}
				if j >= len(s) {
					break
				}
				params := s[i+2 : j]
				switch s[j] {
				case 'H', 'f':
					p := strings.Split(params, ";")
					if len(p) == 2 {
						rr, _ := strconv.Atoi(p[0])
						cc, _ := strconv.Atoi(p[1])
						if rr > 0 {
							r = rr - 1
						}
						if cc > 0 {
							c = cc - 1
						}
					}
				case 'A':
					r -= roomE2ENum(params, 1)
				case 'B':
					r += roomE2ENum(params, 1)
				case 'C':
					c += roomE2ENum(params, 1)
				case 'D':
					c -= roomE2ENum(params, 1)
				case 'J', 'K':
				}
				i = j + 1
				continue
			}
			// Two-byte escapes: charset selection (ESC ( B), keypad modes
			// (ESC = / ESC >) and the like print nothing.
			n := 2
			if i+1 < len(s) && strings.ContainsRune("()#%", rune(s[i+1])) {
				n = 3
			}
			i += n
			continue
		}
		rr, size := roomE2EDecode(s[i:])
		switch {
		case rr == '\n':
			r++
			c = 0
		case rr == '\r':
			c = 0
		case rr >= 0x20 && r >= 0 && r < rows && c >= 0 && c < cols:
			grid[r][c] = rr
			c++
		}
		i += size
	}
	out := make([]string, rows)
	for y := range grid {
		out[y] = strings.TrimRight(strings.TrimLeft(string(grid[y]), "\x00"), " ")
	}
	return out
}

func roomE2ENum(p string, def int) int {
	if p == "" {
		return def
	}
	n, err := strconv.Atoi(p)
	if err != nil || n == 0 {
		return def
	}
	return n
}

func roomE2EDecode(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 1
}

func roomE2ENonEmpty(rows []string) []string {
	var out []string
	for _, r := range rows {
		if t := strings.TrimSpace(r); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func roomE2ETail(rows []string, n int) string {
	ne := roomE2ENonEmpty(rows)
	if len(ne) > n {
		ne = ne[len(ne)-n:]
	}
	return strings.Join(ne, "\n")
}

const (
	roomE2ECols = 200
	roomE2ERows = 60
)

// waitFor polls the rendered screen until cond holds.
func roomE2EWaitFor(t *testing.T, sc *roomE2EScreen, what string, timeout time.Duration, cond func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if txt := sc.text(roomE2ECols, roomE2ERows); cond(txt) {
			return txt
		}
		time.Sleep(150 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; screen tail:\n%s", what, roomE2ETail(sc.rows(roomE2ECols, roomE2ERows), 40))
	return ""
}

// roomE2EType types like a person: one rune at a time, so the composer never
// sees a burst it could mistake for a paste.
func roomE2EType(ptmx *os.File, s string) {
	for _, r := range s {
		_, _ = ptmx.WriteString(string(r))
		time.Sleep(12 * time.Millisecond)
	}
}

// roomE2EComposerLine returns the composer row (the one with the ❯ prompt).
func roomE2EComposerLine(sc *roomE2EScreen) string {
	for _, l := range sc.rows(roomE2ECols, roomE2ERows) {
		if strings.Contains(l, "❯") {
			return l
		}
	}
	return ""
}

// roomE2EFocusComposer makes sure the composer really takes keys before the
// test types commands into it. On a pty the TUI can come up with keyboard
// focus set to nothing (startup layers restore focus before the composer is
// attached), and a focused-but-deaf composer would silently swallow every
// command; Tab cycles the focusables until a probe rune shows up in the
// composer, which is then erased again.
func roomE2EFocusComposer(t *testing.T, ptmx *os.File, sc *roomE2EScreen) {
	t.Helper()
	for i := 0; i < 10; i++ {
		_, _ = ptmx.WriteString("q")
		deadline := time.Now().Add(2 * time.Second)
		ok := false
		for time.Now().Before(deadline) {
			// A focused composer takes the rune: its placeholder is gone.
			if line := roomE2EComposerLine(sc); line != "" && !strings.Contains(line, "Message or /command") {
				ok = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if ok {
			_, _ = ptmx.WriteString("\x7f")
			time.Sleep(300 * time.Millisecond)
			if i > 0 {
				t.Logf("composer needed %d Tab(s) to take keyboard focus", i)
			}
			return
		}
		_, _ = ptmx.WriteString("\t")
		time.Sleep(400 * time.Millisecond)
	}
	t.Fatalf("composer never took keyboard focus; screen tail:\n%s", roomE2ETail(sc.rows(roomE2ECols, roomE2ERows), 30))
}

// roomE2ECommand types a slash command into the composer, submits it and
// waits until the composer has cleared - proof that the TUI accepted it
// rather than the text merely sitting in the input.
func roomE2ECommand(t *testing.T, ptmx *os.File, sc *roomE2EScreen, cmd string) {
	t.Helper()
	roomE2EType(ptmx, cmd)
	time.Sleep(300 * time.Millisecond)
	_, _ = ptmx.WriteString("\r")
	roomE2EWaitFor(t, sc, "the composer to accept "+strings.Fields(cmd)[0], 15*time.Second, func(s string) bool {
		line := roomE2EComposerLine(sc)
		// A panel the command opened (the share QR) hides the composer: that
		// counts as accepted too.
		return line == "" || strings.Contains(line, "Message or /command") || !strings.Contains(line, strings.Fields(cmd)[0])
	})
}

func roomE2ERun(t *testing.T, dir string, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

func TestRoomShareE2E(t *testing.T) {
	if os.Getenv("GGCODE_E2E_ROOM") != "1" {
		t.Skip("opt-in: set GGCODE_E2E_ROOM=1 (needs a local relay and a configured provider)")
	}
	relay := os.Getenv("GGCODE_SHARE_RELAY_URL")
	if relay == "" {
		t.Skip("GGCODE_SHARE_RELAY_URL must point at the local relay")
	}
	phoneTimeout := 15 * time.Minute
	if d, err := time.ParseDuration(os.Getenv("GGCODE_E2E_PHONE_TIMEOUT")); err == nil && d > 0 {
		phoneTimeout = d
	}
	marker := os.Getenv("GGCODE_E2E_PHONE_MARKER")
	if marker == "" {
		marker = "e2e-phone-ping"
	}
	srcHome := os.Getenv("GGCODE_E2E_HOME")
	if srcHome == "" {
		// The package's TestMain points HOME at a throwaway dir, so resolve the
		// real user's home instead of trusting $HOME.
		if u, err := user.Current(); err == nil {
			srcHome = u.HomeDir
		}
	}

	// 1. The real binary under test.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	bin := os.Getenv("GGCODE_E2E_BIN")
	if bin == "" {
		bin = filepath.Join(tmp, "ggcode")
		roomE2ERun(t, root, nil, "go", "build", "-tags", "goolm", "-o", bin, "./cmd/ggcode")
	}

	// 2. A throwaway workspace (a git repo, so the Room has a host) and a HOME
	//    that is a copy of the configured one - nothing of the real ~/.ggcode
	//    state (sessions, rosters) is touched.
	ws := filepath.Join(tmp, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"README.md": "# room e2e\n",
		"AGENTS.md": "# AGENTS.md\n\nAnswer briefly.\n",
	} {
		if err := os.WriteFile(filepath.Join(ws, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitEnv := append(os.Environ(), "GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@local", "GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@local")
	roomE2ERun(t, ws, gitEnv, "git", "init", "-q")
	roomE2ERun(t, ws, gitEnv, "git", "add", "README.md", "AGENTS.md")
	roomE2ERun(t, ws, gitEnv, "git", "commit", "-qm", "init")

	home := filepath.Join(tmp, "home")
	if err := os.MkdirAll(filepath.Join(home, ".ggcode"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ggcode.yaml", "keys.env"} {
		src := filepath.Join(srcHome, ".ggcode", name)
		body, err := os.ReadFile(src)
		if err != nil {
			t.Skipf("no %s to copy (set GGCODE_E2E_HOME): %v", src, err)
		}
		if err := os.WriteFile(filepath.Join(home, ".ggcode", name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// 3. The TUI on a pty.
	cmd := exec.Command(bin)
	cmd.Dir = ws
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "HOME=") || strings.HasPrefix(e, "TERM=") {
			continue
		}
		cmd.Env = append(cmd.Env, e)
	}
	cmd.Env = append(cmd.Env, "HOME="+home, "TERM=xterm-256color", "GGCODE_SHARE_RELAY_URL="+relay)
	sc := &roomE2EScreen{}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: roomE2ECols, Rows: roomE2ERows})
	if err != nil {
		t.Skipf("cannot start a pty here: %v", err)
	}
	defer ptmx.Close()
	exited := make(chan error, 1)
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
	roomE2EWaitFor(t, sc, "the composer", 60*time.Second, func(s string) bool {
		return strings.Contains(s, "Message or /command") && strings.Contains(s, filepath.Base(ws))
	})
	roomE2EFocusComposer(t, ptmx, sc)

	// 4. The share link, issued on the local relay. This must happen from the
	//    home composer: once the Room is open its composer routes text to the
	//    focused agent, and a slash command typed there is not a home command.
	roomE2ECommand(t, ptmx, sc, "/share")
	var shareURL string
	roomE2EWaitFor(t, sc, "the share URL", 90*time.Second, func(s string) bool {
		shareURL = roomE2EExtractURL(s)
		// The URL ends with room_id=<32 hex>; anything shorter is still being
		// rendered row by row.
		return roomE2EDoneURL.MatchString(shareURL)
	})
	t.Logf("SHARE_URL=%s", shareURL)
	if out := os.Getenv("GGCODE_E2E_URL_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(shareURL+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	host := strings.TrimPrefix(strings.TrimPrefix(relay, "ws://"), "wss://")
	if !strings.Contains(shareURL, host) && !strings.HasPrefix(shareURL, "ggcode://") {
		t.Fatalf("share URL %q is not on the local relay %q", shareURL, relay)
	}
	// Close the share panel (it owns the keyboard while open) and get the
	// composer back.
	_, _ = ptmx.WriteString("\x1b")
	roomE2EWaitFor(t, sc, "the composer to return", 15*time.Second, func(s string) bool {
		return roomE2EComposerLine(sc) != ""
	})

	// 5. A Room with one agent, sharing the host workspace. The share panel
	//    may hold focus, so make sure the composer takes keys again.
	roomE2EFocusComposer(t, ptmx, sc)
	roomE2ECommand(t, ptmx, sc, `/agent spawn reviewer --workspace . --new --charter "You are reviewer, a test agent. Answer in one short line."`)
	// The roster names the agent somewhere other than the composer line.
	roomE2EWaitFor(t, sc, "reviewer in the Room", 90*time.Second, func(s string) bool {
		for _, l := range sc.rows(roomE2ECols, roomE2ERows) {
			if !strings.Contains(l, "❯") && strings.Contains(l, "reviewer") {
				return true
			}
		}
		return false
	})
	t.Logf("room after spawn:\n%s", roomE2ETail(sc.rows(roomE2ECols, roomE2ERows), 12))

	// 6. The phone joins through the link (driven outside: the Flutter app on
	//    a simulator) and posts the marker into the Room. The TUI transcript
	//    must show it - that is the whole loop: phone -> relay -> host Room.
	txt := roomE2EWaitFor(t, sc, "the phone's post in the Room", phoneTimeout, func(s string) bool {
		return strings.Contains(s, marker)
	})
	t.Logf("phone post visible in the TUI:\n%s", roomE2ETail(strings.Split(txt, "\n"), 30))

	_, _ = ptmx.WriteString("\x03")
	time.Sleep(300 * time.Millisecond)
	_, _ = ptmx.WriteString("\x03")
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
	}
}
