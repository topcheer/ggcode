package main

// The browser half of the UX journey (opt-in: GGCODE_UX=1): a real headless
// Chrome driven over the DevTools protocol against the WebUI of the running
// TUI (the TUI journey holds with GGCODE_UX_HOLD_SECS and leaves the URL in
// GGCODE_UX_OUT/webui.url). The human's steps are typed the way a keyboard
// does (Input.insertText / dispatchKeyEvent), every step's screen is a PNG
// plus the page text, so the reviewer reads what the human saw.
//
//	GGCODE_UX=1 GGCODE_UX_OUT=/tmp/ggcode-ux/runN \
//	go test -tags goolm ./cmd/ggcode -run TestUXJourneyWebUI -v -count=1

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type cdpClient struct {
	t      *testing.T
	conn   *websocket.Conn
	nextID int
	port   string // the DevTools port; a flaky page target is re-attached
}

func chromeBinary() string {
	if p := os.Getenv("GGCODE_UX_CHROME"); p != "" {
		return p
	}
	for _, p := range []string{
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Google Chrome Dev.app/Contents/MacOS/Google Chrome Dev",
		"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		"chromium", "google-chrome",
	} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		if _, err := exec.LookPath(p); err == nil {
			return p
		}
	}
	return ""
}

func launchChrome(t *testing.T) (*exec.Cmd, *cdpClient) {
	t.Helper()
	bin := chromeBinary()
	if bin == "" {
		t.Skip("no Chrome for the browser journey (set GGCODE_UX_CHROME)")
	}
	profile := t.TempDir()
	cmd := exec.Command(bin, "--headless=new", "--remote-debugging-port=0",
		"--user-data-dir="+profile, "--no-first-run", "--no-default-browser-check",
		"--window-size=1440,900", "--hide-scrollbars", "about:blank")
	// Chrome under the package's throwaway HOME never finishes a navigation
	// (the DevTools navigate hangs to its deadline); the real user's HOME
	// makes it behave - the profile dir is still a fresh temp one.
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		cmd.Env = append(os.Environ(), "HOME="+u.HomeDir)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("chrome: %v", err)
	}
	portFile := filepath.Join(profile, "DevToolsActivePort")
	deadline := time.Now().Add(20 * time.Second)
	var port string
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(portFile); err == nil {
			port = strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
			if port != "" {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if port == "" {
		_ = cmd.Process.Kill()
		t.Fatal("chrome never reported its DevTools port")
	}
	var wsURL string
	for time.Now().Before(deadline) {
		out, err := exec.Command("curl", "-s", "http://127.0.0.1:"+port+"/json").Output()
		if err == nil {
			var targets []struct {
				Type  string `json:"type"`
				WSURL string `json:"webSocketDebuggerUrl"`
			}
			if json.Unmarshal(out, &targets) == nil {
				for _, tg := range targets {
					if tg.Type == "page" {
						wsURL = tg.WSURL
					}
				}
			}
		}
		if wsURL != "" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if wsURL == "" {
		_ = cmd.Process.Kill()
		t.Fatal("chrome exposed no page target")
	}

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		_ = cmd.Process.Kill()
		t.Fatalf("devtools websocket: %v", err)
	}
	c := &cdpClient{t: t, conn: conn, port: port}
	return cmd, c
}

// call is synchronous: it writes the request and reads until the reply with
// the same id arrives (events on the way are kept for whoever wants them).
func (c *cdpClient) call(method string, params interface{}) (json.RawMessage, error) {
	c.nextID++
	id := c.nextID
	p, _ := json.Marshal(params)
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := c.conn.WriteJSON(map[string]interface{}{"id": id, "method": method, "params": json.RawMessage(p)}); err != nil {
		return nil, err
	}
	_ = c.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	for {
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Method string `json:"method"`
		}
		if err := c.conn.ReadJSON(&msg); err != nil {
			return nil, fmt.Errorf("%s: %v", method, err)
		}
		if os.Getenv("GGCODE_UX_CDP_DEBUG") == "1" {
			fmt.Fprintf(os.Stderr, "cdp <- id=%d method=%s\n", msg.ID, msg.Method)
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("%s: %s (%d)", method, msg.Error.Message, msg.Error.Code)
		}
		return msg.Result, nil
	}
}

