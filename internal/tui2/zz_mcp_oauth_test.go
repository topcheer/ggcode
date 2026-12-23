package tui2

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// mcpOAuthFake is the host side of the /mcp OAuth contract: the server list,
// a scripted login, reset / delete recorders and the stored-token health.
type mcpOAuthFake struct {
	mu       sync.Mutex
	infos    []MCPInfo
	provider int
	logins   []string
	resets   []string
	deletes  []string
	urls     []string
	health   map[string]MCPOAuthHealth
	openErr  error
	deleteOK bool
	// login is the scripted OnMCPOAuthLogin body; it is fixed before the
	// panel opens so reading it from the login goroutine is race-free.
	login      func(ctx context.Context, name string, prompt func(MCPOAuthPrompt)) error
	release    chan struct{}
	cancelled  chan struct{}
	cancelOnce sync.Once
}

func newMCPOAuthFake(infos ...MCPInfo) *mcpOAuthFake {
	return &mcpOAuthFake{
		infos:     append([]MCPInfo(nil), infos...),
		health:    map[string]MCPOAuthHealth{},
		deleteOK:  true,
		release:   make(chan struct{}),
		cancelled: make(chan struct{}),
	}
}

func (fk *mcpOAuthFake) snapshot() []MCPInfo {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	return append([]MCPInfo(nil), fk.infos...)
}

func (fk *mcpOAuthFake) loginList() []string {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	return append([]string(nil), fk.logins...)
}

func (fk *mcpOAuthFake) resetList() []string {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	return append([]string(nil), fk.resets...)
}

func (fk *mcpOAuthFake) deleteList() []string {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	return append([]string(nil), fk.deletes...)
}

func (fk *mcpOAuthFake) providerCount() int {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	return fk.provider
}

// connect flips a server to connected (what the host's Retry achieves).
func (fk *mcpOAuthFake) connect(name string) {
	fk.mu.Lock()
	defer fk.mu.Unlock()
	for i := range fk.infos {
		if fk.infos[i].Name == name {
			fk.infos[i].Connected = true
			fk.infos[i].OAuthRequired = false
			fk.infos[i].Pending = false
		}
	}
}

func (fk *mcpOAuthFake) signalCancelled() {
	fk.cancelOnce.Do(func() { close(fk.cancelled) })
}

// deviceLogin reports the device-code prompt, then waits for the test to
// release it (success + reconnect) or for the panel to cancel the ctx. The
// release channel is captured when the script is built so the login goroutine
// never reads the fake's fields unlocked.
func (fk *mcpOAuthFake) deviceLogin(prompt MCPOAuthPrompt) func(context.Context, string, func(MCPOAuthPrompt)) error {
	release := fk.release
	return func(ctx context.Context, name string, report func(MCPOAuthPrompt)) error {
		report(prompt)
		select {
		case <-release:
			fk.connect(name)
			return nil
		case <-ctx.Done():
			fk.signalCancelled()
			return ctx.Err()
		}
	}
}

func mcpOAuthInfos() []MCPInfo {
	return []MCPInfo{
		{Name: "fake-oauth", Transport: "http", Status: "connecting", Pending: true, OAuthRequired: true},
		{Name: "stdio-ok", Transport: "stdio", Connected: true, ToolNames: []string{"echo"}},
	}
}

// mcpOAuthShell opens /mcp over the fake host with the list focused so the
// single-key actions fire (typing into the filter must not trigger them).
func mcpOAuthShell(t *testing.T, language string, fk *mcpOAuthFake) (*Shell, tcell.SimulationScreen, *opentui.App) {
	t.Helper()
	sim := newSim(t, 120, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-oauth", Backend: &fakeBackend{}, Language: language,
		MCPProvider: func() []MCPInfo {
			fk.mu.Lock()
			fk.provider++
			fk.mu.Unlock()
			return fk.snapshot()
		},
		OnMCPAction: func(action, name string) error { return nil },
		OnMCPOAuthLogin: func(ctx context.Context, name string, prompt func(MCPOAuthPrompt)) error {
			fk.mu.Lock()
			login := fk.login
			fk.logins = append(fk.logins, name)
			fk.mu.Unlock()
			if login == nil {
				return nil
			}
			return login(ctx, name, prompt)
		},
		OnMCPOAuthReset: func(name string) error {
			fk.mu.Lock()
			defer fk.mu.Unlock()
			fk.resets = append(fk.resets, name)
			return nil
		},
		OnMCPDelete: func(name string) error {
			fk.mu.Lock()
			defer fk.mu.Unlock()
			fk.deletes = append(fk.deletes, name)
			if !fk.deleteOK {
				return errors.New("config locked")
			}
			kept := fk.infos[:0]
			for _, info := range fk.infos {
				if info.Name != name {
					kept = append(kept, info)
				}
			}
			fk.infos = kept
			return nil
		},
		MCPOAuthProvider: func(name string) MCPOAuthHealth {
			fk.mu.Lock()
			defer fk.mu.Unlock()
			return fk.health[name]
		},
		OnOpenURL: func(url string) error {
			fk.mu.Lock()
			defer fk.mu.Unlock()
			fk.urls = append(fk.urls, url)
			return fk.openErr
		},
		MCPConfigProvider: func() []MCPServerConfigInfo {
			return []MCPServerConfigInfo{{Name: "fake-oauth", Type: "http", URL: "https://mcp.test/mcp"}, {Name: "stdio-ok", Type: "stdio", Command: "echo"}}
		},
		OnMCPSave: func(MCPServerConfigInfo) error { return nil },
	})
	startRun(t, app)
	// The session name is language neutral; the composer placeholder is not.
	waitText(t, app, sim, "mcp-oauth")
	typeAndEnter(sim, "/mcp")
	waitForUI(t, app, "mcp panel listed", func() bool {
		return sh.mcpPanel != nil && sh.mcpPanel.sel != nil && len(sh.mcpPanel.sel.Items) == len(fk.snapshot())
	})
	uiEval(t, app, func() bool { app.Focus(sh.mcpPanel.sel.Node); return true })
	return sh, sim, app
}

// mcpOAuthDetailUI is the Markdown detail pane of the selected row. Call on
// the UI goroutine (waitForUI conditions); mcpOAuthDetail hops there for the
// test goroutine. Nesting uiEval inside a UI callback would deadlock on the
// app's unbuffered Post channel.
func mcpOAuthDetailUI(sh *Shell) string {
	return sh.mcpPanel.cfg.DetailMarkdown(sh.mcpPanel, sh.mcpPanel.sel.SelectedIndex())
}

func mcpOAuthDetail(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string { return mcpOAuthDetailUI(sh) })
}

func mcpOAuthFlowStateUI(sh *Shell, name string) string {
	if fl := sh.mcpOAuth[name]; fl != nil {
		return fl.state
	}
	return ""
}

func mcpOAuthFlowState(t *testing.T, app *opentui.App, sh *Shell, name string) string {
	t.Helper()
	return uiEval(t, app, func() string { return mcpOAuthFlowStateUI(sh, name) })
}

func mcpOAuthClipboard(t *testing.T, app *opentui.App, sim tcell.SimulationScreen) string {
	t.Helper()
	return uiEval(t, app, func() string { return string(sim.GetClipboardData()) })
}

// mcpOAuthSelectedID is the selected row's id (call on the UI goroutine).
func mcpOAuthSelectedID(sh *Shell) string {
	item, ok := sh.mcpPanel.selected()
	if !ok {
		return ""
	}
	return item.ID
}

func mcpOAuthToasts(sh *Shell) string {
	var msgs []string
	for _, rec := range sh.toastHistorySnapshot() {
		msgs = append(msgs, rec.Message)
	}
	return strings.Join(msgs, "\n")
}

func mcpOAuthHint(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string { return sh.mcpPanel.hint.Value })
}

func mcpOAuthButtonLabels(t *testing.T, app *opentui.App, sh *Shell) string {
	t.Helper()
	return uiEval(t, app, func() string {
		var labels []string
		for _, b := range sh.mcpPanel.buttons {
			labels = append(labels, b.Label)
		}
		return strings.Join(labels, "|")
	})
}

func mcpOAuthPress(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, sh *Shell, r rune) {
	t.Helper()
	sim.InjectKey(tcell.KeyRune, r, 0)
	// Let the key dispatch and whatever it posted land before the caller
	// asserts; waitForUI polls on the UI goroutine so this also orders the
	// test's reads after the handler.
	waitForUI(t, app, "key dispatched", func() bool { return sh != nil })
}