// eval runs a page expression and returns its value as text.
func (c *cdpClient) eval(expr string) (string, error) {
	raw, err := c.call("Runtime.evaluate", map[string]interface{}{
		"expression": expr, "returnByValue": true, "awaitPromise": true,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		Exception *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.Exception != nil {
		return "", fmt.Errorf("page exception: %s", res.Exception.Text)
	}
	var v string
	if len(res.Result.Value) > 0 && res.Result.Value[0] == '"' {
		_ = json.Unmarshal(res.Result.Value, &v)
		return v, nil
	}
	return string(res.Result.Value), nil
}

// redial re-attaches to a page target: the first target a fresh headless
// Chrome lists is sometimes replaced before it answers (the navigate then
// hangs), so a stuck call gets one more target.
func (c *cdpClient) redial() error {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		out, err := exec.Command("curl", "-s", "http://127.0.0.1:"+c.port+"/json").Output()
		if err == nil {
			var targets []struct {
				Type  string `json:"type"`
				WSURL string `json:"webSocketDebuggerUrl"`
			}
			if json.Unmarshal(out, &targets) == nil {
				for _, tg := range targets {
					if tg.Type != "page" {
						continue
					}
					conn, _, err := websocket.DefaultDialer.Dial(tg.WSURL, nil)
					if err != nil {
						continue
					}
					_ = c.conn.Close()
					c.conn = conn
					_, err = c.call("Page.enable", map[string]interface{}{})
					return err
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("no page target to re-attach")
}

func (c *cdpClient) navigate(url string) error {
	if _, err := c.call("Page.navigate", map[string]interface{}{"url": url}); err != nil {
		c.t.Logf("navigate stuck (%v); re-attaching to the page target", err)
		if rerr := c.redial(); rerr != nil {
			return rerr
		}
		if _, err := c.call("Page.navigate", map[string]interface{}{"url": url}); err != nil {
			return err
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		ready, _ := c.eval("document.readyState")
		if ready == "complete" {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("page never completed loading")
}

func (c *cdpClient) shot(path string) {
	raw, err := c.call("Page.captureScreenshot", map[string]interface{}{"format": "png"})
	if err != nil {
		c.t.Logf("screenshot: %v", err)
		return
	}
	var r struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(raw, &r)
	b, _ := base64.StdEncoding.DecodeString(r.Data)
	_ = os.WriteFile(path, b, 0o644)
}

// typeText enters text the way a keyboard does, one character at a time (a
// whole-string insertText behaves like a paste: the composer's slash popup
// then completes the wrong thing).
func (c *cdpClient) typeText(s string) error {
	for _, r := range s {
		if _, err := c.call("Input.dispatchKeyEvent", map[string]interface{}{"type": "char", "text": string(r)}); err != nil {
			return err
		}
		time.Sleep(12 * time.Millisecond)
	}
	return nil
}

// key presses a key: Enter, Tab, Escape, Backspace.
func (c *cdpClient) key(name string) error {
	codes := map[string]struct {
		key, code, text string
		vk              int
	}{
		"Enter":     {"Enter", "Enter", "\r", 13},
		"Tab":       {"Tab", "Tab", "\t", 9},
		"Escape":    {"Escape", "Escape", "", 27},
		"Backspace": {"Backspace", "Backspace", "", 8},
	}
	// "Meta+Enter" is the Mac send chord the composer hints at (⌘⏎ 发送):
	// a plain Enter is a newline there, exactly as for a human.
	modifiers := 0
	if strings.HasPrefix(name, "Meta+") {
		modifiers = 4
		name = strings.TrimPrefix(name, "Meta+")
	}
	k, ok := codes[name]
	if !ok {
		return fmt.Errorf("unknown key %q", name)
	}
	down := map[string]interface{}{"type": "keyDown", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "nativeVirtualKeyCode": k.vk, "modifiers": modifiers}
	if k.text != "" && modifiers == 0 {
		down["text"] = k.text
	}
	if _, err := c.call("Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := c.call("Input.dispatchKeyEvent", map[string]interface{}{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.vk, "nativeVirtualKeyCode": k.vk})
	return err
}

// pageText is the main panel's text.
func (c *cdpClient) pageText() string {
	s, _ := c.eval("(document.querySelector('main') || document.body).innerText")
	return s
}

// focusComposer focuses the first composer textarea of the main panel.
func (c *cdpClient) focusComposer() error {
	r, err := c.eval(`(() => { const t = document.querySelector('main textarea'); if (!t) return 'no textarea'; t.focus(); return 'ok'; })()`)
	if err != nil {
		return err
	}
	if r != "ok" {
		return fmt.Errorf("composer: %s", r)
	}
	return nil
}

func TestUXJourneyWebUI(t *testing.T) {
	if os.Getenv("GGCODE_UX") != "1" {
		t.Skip("opt-in: set GGCODE_UX=1 (needs the TUI journey holding with the WebUI on)")
	}
	out := os.Getenv("GGCODE_UX_OUT")
	if out == "" {
		out = filepath.Join(os.TempDir(), "ggcode-ux", "web-"+time.Now().Format("20060102-150405"))
	}
	_ = os.MkdirAll(out, 0o755)
	urlFile := filepath.Join(out, "webui.url")
	deadline := time.Now().Add(3 * time.Minute)
	var url string
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(urlFile); err == nil && strings.Contains(string(b), "token=") {
			url = strings.TrimSpace(string(b))
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if url == "" {
		t.Fatalf("no %s (run the TUI journey with GGCODE_UX_HOLD_SECS first)", urlFile)
	}
	// The page takes the token from the fragment, as the dialog prints it.
	if !strings.Contains(url, "#token=") {
		url = strings.Replace(url, "?token=", "#token=", 1)
	}
	t.Logf("WEBUI_URL=%s", strings.SplitN(url, "#", 2)[0])
	log, err := os.Create(filepath.Join(out, "web-journey.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd, c := launchChrome(t)
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	note := func(format string, args ...interface{}) { fmt.Fprintf(log, "--- "+format+"\n", args...) }
	step := 0
	shot := func(name string) string {
		step++
		txt := c.pageText()
		fmt.Fprintf(log, "\n===== WEB %02d %s =====\n%s\n", step, name, txt)
		c.shot(filepath.Join(out, fmt.Sprintf("web-%02d-%s.png", step, name)))
		return txt
	}

	if _, err := c.call("Page.enable", map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	waitText := func(what string, d time.Duration, cond func(string) bool) string {
		deadline := time.Now().Add(d)
		for time.Now().Before(deadline) {
			if txt := c.pageText(); cond(txt) {
				return txt
			}
			time.Sleep(250 * time.Millisecond)
		}
		note("TIMEOUT waiting for %s", what)
		return c.pageText()
	}

	if _, err := c.call("Page.enable", map[string]interface{}{}); err != nil {
		t.Fatal(err)
	}
	// 1. Open the link the way the human got it from the /webui dialog.
	if err := c.navigate(url); err != nil {
		t.Fatal(err)
	}
	waitText("the connected WebUI", 30*time.Second, func(s string) bool {
		return !strings.Contains(s, "连接断开") && !strings.Contains(s, "连接中") && !strings.Contains(s, "未连接")
	})
	time.Sleep(800 * time.Millisecond)
	txt := shot("landing")
	note("landing view: Room console=%v home panel=%v", strings.Contains(txt, "关闭 Room 模式"), strings.Contains(txt, "有什么可以帮你的") || strings.Contains(txt, "Catch up") && !strings.Contains(txt, "关闭 Room 模式"))

	// Page errors, for the log (a hook installed now catches what follows).
	_, _ = c.eval(`(() => { window.__errors = window.__errors || []; if (!window.__errHook) { window.__errHook = true; window.addEventListener('error', e => window.__errors.push(String(e.message))); window.addEventListener('unhandledrejection', e => window.__errors.push('rejection: ' + String(e.reason))); } return 'ok'; })()`)

	// 2. A slash command typed in the Room composer.
	if err := c.focusComposer(); err != nil {
		t.Fatal(err)
	}
	_ = c.typeText("/agent list")
	note("composer before Enter: %s", c.state())
	_ = c.key("Meta+Enter")
	note("composer after Enter: %s", c.state())
	waitText("the agent list reply", 20*time.Second, func(s string) bool {
		return strings.Contains(s, "- ux-worker") || strings.Contains(s, "- room")
	})
	time.Sleep(600 * time.Millisecond)
	shot("agent-list")

	// 4. A human post from the browser: the TUI Room must show it.
	if err := c.focusComposer(); err != nil {
		t.Fatal(err)
	}
	_ = c.typeText("hello from the browser")
	_ = c.key("Meta+Enter")
	time.Sleep(2000 * time.Millisecond)
	txt = shot("posted")
	note("post visible in the browser Room: %v", strings.Contains(txt, "hello from the browser"))

	// 5. An unknown command: a visible error, never a silent LLM trip.
	if err := c.focusComposer(); err != nil {
		t.Fatal(err)
	}
	_ = c.typeText("/definitely-not-a-command")
	_ = c.key("Meta+Enter")
	time.Sleep(2500 * time.Millisecond)
	txt = shot("unknown-command")
	note("unknown command answered visibly: %v", strings.Contains(txt, "nknown"))

	// 6. The home agent's panel (its "打开 home 的面板" button): a fleet
	//    command typed there is dispatched by the host too, never sent to the
	//    agent - the answer shows in the panel as a system line, and the TUI
	//    follows the browser's focus onto that panel.
	if err := c.clickButton("打开 home 的面板"); err != nil {
		note("home panel button: %v", err)
	} else {
		for i := 0; i < 6; i++ {
			time.Sleep(250 * time.Millisecond)
			txt = c.pageText()
			note("after the panel click +%dms: panel=%v room=%v", (i+1)*250, strings.Contains(txt, "← Room"), strings.Contains(txt, "发给 Room"))
		}
		time.Sleep(600 * time.Millisecond)
		if err := c.focusComposer(); err != nil {
			t.Fatal(err)
		}
		_ = c.typeText("/agent list")
		_ = c.key("Meta+Enter")
		time.Sleep(3000 * time.Millisecond)
		txt = shot("home-panel-command")
		note("home panel shows the list: %v", strings.Contains(txt, "- room") || strings.Contains(txt, "- ux-worker"))
	}

	// 7. A process command the home shell runs (/webui): the host dispatches
	//    it; the TUI opens the dialog on its home panel and the WebUI follows
	//    the TUI's focus there - so this is the last step.
	if err := c.focusComposer(); err != nil {
		t.Fatal(err)
	}
	_ = c.typeText("/webui")
	_ = c.key("Meta+Enter")
	time.Sleep(2500 * time.Millisecond)
	shot("webui-command")
	note("screens: %d", step)
}

// clickButton clicks the first button whose title contains want.
func (c *cdpClient) clickButton(want string) error {
	r, err := c.eval(`(() => { const b = Array.from(document.querySelectorAll('button')).find(b => (b.title || '').includes(` + strconv.Quote(want) + `)); if (!b) return 'no button'; b.click(); return 'ok'; })()`)
	if err != nil {
		return err
	}
	if r != "ok" {
		return fmt.Errorf("%s: %s", want, r)
	}
	return nil
}

// state is what a human sees around the composer: its text, the focused
// element and the page errors so far.
func (c *cdpClient) state() string {
	r, _ := c.eval(`(() => { const t = document.querySelector('main textarea'); return JSON.stringify({ value: t ? t.value : null, active: document.activeElement ? document.activeElement.tagName + (document.activeElement.className || '') : null, conn: (document.body.innerText.match(/连接[^\\n]{0,12}/) || [''])[0], errors: window.__errors || [] }); })()`)
	return r
}