// The banner for a row the host says needs authentication names the server and
// the key to press; a merely connecting (Pending) row gets none.
func TestMCPOAuthBannerForAuthRequiredRow(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	sh, sim, app := mcpOAuthShell(t, "", fk)
	md := mcpOAuthDetail(t, app, sh)
	for _, want := range []string{"MCP Device Authorization", "MCP server fake-oauth requires authentication", "Press `l` to log in", "no token"} {
		if !strings.Contains(md, want) {
			t.Fatalf("banner missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "authenticated successfully") {
		t.Fatalf("banner claims a login that never ran:\n%s", md)
	}
	// The hint and the footer carry the keys.
	if hint := mcpOAuthHint(t, app, sh); !strings.Contains(hint, "l log in") || !strings.Contains(hint, "x uninstall") {
		t.Fatalf("hint %q lacks the OAuth keys", hint)
	}
	if labels := mcpOAuthButtonLabels(t, app, sh); !strings.Contains(labels, "Log in") || !strings.Contains(labels, "Reset auth") || !strings.Contains(labels, "Uninstall") {
		t.Fatalf("footer %q lacks the OAuth actions", labels)
	}
	// A connected server without a token shows no banner and no health.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "second row selected", func() bool { return mcpOAuthSelectedID(sh) == "stdio-ok" })
	if md := mcpOAuthDetail(t, app, sh); strings.Contains(md, "MCP Device Authorization") || strings.Contains(md, "**auth:**") {
		t.Fatalf("connected stdio row shows an auth banner:\n%s", md)
	}
	// A stored token is the auth field for a server that holds one.
	fk.mu.Lock()
	fk.health["stdio-ok"] = MCPOAuthHealth{Authorized: true, HasRefresh: true, ExpiresAt: time.Date(2026, 12, 24, 19, 0, 0, 0, time.UTC)}
	fk.mu.Unlock()
	md = mcpOAuthDetail(t, app, sh)
	if !strings.Contains(md, "authorized") || !strings.Contains(md, "expires ") {
		t.Fatalf("token health missing from the detail:\n%s", md)
	}
	// Pending alone is not "needs authentication".
	fk.mu.Lock()
	fk.infos[1].Connected = false
	fk.infos[1].Pending = true
	delete(fk.health, "stdio-ok")
	fk.mu.Unlock()
	uiEval(t, app, func() bool { sh.mcpPanel.refresh(true); return true })
	if md := mcpOAuthDetail(t, app, sh); strings.Contains(md, "MCP Device Authorization") {
		t.Fatalf("Pending-only row shows the login banner:\n%s", md)
	}
}

// `l` starts one login; while it waits a second `l` is refused. The host's
// prompt lands in the banner (URL + code), the code is on the clipboard, and
// the success path drops the banner, toasts, and re-reads the host list.
func TestMCPOAuthLoginOncePromptAndSuccess(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	prompt := MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH", ExpiresIn: 5 * time.Minute}
	fk.login = fk.deviceLogin(prompt)
	sh, sim, app := mcpOAuthShell(t, "", fk)

	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "login started", func() bool { return mcpOAuthFlowStateUI(sh, "fake-oauth") == mcpOAuthWaiting })
	waitForUI(t, app, "prompt shown", func() bool {
		return strings.Contains(mcpOAuthDetailUI(sh), "ABCD-EFGH")
	})
	md := mcpOAuthDetail(t, app, sh)
	for _, want := range []string{"Visit https://auth.test/activate and enter:", "ABCD-EFGH", "waiting for authorization... (", "elapsed, ", "left)"} {
		if !strings.Contains(md, want) {
			t.Fatalf("waiting banner missing %q:\n%s", want, md)
		}
	}
	waitText(t, app, sim, "ABCD-EFGH")
	if got := mcpOAuthClipboard(t, app, sim); got != "ABCD-EFGH" {
		t.Fatalf("clipboard = %q, want the device code", got)
	}
	if toasts := mcpOAuthToasts(sh); !strings.Contains(toasts, "Device code copied to clipboard.") {
		t.Fatalf("copy toast missing: %q", toasts)
	}

	// Busy guard: a second l does not start a second login.
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "busy toast", func() bool { return strings.Contains(mcpOAuthToasts(sh), "Login already in progress") })
	if logins := fk.loginList(); len(logins) != 1 || logins[0] != "fake-oauth" {
		t.Fatalf("logins = %v, want exactly one for fake-oauth", logins)
	}
	// Retry label only appears after a failure, not while waiting.
	if labels := mcpOAuthButtonLabels(t, app, sh); strings.Contains(labels, "Retry log in") {
		t.Fatalf("footer offers a retry while the login is still running: %q", labels)
	}

	// Success: the host reconnected; the banner goes, the toast and the refetch land.
	before := fk.providerCount()
	close(fk.release)
	waitForUI(t, app, "login finished", func() bool { return mcpOAuthFlowStateUI(sh, "fake-oauth") == "" })
	waitForUI(t, app, "success toast", func() bool {
		return strings.Contains(mcpOAuthToasts(sh), "MCP server fake-oauth authenticated successfully")
	})
	md = mcpOAuthDetail(t, app, sh)
	for _, unwanted := range []string{"MCP Device Authorization", "ABCD-EFGH", "auth.test/activate", "requires authentication"} {
		if strings.Contains(md, unwanted) {
			t.Fatalf("banner not gone after success (%q):\n%s", unwanted, md)
		}
	}
	if !strings.Contains(md, "connected") {
		t.Fatalf("refetched status not shown:\n%s", md)
	}
	if after := fk.providerCount(); after <= before {
		t.Fatalf("MCPProvider not re-read after success (before %d, after %d)", before, after)
	}
	if got := uiEval(t, app, func() string { return sh.statusText.Value }); !strings.Contains(got, "authenticated successfully") {
		t.Fatalf("status = %q", got)
	}
	// The reconnect landed, so `l` has nothing to do now.
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "no-login toast", func() bool { return strings.Contains(mcpOAuthToasts(sh), "No login needed for fake-oauth") })
	if logins := fk.loginList(); len(logins) != 1 {
		t.Fatalf("login restarted on a connected server: %v", logins)
	}
}

// A host failure (already user-mapped text) is the banner's failed state and
// is retried by `l`; a deadline / "expired" error reads as the expired state.
func TestMCPOAuthLoginFailureStatesAndRetry(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	sh, sim, app := mcpOAuthShell(t, "", fk)
	fk.login = func(ctx context.Context, name string, prompt func(MCPOAuthPrompt)) error {
		prompt(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH"})
		return errors.New("Authorization was denied (access_denied) sk-1234567890abcdef1234")
	}
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "failed state", func() bool { return mcpOAuthFlowStateUI(sh, "fake-oauth") == mcpOAuthFailed })
	md := mcpOAuthDetail(t, app, sh)
	if !strings.Contains(md, "Authorization was denied (access_denied)") || !strings.Contains(md, "Press `l` to log in") {
		t.Fatalf("failed banner wrong:\n%s", md)
	}
	if strings.Contains(md, "sk-1234567890abcdef1234") {
		t.Fatalf("key-shaped value reached the banner:\n%s", md)
	}
	if !strings.Contains(mcpOAuthToasts(sh), "MCP OAuth failed for fake-oauth:") {
		t.Fatalf("failure toast missing: %q", mcpOAuthToasts(sh))
	}
	if labels := mcpOAuthButtonLabels(t, app, sh); !strings.Contains(labels, "Retry log in") {
		t.Fatalf("footer should offer a retry after a failure: %q", labels)
	}
	// Retry: the expired wording for a deadline.
	fk.mu.Lock()
	fk.login = func(ctx context.Context, name string, prompt func(MCPOAuthPrompt)) error {
		prompt(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate"})
		return context.DeadlineExceeded
	}
	fk.mu.Unlock()
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "expired state", func() bool { return mcpOAuthFlowStateUI(sh, "fake-oauth") == mcpOAuthExpired })
	if md := mcpOAuthDetail(t, app, sh); !strings.Contains(md, "Device code expired, please try again") {
		t.Fatalf("expired banner wrong:\n%s", md)
	}
	if logins := fk.loginList(); len(logins) != 2 {
		t.Fatalf("retry did not start a second login: %v", logins)
	}
}

// `c` copies the code (or the URL for the browser flow); `o` opens the
// browser, and a host that could not open it itself leaves the hint in the banner.
func TestMCPOAuthCopyAndOpenBrowserKeys(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	prompt := MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH", Note: "Dynamic client registration unavailable; using the registered client", OpenErr: errors.New("no browser")}
	fk.login = fk.deviceLogin(prompt)
	sh, sim, app := mcpOAuthShell(t, "", fk)
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "prompt shown", func() bool { return strings.Contains(mcpOAuthDetailUI(sh), "ABCD-EFGH") })
	md := mcpOAuthDetail(t, app, sh)
	if !strings.Contains(md, prompt.Note) || !strings.Contains(md, "the browser did not open; sign in at https://auth.test/activate") {
		t.Fatalf("banner lacks the host note / open-browser failure:\n%s", md)
	}
	// c: the code again, after the clipboard moved on.
	uiEval(t, app, func() bool { sim.SetClipboard([]byte("something else")); return true })
	mcpOAuthPress(t, app, sim, sh, 'c')
	waitForUI(t, app, "c copied the code", func() bool { return string(sim.GetClipboardData()) == "ABCD-EFGH" })
	// o: the verification page.
	mcpOAuthPress(t, app, sim, sh, 'o')
	waitForUI(t, app, "browser opened", func() bool {
		fk.mu.Lock()
		defer fk.mu.Unlock()
		return len(fk.urls) == 1
	})
	if !strings.Contains(mcpOAuthToasts(sh), "Opened in browser") {
		t.Fatalf("open toast missing: %q", mcpOAuthToasts(sh))
	}
	// o when the shell cannot open it either: the URL stays in the toast.
	fk.mu.Lock()
	fk.openErr = errors.New("xdg-open: not found")
	fk.mu.Unlock()
	mcpOAuthPress(t, app, sim, sh, 'o')
	waitForUI(t, app, "open failure toast", func() bool {
		return strings.Contains(mcpOAuthToasts(sh), "the browser did not open; sign in at https://auth.test/activate")
	})
	// Browser flow (no code): c copies the URL.
	close(fk.release)
	waitForUI(t, app, "first login done", func() bool { return mcpOAuthFlowStateUI(sh, "fake-oauth") == "" })
	fk.mu.Lock()
	fk.infos[0] = MCPInfo{Name: "fake-oauth", Transport: "http", Pending: true, OAuthRequired: true}
	fk.release = make(chan struct{})
	fk.login = fk.deviceLogin(MCPOAuthPrompt{VerifyURL: "https://auth.test/oauth"})
	fk.mu.Unlock()
	// The panel keeps its own snapshot of the host list; re-read it like the
	// Poll ticker would.
	uiEval(t, app, func() bool { sh.mcpRefetch(); sh.mcpPanel.refresh(true); return true })
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "second login started", func() bool { return len(fk.loginList()) == 2 })
	waitForUI(t, app, "browser-flow prompt", func() bool { return strings.Contains(mcpOAuthDetailUI(sh), "Visit https://auth.test/oauth") })
	if md := mcpOAuthDetail(t, app, sh); strings.Contains(md, "and enter:") {
		t.Fatalf("browser flow asks for a code:\n%s", md)
	}
	mcpOAuthPress(t, app, sim, sh, 'c')
	waitForUI(t, app, "c copied the URL (browser flow)", func() bool { return string(sim.GetClipboardData()) == "https://auth.test/oauth" })
	// Without a flow there is nothing to copy or open.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "stdio row selected", func() bool { return mcpOAuthSelectedID(sh) == "stdio-ok" })
	mcpOAuthPress(t, app, sim, sh, 'c')
	mcpOAuthPress(t, app, sim, sh, 'o')
	waitForUI(t, app, "nothing-to-copy toasts", func() bool {
		toasts := mcpOAuthToasts(sh)
		return strings.Contains(toasts, "No device code to copy yet") && strings.Contains(toasts, "No verification URL to open yet")
	})
}

// `a` asks first; Esc never calls the host. Confirm resets, drops the
// server's login (its ctx is cancelled) and re-reads the host list.
func TestMCPOAuthResetRequiresConfirm(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	fk.login = fk.deviceLogin(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH"})
	sh, sim, app := mcpOAuthShell(t, "", fk)
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "prompt shown", func() bool { return strings.Contains(mcpOAuthDetailUI(sh), "ABCD-EFGH") })

	mcpOAuthPress(t, app, sim, sh, 'a')
	waitForUI(t, app, "reset confirmation open", func() bool { return sh.mcpConfirmDlg != nil })
	waitText(t, app, sim, "Delete the stored credentials for")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "reset confirmation closed", func() bool { return sh.mcpConfirmDlg == nil })
	if resets := fk.resetList(); len(resets) != 0 {
		t.Fatalf("Esc on the confirmation reset auth: %v", resets)
	}
	if state := mcpOAuthFlowState(t, app, sh, "fake-oauth"); state != mcpOAuthWaiting {
		t.Fatalf("login state after Esc = %q, want still waiting", state)
	}

	mcpOAuthPress(t, app, sim, sh, 'a')
	waitForUI(t, app, "reset confirmation reopen", func() bool { return sh.mcpConfirmDlg != nil })
	clickIMConfirm(t, app, sh.mcpConfirmDlg, "mcp.reset.confirm")
	waitForUI(t, app, "reset done", func() bool { return strings.Contains(mcpOAuthToasts(sh), "Reset credentials for fake-oauth") })
	if resets := fk.resetList(); len(resets) != 1 || resets[0] != "fake-oauth" {
		t.Fatalf("resets = %v, want exactly one for fake-oauth", resets)
	}
	if state := mcpOAuthFlowState(t, app, sh, "fake-oauth"); state != "" {
		t.Fatalf("login flow survived the reset (state %q)", state)
	}
	select {
	case <-fk.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("reset did not cancel the running login's ctx within 2s")
	}
	md := mcpOAuthDetail(t, app, sh)
	if strings.Contains(md, "ABCD-EFGH") {
		t.Fatalf("banner still shows the dropped login:\n%s", md)
	}
	if !strings.Contains(md, "MCP server fake-oauth requires authentication") {
		t.Fatalf("auth-required banner should be back after the reset:\n%s", md)
	}
}

// `x` asks first; only the confirm button uninstalls, and the row goes.
func TestMCPOAuthUninstallRequiresConfirm(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	sh, sim, app := mcpOAuthShell(t, "", fk)
	mcpOAuthPress(t, app, sim, sh, 'x')
	waitForUI(t, app, "uninstall confirmation open", func() bool { return sh.mcpConfirmDlg != nil })
	waitText(t, app, sim, "Uninstall MCP server")
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "uninstall confirmation closed", func() bool { return sh.mcpConfirmDlg == nil })
	if deletes := fk.deleteList(); len(deletes) != 0 {
		t.Fatalf("Esc on the confirmation uninstalled: %v", deletes)
	}
	mcpOAuthPress(t, app, sim, sh, 'x')
	waitForUI(t, app, "uninstall confirmation reopen", func() bool { return sh.mcpConfirmDlg != nil })
	clickIMConfirm(t, app, sh.mcpConfirmDlg, "mcp.delete.confirm")
	waitForUI(t, app, "uninstalled", func() bool { return strings.Contains(mcpOAuthToasts(sh), "Uninstalled MCP server fake-oauth.") })
	if deletes := fk.deleteList(); len(deletes) != 1 || deletes[0] != "fake-oauth" {
		t.Fatalf("deletes = %v, want exactly one for fake-oauth", deletes)
	}
	waitForUI(t, app, "row gone", func() bool { return sh.mcpPanel != nil && len(sh.mcpPanel.sel.Items) == 1 })
	if md := mcpOAuthDetail(t, app, sh); !strings.Contains(md, "## stdio-ok") {
		t.Fatalf("selection did not move to the remaining row:\n%s", md)
	}
	// A host failure is reported, redacted, and keeps the row.
	fk.mu.Lock()
	fk.deleteOK = false
	fk.mu.Unlock()
	mcpOAuthPress(t, app, sim, sh, 'x')
	waitForUI(t, app, "uninstall confirmation for stdio", func() bool { return sh.mcpConfirmDlg != nil })
	clickIMConfirm(t, app, sh.mcpConfirmDlg, "mcp.delete.confirm")
	waitForUI(t, app, "uninstall failure toast", func() bool { return strings.Contains(mcpOAuthToasts(sh), "Uninstall failed: config locked") })
	waitForUI(t, app, "row kept", func() bool { return sh.mcpPanel != nil && len(sh.mcpPanel.sel.Items) == 1 })
}

// Esc on the panel cancels the login ctx the host is waiting on; nothing of
// the flow survives the close.
func TestMCPOAuthCloseCancelsLogin(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	fk.login = fk.deviceLogin(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH"})
	sh, sim, app := mcpOAuthShell(t, "", fk)
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "prompt shown", func() bool { return strings.Contains(mcpOAuthDetailUI(sh), "ABCD-EFGH") })
	select {
	case <-fk.cancelled:
		t.Fatal("login cancelled before the panel closed")
	default:
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "MCP servers")
	waitForUI(t, app, "flows dropped", func() bool { return len(sh.mcpOAuth) == 0 })
	select {
	case <-fk.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("closing the panel did not cancel the login ctx within 2s")
	}
	// The cancelled result must not surface as a failure later.
	time.Sleep(100 * time.Millisecond)
	if toasts := mcpOAuthToasts(sh); strings.Contains(toasts, "MCP OAuth failed") {
		t.Fatalf("a cancelled login reported a failure: %q", toasts)
	}
	// Reopening starts clean.
	typeAndEnter(sim, "/mcp")
	waitForUI(t, app, "panel reopened", func() bool { return sh.mcpPanel != nil })
	if state := mcpOAuthFlowState(t, app, sh, "fake-oauth"); state != "" {
		t.Fatalf("flow state survived the close/reopen: %q", state)
	}
	if md := mcpOAuthDetail(t, app, sh); !strings.Contains(md, "MCP server fake-oauth requires authentication") {
		t.Fatalf("auth-required banner should show again:\n%s", md)
	}
}

// The edit form closes and reopens the panel; a login in progress must not
// notice (its ctx stays alive and its banner is back afterwards).
func TestMCPOAuthEditFormReopenKeepsLogin(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	fk.login = fk.deviceLogin(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH"})
	sh, sim, app := mcpOAuthShell(t, "", fk)
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "prompt shown", func() bool { return strings.Contains(mcpOAuthDetailUI(sh), "ABCD-EFGH") })
	mcpOAuthPress(t, app, sim, sh, 'e')
	waitForUI(t, app, "edit form open, panel closed", func() bool { return sh.mcpForm != nil && sh.mcpPanel == nil })
	select {
	case <-fk.cancelled:
		t.Fatal("the edit form's close/reopen cancelled the login")
	case <-time.After(300 * time.Millisecond):
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Edit MCP server")
	waitForUI(t, app, "panel reopened", func() bool { return sh.mcpPanel != nil && sh.mcpForm == nil })
	if uiEval(t, app, func() bool { return sh.mcpKeepFlowsOnClose }) {
		t.Fatal("mcpKeepFlowsOnClose still set after the reopen")
	}
	if state := mcpOAuthFlowState(t, app, sh, "fake-oauth"); state != mcpOAuthWaiting {
		t.Fatalf("login state after the form round trip = %q", state)
	}
	if md := mcpOAuthDetail(t, app, sh); !strings.Contains(md, "ABCD-EFGH") {
		t.Fatalf("banner lost the prompt after the reopen:\n%s", md)
	}
	// A real close still cancels it.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "MCP servers")
	select {
	case <-fk.cancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("Esc after the reopen did not cancel the login ctx within 2s")
	}
}

// The Poll ticker refreshes the banner when a flow's state changed behind the
// host list's back (a countdown tick, a prompt update): the signature flips.
func TestMCPOAuthPollRefreshesOnFlowChange(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	reported := make(chan func(MCPOAuthPrompt), 1)
	fk.login = func(ctx context.Context, name string, prompt func(MCPOAuthPrompt)) error {
		reported <- prompt
		<-ctx.Done()
		fk.signalCancelled()
		return ctx.Err()
	}
	sh, sim, app := mcpOAuthShell(t, "", fk)
	mcpOAuthPress(t, app, sim, sh, 'l')
	prompt := <-reported
	if changed := uiEval(t, app, func() bool { return sh.mcpPanel.cfg.Poll(sh.mcpPanel) }); !changed {
		t.Fatal("Poll did not report the flow that just started")
	}
	if changed := uiEval(t, app, func() bool { return sh.mcpPanel.cfg.Poll(sh.mcpPanel) }); changed {
		t.Fatal("Poll reports a change without one")
	}
	uiEval(t, app, func() bool {
		prompt(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH"})
		return true
	})
	if changed := uiEval(t, app, func() bool { return sh.mcpPanel.cfg.Poll(sh.mcpPanel) }); !changed {
		t.Fatal("Poll did not report the new prompt")
	}
	// The host list alone still refreshes (existing behaviour), and the
	// authorized flow is dropped once the host reports the server connected.
	fk.mu.Lock()
	fk.infos[0].Connected = true
	fk.infos[0].Pending = false
	fk.mu.Unlock()
	if changed := uiEval(t, app, func() bool { return sh.mcpPanel.cfg.Poll(sh.mcpPanel) }); !changed {
		t.Fatal("Poll did not report the changed host list")
	}
}

// Every string the login UI shows has a Chinese entry: the panel renders in
// zh, and the catalog is checked against the literals in the source so a new
// trUI call cannot ship untranslated.
func TestMCPOAuthChinese(t *testing.T) {
	fk := newMCPOAuthFake(mcpOAuthInfos()...)
	fk.login = fk.deviceLogin(MCPOAuthPrompt{VerifyURL: "https://auth.test/activate", UserCode: "ABCD-EFGH", ExpiresIn: 5 * time.Minute})
	sh, sim, app := mcpOAuthShell(t, "zh", fk)
	md := mcpOAuthDetail(t, app, sh)
	for _, want := range []string{"MCP 设备授权", "MCP 服务器 fake-oauth 需要认证", "按 `l` 登录", "无令牌"} {
		if !strings.Contains(md, want) {
			t.Fatalf("zh banner missing %q:\n%s", want, md)
		}
	}
	if hint := mcpOAuthHint(t, app, sh); !strings.Contains(hint, "l 登录") || !strings.Contains(hint, "x 卸载") {
		t.Fatalf("zh hint %q lacks the OAuth keys", hint)
	}
	if labels := mcpOAuthButtonLabels(t, app, sh); !strings.Contains(labels, "登录") || !strings.Contains(labels, "重置认证") || !strings.Contains(labels, "卸载") {
		t.Fatalf("zh footer %q lacks the OAuth actions", labels)
	}
	mcpOAuthPress(t, app, sim, sh, 'l')
	waitForUI(t, app, "zh prompt shown", func() bool { return strings.Contains(mcpOAuthDetailUI(sh), "ABCD-EFGH") })
	md = mcpOAuthDetail(t, app, sh)
	for _, want := range []string{"访问 https://auth.test/activate 并输入：", "正在等待授权...（已用时 ", "，剩余 "} {
		if !strings.Contains(md, want) {
			t.Fatalf("zh waiting banner missing %q:\n%s", want, md)
		}
	}
	if toasts := mcpOAuthToasts(sh); !strings.Contains(toasts, "已将 device code 复制到剪贴板。") {
		t.Fatalf("zh copy toast missing: %q", toasts)
	}
	close(fk.release)
	waitForUI(t, app, "zh success toast", func() bool { return strings.Contains(mcpOAuthToasts(sh), "MCP 服务器 fake-oauth 认证成功") })
	mcpOAuthPress(t, app, sim, sh, 'a')
	waitForUI(t, app, "zh reset confirmation", func() bool { return sh.mcpConfirmDlg != nil })
	if got := uiEval(t, app, func() string { return sh.mcpConfirmDlg.Title.Value }); got != "重置认证" {
		t.Fatalf("zh reset title = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "zh reset confirmation closed", func() bool { return sh.mcpConfirmDlg == nil })
	mcpOAuthPress(t, app, sim, sh, 'x')
	waitForUI(t, app, "zh uninstall confirmation", func() bool { return sh.mcpConfirmDlg != nil })
	if got := uiEval(t, app, func() string { return sh.mcpConfirmDlg.Title.Value }); got != "卸载服务器" {
		t.Fatalf("zh uninstall title = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "zh uninstall confirmation closed", func() bool { return sh.mcpConfirmDlg == nil })
}

var mcpOAuthTrUILiteral = regexp.MustCompile(`trUI\("((?:[^"\\]|\\.)*)"\)`)

// The catalog covers every literal trUI call in the OAuth sources and the
// footer labels, which openListPanel translates on the panel's behalf.
func TestMCPOAuthStringsHaveChinese(t *testing.T) {
	var keys []string
	for _, file := range []string{"mcp_oauth.go", "mcp_panel.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range mcpOAuthTrUILiteral.FindAllStringSubmatch(string(src), -1) {
			key, err := strconv.Unquote(`"` + m[1] + `"`)
			if err != nil {
				t.Fatalf("unquote %q: %v", m[1], err)
			}
			keys = append(keys, key)
		}
	}
	keys = append(keys, "Log in", "Retry log in", "Reset auth", "Uninstall", "New server", "Edit", "Reconnect", "Disable", "Enable", "Refresh")
	seen := map[string]bool{}
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		zh, ok := zhUIStrings[key]
		if !ok || zh == "" || zh == key {
			t.Errorf("no Chinese for %q", key)
		}
	}
	if len(seen) < 40 {
		t.Fatalf("only %d keys scanned; the literal regex stopped matching", len(seen))
	}
}
