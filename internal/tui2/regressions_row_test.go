// row regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tui2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// ---- from zz_mcp_oauth_test.go ----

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

// ---- from zz_plain_stays_plain_test.go ----

// Plain multi-line text keeps its line breaks (cross-review B1, 2026-12-25).
// go-opentui's markdown parser joins the single newlines inside a paragraph
// (a CommonMark soft break) and has no hard-break syntax, so once user rows
// became markdown a user who typed three shell commands or pasted a log saw
// one run-on row where every "\n" used to be a line. A body that carries no
// markdown BLOCK construct is therefore plain text again - the word-wrapped
// text widget, every "\n" a line - in all three message paths (user rows,
// free-text system rows, the tool-row message preview), in the height model
// and the draw. Inline-only markdown goes through the widget only when the
// text has no soft break to lose; a block construct always does, and then its
// prose lines' single breaks are joined like any markdown paragraph. The one
// rule is rendersAsMarkdown (markdown_syntax.go).

// plainCommandsFixture is the canonical plain paste: three shell commands.
const plainCommandsFixture = "cd pkg\ngo build ./...\ngo test ./..."

// plainSystemFixture is a durable free-text system row without markdown: an
// external-wait notice the model wrote as three short lines.
const plainSystemFixture = "[Waiting for external state]\nCI run in progress\nre-check in 3m"

// bodyWidgetName names the measure function a body node carries, so a test
// can tell the text widget from the markdown widget apart independently of
// the heights (both are measure functions).
func bodyWidgetName(n *core.Node) string {
	if n == nil || n.MeasureFunc == nil {
		return ""
	}
	return runtime.FuncForPC(reflect.ValueOf(n.MeasureFunc).Pointer()).Name()
}

// lastRowContaining is rowContaining for the last row holding want.
func lastRowContaining(screen, want string) int {
	last := -1
	for i, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, want) {
			last = i
		}
	}
	return last
}

// consecutiveRows checks that the given texts sit on consecutive screen rows
// (first at rows[0] == row(first), each next one row below) and returns the
// last row.
func consecutiveRows(t *testing.T, screen string, what string, lines []string) int {
	t.Helper()
	prev := -1
	for _, line := range lines {
		row := lastRowContaining(screen, line)
		if row < 0 {
			t.Fatalf("%s: line %q not on screen:\n%s", what, line, screen)
		}
		if prev >= 0 && row != prev+1 {
			t.Fatalf("%s: line %q at row %d, previous line at %d (want consecutive rows):\n%s", what, line, row, prev, screen)
		}
		prev = row
	}
	return prev
}

// TestPlainMultiLineUserTurnKeepsLineBreaks drives the real flow with the
// canonical plain paste, typed live through Submit and restored from history:
// the three commands render on three consecutive rows (the text widget), the
// next row starts exactly one blank row below, and the height model is the
// wrap height - not the markdown height, which joins the lines into one.
// Mutations: drop the plain fallback in userBodyHeight -> RED at the row gap;
// drop it in userBodyNode -> RED at the widget (measure, widget name) and at
// the screen (one run-on row).
func TestPlainMultiLineUserTurnKeepsLineBreaks(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-PLAIN"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "plain-user-turn", Backend: backend,
		Messages: []Message{{Role: "user", Text: plainCommandsFixture}}})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	restored := entryIndexFor(t, app, sh, EntryUser, plainCommandsFixture)
	uiEval(t, app, func() bool { sh.Submit(plainCommandsFixture); return true })
	screen := waitText(t, app, sim, "AFTER-PLAIN")
	live := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntryUser && sh.entries[i].Text == plainCommandsFixture {
				return i
			}
		}
		return -1
	})
	if restored < 0 || live < 0 || restored == live {
		t.Fatalf("restored index %d, live index %d", restored, live)
	}
	// The height model is the wrap height at every width and differs from the
	// markdown height, for the restored and the live row alike; the built
	// live row's body is the text widget.
	for _, cw := range []int{20, 40, 90} {
		want := wrappedHeight(plainCommandsFixture, cw, textutil.WrapWord)
		if md := sh.markdownHeightWithTables(plainCommandsFixture, cw); md == want {
			t.Fatalf("width %d does not discriminate: wrap and markdown both %d", cw, want)
		}
		for _, idx := range []int{restored, live} {
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != want {
				t.Fatalf("entry %d: entryBodyHeight(%d) = %d, want the wrap height %d", idx, cw, got, want)
			}
		}
		m := measureEntryBody(t, app, sh, live, cw)
		if !m.ok || m.height != want {
			t.Fatalf("live body measures %+v at %d, want the wrap height %d", m, cw, want)
		}
	}
	built := uiEval(t, app, func() *core.Node { return sh.buildEntryRow(live) })
	body := findNode(built, fmt.Sprintf("tui2.entry.%d.body", live))
	if name := bodyWidgetName(body); !strings.Contains(name, "widgets.(*Text).measure") {
		t.Fatalf("plain user body is not the text widget: %q", name)
	}
	// On screen: three lines, three rows, then one blank row before the reply.
	last := consecutiveRows(t, screen, "live plain turn", []string{"cd pkg", "go build ./...", "go test ./..."})
	if next := rowContaining(screen, "AFTER-PLAIN"); next != last+2 {
		t.Fatalf("reply row at %d, last plain line at %d (want one blank row between):\n%s", next, last, screen)
	}
	if strings.Contains(screen, "cd pkg go build") {
		t.Fatalf("the plain paste was joined into one row:\n%s", screen)
	}
	// The raw text is untouched for export, /find and the tail.
	if sh.entries[live].Text != plainCommandsFixture || sh.entrySearchText(sh.entries[live]) != plainCommandsFixture {
		t.Fatalf("raw plain text changed: %q", sh.entries[live].Text)
	}
}

// TestMarkdownUserTurnsStillRenderMarkdown pins the other side of the rule
// with real turns: inline-only markdown on one line (a backtick) renders as
// markdown; a fenced block renders as markdown; and a mixed paste - prose
// then a fence - takes the markdown path as a whole, so the fence renders as
// code while the prose lines' single breaks are joined (the documented
// trade-off: a block construct forces the markdown path).
func TestMarkdownUserTurnsStillRenderMarkdown(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []string // rendered on screen
		raw  []string // must not reach the screen
	}{
		{"inline one-liner", "fix the `foo` bug", []string{"fix the foo bug"}, []string{"`foo`"}},
		{"fenced block", "```sh\ncd pkg\ngo build ./...\n```", []string{"cd pkg", "go build ./..."}, []string{"```"}},
		{"prose and a fence", "Ran the build\nfrom the pkg dir:\n```\ncd pkg\ngo build ./...\n```\nThen the tests.",
			[]string{"Ran the build from the pkg dir:", "go build ./...", "Then the tests."}, []string{"```"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 120, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			backend := &fakeBackend{}
			backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
				req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-MD"})
				return nil
			}
			sh := New(Options{App: app, SessionName: "markdown-user-turn", Backend: backend})
			startRun(t, app)
			resizeAfterRun(t, app, sim, 120, 30)
			uiEval(t, app, func() bool { sh.Submit(tc.text); return true })
			screen := waitText(t, app, sim, "AFTER-MD")
			for _, want := range tc.want {
				if !strings.Contains(screen, want) {
					t.Fatalf("markdown turn missing rendered %q:\n%s", want, screen)
				}
			}
			for _, raw := range tc.raw {
				if strings.Contains(screen, raw) {
					t.Fatalf("markdown turn leaked raw %q:\n%s", raw, screen)
				}
			}
			idx := entryIndexFor(t, app, sh, EntryUser, tc.text)
			listW := uiEval(t, app, func() int { return sh.list.Node.Bounds.Inset(sh.list.Node.Style.Padding).W })
			cw := sh.contentWidth(listW)
			wantMD := sh.markdownHeightWithTables(tc.text, cw)
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != wantMD {
				t.Fatalf("entryBodyHeight = %d at %d, want the markdown height %d", got, cw, wantMD)
			}
			if last, next := rowContaining(screen, tc.want[len(tc.want)-1]), rowContaining(screen, "AFTER-MD"); next != last+2 {
				t.Fatalf("reply row at %d, last markdown line at %d (want one blank row between):\n%s", next, last, screen)
			}
			m := measureEntryBody(t, app, sh, idx, cw)
			if !m.ok || m.height != widgets.MarkdownHeight(tc.text, m.width, sh.markdownOpts(tc.text)) {
				t.Fatalf("body measures %+v at %d, want the markdown height", m, m.width)
			}
		})
	}
}

// TestPlainMultiLineSystemRowKeepsLineBreaks drives the real flow for a
// durable free-text system row without markdown (a SystemRich event, as the
// external-wait notices arrive): its three lines stay three rows, the height
// model is the wrap height (not the markdown height), the body is the text
// widget, and a restored system message of the same text matches at every
// width. Mutations: drop the plain fallback in the EntrySystem height or
// draw -> RED here; the status-notice half is TestPlainSystemNoticeStaysPlain.
func TestPlainMultiLineSystemRowKeepsLineBreaks(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: plainSystemFixture, SystemRich: true})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-SYS"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "plain-system-row", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit("go"); return true })
	screen := waitText(t, app, sim, "AFTER-SYS")
	live := entryIndexFor(t, app, sh, EntrySystem, plainSystemFixture)
	if live < 0 || sh.entries[live].notice {
		t.Fatalf("rich system row = %d notice=%v, want a durable row", live, sh.entries[live].notice)
	}
	uiEval(t, app, func() bool { sh.AppendMessage(Message{Role: "system", Text: plainSystemFixture}); return true })
	restored := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem && sh.entries[i].Text == plainSystemFixture && i != live {
				return i
			}
		}
		return -1
	})
	if restored < 0 {
		t.Fatal("restored plain system row missing")
	}
	// Widths where the two models differ: at 20 and 30 this fixture happens
	// to wrap to the same number of rows either way.
	for _, cw := range []int{40, 60, 90} {
		want := wrappedHeight(plainSystemFixture, cw, textutil.WrapWord)
		if md := sh.markdownHeightWithTablesOpts(plainSystemFixture, cw, sh.mutedMarkdownOpts); md == want {
			t.Fatalf("width %d does not discriminate: wrap and markdown both %d", cw, want)
		}
		for _, idx := range []int{live, restored} {
			if got := sh.entryBodyHeight(sh.entries[idx], cw); got != want {
				t.Fatalf("entry %d: entryBodyHeight(%d) = %d, want the wrap height %d", idx, cw, got, want)
			}
			m := measureEntryBody(t, app, sh, idx, cw)
			if !m.ok || m.height != want {
				t.Fatalf("entry %d: body measures %+v at %d, want the wrap height %d", idx, m, cw, want)
			}
		}
	}
	built := uiEval(t, app, func() *core.Node { return sh.buildEntryRow(live) })
	if name := bodyWidgetName(findNode(built, fmt.Sprintf("tui2.entry.%d.body", live))); !strings.Contains(name, "widgets.(*Text).measure") {
		t.Fatalf("plain system body is not the text widget: %q", name)
	}
	// On screen: three lines, three rows, then one blank row before the reply.
	last := consecutiveRows(t, screen, "plain system row", []string{"[Waiting for external state]", "CI run in progress", "re-check in 3m"})
	if next := rowContaining(screen, "AFTER-SYS"); next != last+2 {
		t.Fatalf("reply row at %d, last system line at %d (want one blank row between):\n%s", next, last, screen)
	}
}

// TestPlainLanchatMessageKeepsLineBreaksInPreview drives the real flow for a
// lanchat send whose message is the plain paste: the collapsed preview shows
// the three commands on three consecutive rows behind the "Message" meta line,
// the plan carries the message as a text item measured by the wrap height
// (no markdown item), the drawn body child is the text widget, and the
// expanded row keeps the lines too. Mutations: map a plain prose body to
// toolBodyMarkdown regardless -> RED at the item kind, the height and the
// screen (one run-on row).
func TestPlainLanchatMessageKeepsLineBreaksInPreview(t *testing.T) {
	sim := newSim(t, 120, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "t1", Name: "lanchat", Arguments: lanchatSendArgs(t, plainCommandsFixture)}})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "t1", Name: "lanchat"}, Result: "delivered to alice_dev"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-TOOL"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "plain-lanchat", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 40)
	uiEval(t, app, func() bool { sh.Submit("ping alice"); return true })
	screen := waitText(t, app, sim, "AFTER-TOOL")
	// Let the run finish so the stamp row follows the tool row and the
	// preview's layout settles (tool previews are measured asynchronously;
	// the first frame that shows the reply may still be a transitional one).
	waitForUI(t, app, "turn finished", func() bool { return !sh.running })
	screen = waitText(t, app, sim, "Finished at")
	idx := toolEntryIndex(t, app, sh, "lanchat")
	if idx < 0 {
		t.Fatal("lanchat tool row missing")
	}
	cw := sh.toolContentWidth()
	want := wrappedHeight(plainCommandsFixture, cw, textutil.WrapWord)
	if want != 3 {
		t.Fatalf("the fixture wraps to %d rows at %d, want 3", want, cw)
	}
	// Collapsed plan: the message is a text item (cut to the preview budget by
	// lines, like any body text), measured by the wrap height, never a
	// markdown item.
	plan := sh.toolBodyPlanFor(sh.entries[idx], cw)
	var part *toolBodyItem
	for i := range plan.items {
		if plan.items[i].kind == toolBodyMarkdown {
			t.Fatalf("a plain message became a markdown item: %+v", plan.items[i])
		}
		if plan.items[i].kind == toolBodyText && plan.items[i].text == plainCommandsFixture {
			part = &plan.items[i]
		}
	}
	if part == nil {
		t.Fatalf("collapsed plan has no text item for the message: %+v", plan.items)
	}
	if got := sh.toolItemHeight(*part, cw); got != want {
		t.Fatalf("plain message item measures %d at %d, want the wrap height %d", got, cw, want)
	}
	if !plainToolBodyDrawn(t, app, sh, idx, want) {
		t.Fatal("no body child of the collapsed row is the text widget measuring the plain message")
	}
	// On screen (collapsed): the meta line, then the three commands on three
	// consecutive rows.
	for _, want := range []string{"Message  \u00b7", "cd pkg", "go build ./...", "go test ./..."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("lanchat row missing rendered %q:\n%s", want, screen)
		}
	}
	consecutiveRows(t, screen, "plain lanchat preview", []string{"cd pkg", "go build ./...", "go test ./..."})
	// Expanded: the same text item, the same lines.
	uiEval(t, app, func() bool { sh.entries[idx].Tool.Expanded = true; sh.refreshEntry(sh.entries[idx]); return true })
	full := sh.toolBodyPlanFor(sh.entries[idx], cw)
	var fullPart *toolBodyItem
	for i := range full.items {
		if full.items[i].kind == toolBodyMarkdown {
			t.Fatalf("expanded plan turns the plain message into markdown: %+v", full.items[i])
		}
		if full.items[i].kind == toolBodyText && full.items[i].text == plainCommandsFixture {
			fullPart = &full.items[i]
		}
	}
	if fullPart == nil || sh.toolItemHeight(*fullPart, cw) != want {
		t.Fatalf("expanded plain message item = %v", fullPart != nil)
	}
	if !plainToolBodyDrawn(t, app, sh, idx, want) {
		t.Fatal("no body child of the expanded row is the text widget measuring the plain message")
	}
}

// TestRendersAsMarkdownTruthTable pins the rule itself: a block construct
// makes the body markdown whatever its line breaks; inline-only markdown does
// so only without a soft break; plain multi-line text, inline markdown with a
// soft break and markdown-looking plain text stay plain. Mutations: drop the
// block arm -> RED at every block case; drop the soft-break arm -> RED at the
// soft-break cases; treat "_" like "*" (no word flanking) -> RED at the
// snake_case cases; trim lines before the soft-break check -> RED at CRLF.
func TestRendersAsMarkdownTruthTable(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		// Block constructs -> markdown, whatever the line breaks.
		{"fence", "```go\nfmt.Println(1)\n```", true},
		{"tilde fence", "~~~\nraw\n~~~", true},
		{"bullets", "- one\n- two", true},
		{"star bullet", "* one\n* two", true},
		{"plus bullet", "+ one", true},
		{"ordered", "1. one\n2) two", true},
		{"heading", "## Title", true},
		{"quote", "> quoted\n> more", true},
		{"table", "| a | b |\n|---|---|\n| 1 | 2 |", true},
		{"table row only", "| a | b |", true},
		{"rule dashes", "---", true},
		{"rule stars", "***", true},
		{"html block", "<details>\n<summary>more</summary>\n</details>", true},
		{"html comment", "<!-- note -->\nafter", true},
		{"list indented three spaces", "   - item", true},
		{"prose and a fence (the prose's breaks are joined)", "Ran the build\nfrom the pkg dir:\n```\ncd pkg\n```\nThen the tests.", true},
		// Inline-only markdown without a soft break -> markdown.
		{"one line, a backtick", "fix the `foo` bug", true},
		{"link", "see [docs](https://example.com/a)", true},
		{"image", "![img](https://example.com/a.png)", true},
		{"star emphasis", "*em* and **strong**", true},
		{"underscore emphasis", "_em_", true},
		{"autolink", "see <https://example.com> now", true},
		{"bare url", "deployed to https://example.com/app", true},
		{"inline, blank-line paragraphs", "a `b`\n\nc *d*", true},
		{"inline, trailing newline", "fix the `foo` bug\n", true},
		// A soft break wins over inline markdown -> plain.
		{"inline with a soft break", "line one\nline two with `code`", false},
		{"links on consecutive lines", "see [a](https://example.com)\nand [b](https://example.com)", false},
		// Plain -> plain.
		{"plain commands", "cd pkg\ngo build ./...\ngo test ./...", false},
		{"plain commands, CRLF", "cd pkg\r\ngo build ./...", false},
		{"snake_case", "a_b c_d", false},
		{"snake_case with a trailing underscore", "ids are a_1 b_2 c_", false},
		{"log line", "[INFO] started", false},
		{"arithmetic", "2.5 + 3", false},
		{"spaced asterisks", "2 * 3 * 4", false},
		{"blank-line paragraphs only", "para one\n\npara two", false},
		{"tree diagram line", ".\n|-- src\n|-- internal", false},
		{"no leading pipe", "a | b", false},
		{"angle brackets that are not links", "<nil> and <-ch", false},
		{"hashtag", "#hashtag and #123", false},
		{"list indented four spaces", "    - not a list", false},
		{"windows path", "C:\\path\\to\\file", false},
		{"empty", "", false},
		{"blank", "   \n\n", false},
	}
	for _, tc := range cases {
		if got := rendersAsMarkdown(tc.text); got != tc.want {
			t.Errorf("%s: rendersAsMarkdown = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// plainToolBodyDrawn reports whether a body child of the built row is the
// text widget measuring to height (the plain message item).
func plainToolBodyDrawn(t *testing.T, app *opentui.App, sh *Shell, idx, height int) bool {
	t.Helper()
	return uiEval(t, app, func() bool {
		row := sh.buildEntryRow(idx)
		content := findNode(row, fmt.Sprintf("tui2.entry.%d.content", idx))
		if content == nil {
			return false
		}
		var walk func(n *core.Node) bool
		walk = func(n *core.Node) bool {
			if strings.Contains(bodyWidgetName(n), "widgets.(*Text).measure") {
				if _, h := n.MeasureFunc(n, sh.toolContentWidth()); h == height {
					return true
				}
			}
			for _, c := range n.ChildNodes {
				if walk(c) {
					return true
				}
			}
			return false
		}
		return walk(content)
	})
}

// ---- from zz_r1_streaming_test.go ----

// S1#39 / S6#46: a running tool row shows the output streamed so far - the
// last line as a preview in the collapsed row, the tail in the expanded
// body instead of the waiting placeholder - and the final result replaces it.
func TestToolProgressStreamsIntoRunningRow(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	release := make(chan struct{})
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallChunk,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100"}`)},
		})
		select {
		case <-release:
		case <-ctx.Done():
		}
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
			Result: "done\n",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "tool-progress", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitForUI(t, app, "running tool row", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" && e.Tool.Running {
				return true
			}
		}
		return false
	})

	// Streamed output from the tool goroutine (any thread is allowed).
	go sh.ToolProgress("t1", "bash", "step 1\nstep 2\n")
	text := waitText(t, app, sim, "step 2")
	if !strings.Contains(text, "\u25b8 step 2") {
		t.Fatalf("the collapsed running row must preview the last streamed line:\n%s", text)
	}
	stored := uiEval(t, app, func() string {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool.Output
			}
		}
		return ""
	})
	if stored != "step 1\nstep 2\n" {
		t.Fatalf("stored output = %q", stored)
	}

	// Expanded: the tail shows instead of the waiting placeholder.
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				e.Tool.Expanded = true
				sh.refreshEntry(e)
			}
		}
		return true
	})
	expanded := waitText(t, app, sim, "step 1")
	if strings.Contains(expanded, "waiting for result") {
		t.Fatalf("the expanded running row must show the streamed tail, not the waiting placeholder:\n%s", expanded)
	}

	// The result replaces the streamed tail once the call finishes.
	go func() { sh.ToolProgress("t1", "bash", "step 1\nstep 2\nstep 3\n") }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	waitText(t, app, sim, "done")
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	final := uiEval(t, app, func() string {
		var out string
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				out = e.Tool.Result
				if e.Tool.Running {
					out += " (still running)"
				}
			}
		}
		return out
	})
	if final != "done\n" {
		t.Fatalf("final tool state = %q", final)
	}
	// Progress arriving after the row finished is ignored (no revival).
	sh.ToolProgress("t1", "bash", "late\n")
	waitForUI(t, app, "nothing revives", func() bool { return true })
	if got := uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool.Running || e.Tool.Result != "done\n"
			}
		}
		return false
	}); got {
		t.Fatalf("a late progress update must not change a finished row")
	}
	// ...nor its stored tail (the ApplyToolProgress !Running guard)...
	if got := uiEval(t, app, func() string {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool.Output
			}
		}
		return ""
	}); strings.Contains(got, "late") {
		t.Fatalf("a late progress update must not overwrite a finished row's stored tail, got %q", got)
	}
	// ...and the expanded finished row shows the result, never the stale tail.
	uiEval(t, app, func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				e.Tool.Expanded = true
				sh.refreshEntry(e)
			}
		}
		return true
	})
	finished := waitText(t, app, sim, "done")
	if strings.Contains(finished, "step 3") || strings.Contains(finished, "late") {
		t.Fatalf("the expanded finished row must show the result instead of the streamed tail:\n%s", finished)
	}
	// A finished row with no result must fall back to the "no output" item,
	// never to its stale streamed tail (review mutation M3).
	item := sh.toolBodyEmptyItem(&ToolState{Output: "step 3\n", Running: false})
	if item.text != sh.trUI("no output") {
		t.Fatalf("finished row empty body = %q, want the no-output item", item.text)
	}
}

// S1#49 / S6#45: verification leaves a progress row and an evidence row;
// a failure appends the (truncated) command output.
func TestVerifyProgressAndResultRows(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "verify-rows", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.VerifyProgress("Running verification\u2026")
	sh.VerifyResult(agent.VerifyResult{Passed: false, Command: "go test ./...", Output: strings.Repeat("x", 600)})
	waitText(t, app, sim, "Verification failed")
	rows := uiEval(t, app, func() []string {
		var out []string
		for _, e := range sh.entries {
			if (e.Kind == EntrySystem || e.Kind == EntryError) && e.Text != "" {
				out = append(out, e.Text)
			}
		}
		return out
	})
	joined := strings.Join(rows, "\n")
	for _, want := range []string{"Running verification\u2026", "\u274c [Verification failed: `go test ./...`]", util.Truncate(strings.Repeat("x", 600), 500)} {
		if !strings.Contains(joined, want) {
			t.Fatalf("verification rows must contain %q, got:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, strings.Repeat("x", 498)) {
		t.Fatalf("the failed command output must be truncated to 500 chars")
	}

	sh.VerifyResult(agent.VerifyResult{Passed: true, Command: "go vet ./..."})
	waitText(t, app, sim, "Verification passed")
}

func TestToolOutputHelpers(t *testing.T) {
	if got := toolOutputPreview("a\n\n  b  \n\n"); got != "b" {
		t.Fatalf("preview = %q, want the last non-empty trimmed line", got)
	}
	if got := toolOutputPreview(strings.Repeat("r", 70)); got != strings.Repeat("r", 60)+"\u2026" {
		t.Fatalf("long preview must be cut to 60 runes with an ellipsis, got %d runes", len([]rune(got)))
	}
	if got := toolOutputPreview("\n \n"); got != "" {
		t.Fatalf("blank output must preview nothing, got %q", got)
	}
	if got := toolOutputTail(strings.Repeat("y", maxToolOutput+10)); len(got) != maxToolOutput {
		t.Fatalf("tail must cap at %d bytes, got %d", maxToolOutput, len(got))
	}
	// A multi-byte tail starts on a rune boundary (review note: the byte cut
	// used to open a CJK tail with half a rune).
	cjk := strings.Repeat("中", maxToolOutput/3+4)
	tail := toolOutputTail(cjk)
	if !utf8.ValidString(tail) || len(tail)%3 != 0 || !strings.HasSuffix(cjk, tail) {
		t.Fatalf("cjk tail must start on a rune boundary and keep the end of the output: valid=%v len=%d", utf8.ValidString(tail), len(tail))
	}
}

// ---- from zz_r1b_rows_test.go ----

// U1 remainder (PR-R1b): a running tool row follows its streamed tail
// (tail-aligned like the legacy chat.FormatBody), alt+p freezes that view
// while the stream continues, ctrl+o opens the whole tail in a panel that
// follows the newest line, and ctrl+x / the row's abort segment cancel the run
// through the same CancelRun path as the double Esc interrupt.

// streamingToolBackend emits one bash tool call (t1) and holds the turn open
// until release or ctx cancellation, like the PR-R1 streaming test.
func streamingToolBackend(release chan struct{}, cancelled *atomic.Bool) *fakeBackend {
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallChunk,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100"`)},
		})
		req.OnEvent(provider.StreamEvent{
			Type: provider.StreamEventToolCallDone,
			Tool: provider.ToolCallDelta{ID: "t1", Name: "bash", Arguments: []byte(`{"command":"sleep 100"}`)},
		})
		select {
		case <-release:
		case <-ctx.Done():
			if cancelled != nil {
				cancelled.Store(true)
			}
			return ctx.Err()
		}
		req.OnEvent(provider.StreamEvent{
			Type:   provider.StreamEventToolResult,
			Tool:   provider.ToolCallDelta{ID: "t1", Name: "bash"},
			Result: "done\n",
		})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	return backend
}

// startStreamingTool drives a shell until tool t1 runs, expands its row and
// returns the shell.
func startStreamingTool(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, backend *fakeBackend, session string) *Shell {
	t.Helper()
	sh := New(Options{App: app, SessionName: session, Backend: backend})
	startRun(t, app) // cleanup is registered with the test
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "go")
	waitForUI(t, app, "running tool row", func() bool { return sh.newestRunningTool(nil) != nil })
	uiEval(t, app, func() bool {
		e := sh.newestRunningTool(nil)
		if e != nil {
			e.Tool.Expanded = true
			sh.refreshEntry(e)
		}
		return true
	})
	return sh
}

// streamLines feeds n numbered lines to tool t1 ("out-001" .. "out-NNN").
func streamLines(sh *Shell, n int) {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "out-%03d\n", i)
	}
	sh.ToolProgress("t1", "bash", b.String())
}

func TestTailTextToLinesKeepsNewestWrappedLines(t *testing.T) {
	if got, hidden := tailTextToLines("a\nb\nc\n", 40, 10); got != "a\nb\nc" || hidden != 0 {
		t.Fatalf("short text must pass through: %q hidden=%d", got, hidden)
	}
	got, hidden := tailTextToLines("1\n2\n3\n4\n5", 40, 3)
	if got != "3\n4\n5" || hidden != 2 {
		t.Fatalf("tail = %q hidden=%d, want the last 3 lines and 2 cut", got, hidden)
	}
	// Long lines wrap first; the budget counts wrapped lines.
	got, hidden = tailTextToLines(strings.Repeat("x", 30)+"\n"+"y", 10, 2)
	if got != "xxxxxxxxxx\ny" || hidden != 2 {
		t.Fatalf("wrapped tail = %q hidden=%d, want the last wrapped line of the long row plus y", got, hidden)
	}
	if got, _ := tailTextToLines("", 40, 10); got != "" {
		t.Fatalf("empty text = %q", got)
	}
	if got, _ := tailTextToLines("a\r\nb\r\n", 40, 10); got != "a\nb" {
		t.Fatalf("CRLF text = %q, want normalized lines", got)
	}
}

// (a) follow/pause: the expanded running row keeps the newest lines; alt+p
// freezes the view while Output keeps updating; alt+p again returns to the
// live tail.
func TestRunningRowFollowsTailAndPauses(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(release, nil), "tool-follow")

	streamLines(sh, 30)
	text := waitText(t, app, sim, "… 20 more lines")
	if !strings.Contains(text, "out-030") {
		t.Fatalf("the newest streamed line must be in view:\n%s", text)
	}
	if strings.Contains(text, "out-005") {
		t.Fatalf("the tail view must scroll the oldest lines out:\n%s", text)
	}
	// The row carries its affordance line (click targets for the same keys).
	for _, want := range []string{"⏸ pause", "⤢ full output", "✕ abort"} {
		if rowContaining(text, want) < 0 {
			t.Fatalf("the running row must show %q:\n%s", want, text)
		}
	}

	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "row paused", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused
	})
	text = waitText(t, app, sim, "▶ follow")
	if !strings.Contains(text, "paused") {
		t.Fatalf("a paused row must say so in its header:\n%s", text)
	}
	// The stream continues underneath; the view stays frozen.
	streamLines(sh, 40)
	waitForUI(t, app, "stream kept updating", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && strings.Contains(e.Tool.Output, "out-040")
	})
	text = uiText(t, app, sim)
	if strings.Contains(text, "out-040") || !strings.Contains(text, "out-030") {
		t.Fatalf("a paused row must keep the frozen tail while output continues:\n%s", text)
	}

	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	text = waitText(t, app, sim, "out-040")
	waitForUI(t, app, "row resumed", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && !e.Tool.Paused && e.Tool.PausedOutput == ""
	})
	if !strings.Contains(text, "… 30 more lines") || strings.Contains(text, "▶ follow") {
		t.Fatalf("resuming must return to the live tail and the pause segment:\n%s", text)
	}
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
}

// (b) ctrl+o opens the running tool's whole streamed tail in a panel that
// follows the newest line; Esc returns to the transcript; the result replaces
// the tail once the call ends.
func TestRunningToolOutputPanelFollowsAndCloses(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(release, nil), "tool-panel")

	streamLines(sh, 12)
	waitText(t, app, sim, "… 2 more lines") // the row keeps 10 of 12
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel open", func() bool { return sh.toolPanel != nil && sh.liveTopLayer() != nil })
	text := waitText(t, app, sim, "output (streaming)")
	for _, want := range []string{"out-001", "out-012", "esc close"} {
		if !strings.Contains(text, want) {
			t.Fatalf("the panel must show the whole tail (%q missing):\n%s", want, text)
		}
	}
	// Ctrl+O toggles the open panel closed and open again.
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel toggled closed", func() bool { return sh.toolPanel == nil })
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel toggled open", func() bool { return sh.toolPanel != nil && sh.toolOutputPanelIsTop() })
	// The panel follows the stream: the newest line arrives, the head scrolls out.
	streamLines(sh, 60)
	text = waitText(t, app, sim, "out-060")
	if strings.Contains(text, "out-001") {
		t.Fatalf("the panel follows the newest line, so the head must scroll out:\n%s", text)
	}
	// ...and it is the panel body that carries the stream, not the row behind it.
	body := uiEval(t, app, func() string {
		if sh.toolPanel == nil {
			return ""
		}
		return sh.toolPanel.body.Value
	})
	if !strings.Contains(body, "out-060") || !strings.Contains(body, "out-001") {
		t.Fatalf("the panel body must hold the whole streamed tail:\n%q", body)
	}
	// Esc returns to the transcript; the row survives and the composer has focus again.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.toolPanel == nil && sh.liveTopLayer() == nil })
	waitForUI(t, app, "focus returns to composer", func() bool { return app.Focused() == sh.composer.Node })
	if sh.newestRunningTool(nil) == nil {
		t.Fatalf("the running row must survive the panel")
	}
	// Reopened, the panel shows the result once the call ends and stops saying
	// it streams.
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel reopened", func() bool { return sh.toolPanel != nil })
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	text = waitText(t, app, sim, "done")
	if strings.Contains(text, "output (streaming)") || strings.Contains(text, "out-060") {
		t.Fatalf("a finished tool's panel shows the result, not the stale tail:\n%s", text)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed again", func() bool { return sh.toolPanel == nil })
	// Nothing running: ctrl+o says so instead of opening a layer.
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitText(t, app, sim, "No running tool")
	if sh.toolPanel != nil || sh.liveTopLayer() != nil {
		t.Fatalf("ctrl+o must not open the panel when no tool runs")
	}
}

// A pause does not outlive its call: whether the call finishes normally or the
// turn is abandoned, the row stops being paused and drops its snapshot.
func TestRunningRowPauseClearsWhenTheCallEnds(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(release, nil), "tool-pause-finish")
	streamLines(sh, 5)
	waitText(t, app, sim, "⏸ pause") // the pause affordance needs streamed output
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "row paused", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused && e.Tool.PausedOutput != ""
	})
	// Output that arrives after the pause is counted, not shown, in the actions
	// line (streamLines replaces the tail: 8 lines after a 5-line snapshot = +3).
	streamLines(sh, 8)
	waitText(t, app, sim, "+3 lines")
	if text := uiText(t, app, sim); strings.Contains(text, "out-008") {
		t.Fatalf("a paused row must not show the lines that arrived after the pause:\n%s", text)
	}
	close(release)
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })
	final := uiEval(t, app, func() ToolState {
		for _, e := range sh.entries {
			if e.Kind == EntryTool && e.Tool.ID == "t1" {
				return e.Tool
			}
		}
		return ToolState{}
	})
	if final.Running || final.Paused || final.PausedOutput != "" || final.Cancelled || final.Result != "done\n" {
		t.Fatalf("a finished call drops its pause and shows the result: %+v", final)
	}
	if text := uiText(t, app, sim); strings.Contains(text, "paused") || strings.Contains(text, "+3 lines") {
		t.Fatalf("a finished row shows no pause marker:\n%s", text)
	}
}

// The "+N lines" sign must hold on the payloads the shipped producer emits.
// Every production registry wires RunCommand with a JobManager, so the TUI's
// run_command streams through the job path: a 5-line window per 300 ms poll
// plus the final window, so a 300-line command arrives as ~11 windows of at
// most 4 newlines each; counting the windows would read at most +4 however
// long the stream. The producer reports its cumulative line count next to
// every window (tool.ToolProgressLinesFunc), and the row prefers it. Captured
// from the real RunCommand on its production wiring and replayed through
// ApplyToolProgress with alt+p at the halfway window, the sign must read
// exactly the lines that arrived after the pause.
func TestPausedRowCountsLinesFromRealRunCommandPayloads(t *testing.T) {
	type emit struct {
		text  string
		lines int
	}
	var emits []emit
	ctx := context.WithValue(context.Background(), toolpkg.ToolProgressKey{}, toolpkg.ToolProgressFunc(
		func(_, _, output string) { emits = append(emits, emit{text: output}) },
	))
	ctx = context.WithValue(ctx, toolpkg.ToolProgressLinesKey{}, toolpkg.ToolProgressLinesFunc(
		func(_ string, n int) {
			// The count follows its window; a count without one still records.
			if len(emits) > 0 && emits[len(emits)-1].lines == 0 {
				emits[len(emits)-1].lines = n
				return
			}
			emits = append(emits, emit{lines: n})
		},
	))
	// Production wiring: the registry's RunCommand always carries a
	// JobManager (builtin.go via interactive_core.go); without one the tool
	// would take the cmd.Run() streaming branch the TUI never uses.
	dir := t.TempDir()
	rc := toolpkg.RunCommand{WorkingDir: dir, JobManager: toolpkg.NewCommandJobManager(dir)}
	started := time.Now()
	// The producer is this test binary re-run as the line emitter
	// (zz_line_emitter_helper_test.go) through the production shell runner:
	// 300 lines at 10 ms each, the cadence the bash `for i in $(seq ...)`
	// loop used to provide - which the PowerShell runner on Windows cannot
	// parse (parse error -> IsError before the first window). PowerShell
	// needs the call operator in front of a quoted path.
	emitCmd := fmt.Sprintf("'%s' '-test.run=^TestHelperEmitLines$' -- %d %s", os.Args[0], lineEmitterLines, lineEmitterInterval)
	if runtime.GOOS == "windows" {
		emitCmd = "& " + emitCmd
	}
	input, err := json.Marshal(map[string]any{"command": emitCmd, "timeout": 60})
	if err != nil {
		t.Fatalf("marshal run_command input: %v", err)
	}
	res, err := rc.Execute(ctx, input)
	if err != nil {
		t.Fatalf("run_command: %v", err)
	}
	if res.IsError {
		t.Fatalf("run_command failed: %s", res.Content)
	}
	// Producer contract: one window per 300 ms poll plus the final one, at
	// most 5 lines each, carrying a monotonically growing cumulative count
	// that ends at the stream's length. The expected count follows the measured
	// duration (a loaded machine stretches the 10 ms sleeps), not a fixed range.
	elapsed := time.Since(started)
	expect := int(elapsed/(300*time.Millisecond)) + 2
	if n := len(emits); n < expect-2 || n > expect+3 {
		t.Fatalf("a 300-line command at 10 ms per line (%s) must emit ~%d windows, got %d", elapsed, expect, n)
	}
	for i, e := range emits {
		if e.text == "" || e.lines <= 0 {
			t.Fatalf("window %d must carry text and count: %+v", i, e)
		}
		if n := strings.Count(e.text, "\n"); n > 4 {
			t.Fatalf("window %d carries %d newlines, want a 5-line window at most", i, n)
		}
		if i > 0 && e.lines < emits[i-1].lines {
			t.Fatalf("window %d count %d is below the previous %d", i, e.lines, emits[i-1].lines)
		}
	}
	if last := emits[len(emits)-1].lines; last != 300 {
		t.Fatalf("final cumulative count = %d, want 300", last)
	}
	// The production path ends with the job's completion window.
	if final := emits[len(emits)-1]; !strings.HasPrefix(final.text, "[completed] ") || !strings.Contains(final.text, "line-300") {
		t.Fatalf("final window = %q, want the completed-prefixed tail showing line-300", final.text)
	}

	// Replay into the row the way the coalescer delivers updates (UI thread).
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-pause-replay")
	half := len(emits) / 2
	uiEval(t, app, func() bool {
		for i := 0; i < half; i++ {
			sh.ApplyToolProgress("t1", "bash", emits[i].text, emits[i].lines)
		}
		return true
	})
	waitText(t, app, sim, "⏸ pause") // the pause affordance needs streamed output
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "row paused", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused && e.Tool.PausedLines == emits[half-1].lines
	})
	uiEval(t, app, func() bool {
		for i := half; i < len(emits); i++ {
			sh.ApplyToolProgress("t1", "bash", emits[i].text, emits[i].lines)
		}
		return true
	})
	want := 300 - emits[half-1].lines
	if want < 100 {
		t.Fatalf("the replay leaves only %d lines after the pause; want a long tail", want)
	}
	waitText(t, app, sim, fmt.Sprintf("+%d lines", want))
	e := sh.newestRunningTool(nil)
	if e.Tool.OutputLines != 300 || e.Tool.PausedLines != emits[half-1].lines {
		t.Fatalf("OutputLines=%d PausedLines=%d, want 300 and %d", e.Tool.OutputLines, e.Tool.PausedLines, emits[half-1].lines)
	}
	if got := len(e.Tool.Output); got > maxToolOutput {
		t.Fatalf("the row keeps the capped tail: %d bytes", got)
	}
	// Window-only payloads (a producer without the count) still fall back to
	// counting the window, so a plain producer's sign stays small but true.
	uiEval(t, app, func() bool {
		sh.ApplyToolProgress("t1", "bash", "[...] x\ny", 0)
		return true
	})
	if got := uiEval(t, app, func() int { return sh.newestRunningTool(nil).Tool.OutputLines }); got != 1 {
		t.Fatalf("a payload without a count is counted itself: OutputLines=%d, want 1", got)
	}
	// Resuming (▶ follow) clears the pause snapshot together with its line
	// count: a resumed row never reports lines since a pause that is gone.
	type followState struct {
		paused       bool
		pausedLines  int
		pausedOutput string
	}
	state := uiEval(t, app, func() followState {
		e := sh.newestRunningTool(nil)
		sh.setToolFollow(e, true)
		return followState{paused: e.Tool.Paused, pausedLines: e.Tool.PausedLines, pausedOutput: e.Tool.PausedOutput}
	})
	if state.paused || state.pausedLines != 0 || state.pausedOutput != "" {
		t.Fatalf("resume must clear the pause and its count: %+v", state)
	}
}

// (c) inline abort: ctrl+x and the row's abort segment cancel the run through
// CancelRun - the same path and the same end state as the double Esc
// interrupt: the row ends cancelled, never successful.
func TestRunningRowAbortCancelsLikeInterrupt(t *testing.T) {
	cases := []struct {
		name  string
		abort func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, app *opentui.App)
	}{
		{"ctrl+x", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, _ *opentui.App) {
			sim.InjectKey(tcell.KeyCtrlX, 0, 0)
		}},
		{"esc esc (legacy interrupt)", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, _ *opentui.App) {
			sim.InjectKey(tcell.KeyEsc, 0, 0)
			sim.InjectKey(tcell.KeyEsc, 0, 0)
		}},
		{"click abort segment", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, app *opentui.App) {
			row := settledRowContaining(t, app, sim, "✕ abort")
			// screenText is one rune per cell and the segments carry multi-byte
			// glyphs, so the column is a rune count, not a byte offset.
			line := strings.Split(uiText(t, app, sim), "\n")[row]
			clickCell(t, sim, utf8.RuneCountInString(line[:strings.Index(line, "abort")])+2, row)
		}},
		{"ctrl+x with the output panel open", func(t *testing.T, sh *Shell, sim tcell.SimulationScreen, app *opentui.App) {
			sim.InjectKey(tcell.KeyCtrlO, 0, 0)
			waitForUI(t, app, "panel open", func() bool { return sh.toolPanel != nil && sh.toolOutputPanelIsTop() })
			sim.InjectKey(tcell.KeyCtrlX, 0, 0)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sim := newSim(t, 110, 40)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			var cancelled atomic.Bool
			sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), &cancelled), "tool-abort")
			streamLines(sh, 5)
			waitText(t, app, sim, "⏸ pause") // the pause affordance needs streamed output
			// A paused row is abandoned too: its snapshot must not survive the cancel.
			sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
			waitForUI(t, app, "row paused", func() bool {
				e := sh.newestRunningTool(nil)
				return e != nil && e.Tool.Paused
			})

			c.abort(t, sh, sim, app)
			// The flag the backend goroutine sets is the proof the context was
			// cancelled; read it only after it is set (no cross-goroutine race).
			waitForUI(t, app, "backend context cancelled through CancelRun", func() bool { return sh.cancelRequested && cancelled.Load() })
			waitForUI(t, app, "turn cancelled", func() bool { return !sh.running })
			final := uiEval(t, app, func() ToolState {
				for _, e := range sh.entries {
					if e.Kind == EntryTool && e.Tool.ID == "t1" {
						return e.Tool
					}
				}
				return ToolState{}
			})
			if final.Running || !final.Cancelled || final.IsError || final.Result != "" {
				t.Fatalf("the aborted row must end cancelled like an interrupt: %+v", final)
			}
			if final.Paused || final.PausedOutput != "" {
				t.Fatalf("the abandonment must clear the pause snapshot: %+v", final)
			}
			if final.Duration <= 0 {
				t.Fatalf("the aborted row freezes its duration: %+v", final)
			}
			if sh.toolPanel != nil {
				t.Fatalf("the output panel must not outlive the aborted run")
			}
		})
	}
	// With nothing running the key says so instead of touching anything.
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim})
	sh := New(Options{App: app, SessionName: "tool-abort-idle", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	sim.InjectKey(tcell.KeyCtrlX, 0, 0)
	waitText(t, app, sim, "No running tool to abort")
	if sh.cancelRequested || sh.running {
		t.Fatalf("ctrl+x with no running tool must not request a cancel")
	}
}

// A cancel requested from off the UI thread (relay, IM adapter) ends the turn
// through the same abandonment loop: the open panel stops saying it streams.
func TestRunningToolOutputPanelReflectsCancel(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-panel-cancel")
	streamLines(sh, 5)
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitText(t, app, sim, "output (streaming)")
	sh.CancelRunExternal()
	waitForUI(t, app, "turn cancelled", func() bool { return !sh.running })
	text := waitText(t, app, sim, "cancelled")
	if strings.Contains(text, "output (streaming)") {
		t.Fatalf("the panel must reflect the cancelled run, not a stale stream:\n%s", text)
	}
	hint := uiEval(t, app, func() string {
		if sh.toolPanel == nil {
			return ""
		}
		return sh.toolPanel.hint.Value
	})
	if hint != sh.trUI("esc close") {
		t.Fatalf("a finished run's panel drops the follow hint: %q", hint)
	}
}

// Behind a foreign layer the running-tool keys say so instead of silently
// doing nothing; once the layer is gone they act again.
func TestRunningToolKeysRespectOpenLayers(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-keys-layers")
	streamLines(sh, 5)
	waitText(t, app, sim, "⏸ pause")                 // the pause affordance needs streamed output
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModCtrl) // the command palette
	waitText(t, app, sim, "Commands")
	before := uiEval(t, app, func() int { return len(sh.toastHistorySnapshot()) })
	// Each key must say so for itself: the on-screen text alone could be the
	// first toast still living (3 s), so wait for the history to grow per key.
	want := before
	for _, key := range []struct {
		name  string
		press func()
	}{
		{"ctrl+x", func() { sim.InjectKey(tcell.KeyCtrlX, 0, 0) }},
		{"ctrl+o", func() { sim.InjectKey(tcell.KeyCtrlO, 0, 0) }},
		{"alt+p", func() { sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt) }},
	} {
		key.press()
		want++
		wantNow := want
		waitForUI(t, app, key.name+" said so", func() bool { return len(sh.toastHistorySnapshot()) >= wantNow })
	}
	waitText(t, app, sim, "Close the dialog first")
	records := uiEval(t, app, func() []toastRecord { return sh.toastHistorySnapshot() })
	if len(records) != before+3 {
		t.Fatalf("toast history = %d records, want %d (one per key)", len(records), before+3)
	}
	for _, rec := range records[:3] {
		if rec.Message != sh.trUI("Close the dialog first") {
			t.Fatalf("toast = %q, want the close-the-dialog notice", rec.Message)
		}
	}
	if sh.cancelRequested || sh.toolPanel != nil {
		t.Fatalf("the keys must not act behind the palette: cancel=%v panel=%v", sh.cancelRequested, sh.toolPanel != nil)
	}
	if e := sh.newestRunningTool(nil); e == nil || e.Tool.Paused {
		t.Fatalf("alt+p must not pause the row behind the palette: %+v", e)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitNoText(t, app, sim, "Commands")
	sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt)
	waitForUI(t, app, "alt+p pauses once the layer is gone", func() bool {
		e := sh.newestRunningTool(nil)
		return e != nil && e.Tool.Paused
	})
}

// A pending approval stacked over the output panel wins over every running-tool
// key: the keys say so and the panel stays as it was.
func TestRunningToolKeysUnderApprovalKeepThePanel(t *testing.T) {
	sim := newSim(t, 110, 40)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := startStreamingTool(t, app, sim, streamingToolBackend(make(chan struct{}), nil), "tool-keys-approval")
	streamLines(sh, 5)
	sim.InjectKey(tcell.KeyCtrlO, 0, 0)
	waitForUI(t, app, "panel open", func() bool { return sh.toolPanel != nil && sh.toolOutputPanelIsTop() })
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-1", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval stacked over the panel", func() bool { return sh.approval != nil && !sh.toolOutputPanelIsTop() })
	want := uiEval(t, app, func() int { return len(sh.toastHistorySnapshot()) })
	for _, press := range []func(){
		func() { sim.InjectKey(tcell.KeyCtrlO, 0, 0) },
		func() { sim.InjectKey(tcell.KeyCtrlX, 0, 0) },
		func() { sim.InjectKey(tcell.KeyRune, 'p', tcell.ModAlt) },
	} {
		press()
		want++
		wantNow := want
		waitForUI(t, app, "the key said so under the approval", func() bool { return len(sh.toastHistorySnapshot()) >= wantNow })
	}
	waitText(t, app, sim, "Close the dialog first")
	if sh.toolPanel == nil || sh.cancelRequested {
		t.Fatalf("the approval must win over the keys: panel=%v cancel=%v", sh.toolPanel != nil, sh.cancelRequested)
	}
	if e := sh.newestRunningTool(nil); e == nil || e.Tool.Paused {
		t.Fatalf("alt+p must not pause the row under the approval: %+v", e)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0) // esc later: the approval goes, the panel stays
	waitForUI(t, app, "approval dismissed", func() bool { return sh.approval == nil })
	if sh.toolPanel == nil {
		t.Fatalf("the panel must survive the approval")
	}
	// The approval itself wins even when it is not the top layer: a pending
	// approval with nothing stacked over it still makes the keys say so.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.toolPanel == nil && sh.liveTopLayer() == nil })
	uiEval(t, app, func() bool { sh.approval = &approvalState{}; return true })
	want = uiEval(t, app, func() int { return len(sh.toastHistorySnapshot()) })
	for _, press := range []func(){
		func() { sim.InjectKey(tcell.KeyCtrlO, 0, 0) },
		func() { sim.InjectKey(tcell.KeyCtrlX, 0, 0) },
	} {
		press()
		want++
		wantNow := want
		waitForUI(t, app, "the key said so under the bare approval", func() bool { return len(sh.toastHistorySnapshot()) >= wantNow })
	}
	if sh.toolPanel != nil || sh.cancelRequested {
		t.Fatalf("a pending approval must win over the keys: panel=%v cancel=%v", sh.toolPanel != nil, sh.cancelRequested)
	}
	uiEval(t, app, func() bool { sh.approval = nil; return true })
}

// ---- from zz_system_markdown_test.go ----

// Free-text system rows render as markdown in the muted system tone (owner
// addendum, 2026-12-25): the autopilot end-of-run summary, turn digests, skill
// previews and verification lines may carry lists, fenced code and links.
// Transient notices (appendSystemNotice) stay plain status lines. The
// autopilot summary arrives as a StreamEventSystem with SystemRich set
// (internal/agent chat_response_processing.go / agent_autopilot.go); until
// this change the TUI filed every system event as a notice, so the summary
// was flattened to plain text and the next status line rewrote it in place.

// autopilotSummaryFixture is shaped like the strategist's completion message:
// the bracketed verdict, then the summary the model wrote.
const autopilotSummaryFixture = "[Strategist: goal achieved - autopilot complete.] Summary:\n\n" +
	"- shipped `entry.go`\n" +
	"- ran the tests\n\n" +
	"```go\nfmt.Println(1)\n```\n\n" +
	"See [the notes](https://example.com/a/very/long/url/that/wraps/around/at/narrow/widths)."

// TestAutopilotSummarySystemRowRendersMarkdown drives the real flow: a backend
// run emits the autopilot summary (SystemRich), then an assistant text, then
// a plain status notice. The summary must land as a durable EntrySystem row
// (not a notice) that renders through the markdown widget - bullets and the
// code gutter on screen, no link URL, the next row exactly one blank row
// below - and the later status notice must neither overwrite it nor turn it
// into a notice. Mutations: render EntrySystem with widgets.NewText -> RED
// (URL leaks, measure mismatch); file rich events as notices -> RED (the
// summary row disappears into the status line).
func TestAutopilotSummarySystemRowRendersMarkdown(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	backend.runFn = func(_ context.Context, _ string, req TurnRequest) error {
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: autopilotSummaryFixture, SystemRich: true})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "AFTER-SUMMARY"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventSystem, Text: "STATUS-LINE-MARK"})
		return nil
	}
	sh := New(Options{App: app, SessionName: "system-markdown", Backend: backend})
	startRun(t, app)
	resizeAfterRun(t, app, sim, 120, 30)
	uiEval(t, app, func() bool { sh.Submit("go"); return true })
	screen := waitText(t, app, sim, "STATUS-LINE-MARK")
	for _, want := range []string{"• shipped entry.go", "• ran the tests", "1 fmt.Println(1)", "the notes."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("summary row missing rendered %q:\n%s", want, screen)
		}
	}
	for _, raw := range []string{"https://example.com", "```", "- `entry.go`", "[the notes]"} {
		if strings.Contains(screen, raw) {
			t.Fatalf("summary row leaked raw markdown %q:\n%s", raw, screen)
		}
	}
	if last, next := rowContaining(screen, "the notes."), rowContaining(screen, "AFTER-SUMMARY"); last < 0 || next-last != 2 {
		t.Fatalf("row after the summary starts at %d, summary's last line at %d (want one blank row between):\n%s", next, last, screen)
	}
	summary := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySystem && e.Text == autopilotSummaryFixture {
				return i
			}
		}
		return -1
	})
	if summary < 0 {
		t.Fatalf("no system row carries the autopilot summary:\n%s", screen)
	}
	if e := sh.entries[summary]; e.notice || !e.Done {
		t.Fatalf("autopilot summary filed as notice=%v done=%v, want a durable row", e.notice, e.Done)
	}
	if e := sh.entries[summary]; sh.systemStatusEntry == e {
		t.Fatal("autopilot summary is the rewritable status notice")
	}
	// The body is the markdown widget in the muted tone: it measures as
	// widgets.MarkdownHeight with the muted options, not the wrap height.
	m := measureEntryBody(t, app, sh, summary, 60)
	if !m.ok {
		t.Fatal("summary row body has no measure function")
	}
	wantMD := widgets.MarkdownHeight(autopilotSummaryFixture, m.width, sh.mutedMarkdownOpts(autopilotSummaryFixture))
	if m.height != wantMD {
		t.Fatalf("summary body measures %d at width %d, want markdown height %d (wrap %d)", m.height, m.width, wantMD, wrappedHeight(autopilotSummaryFixture, m.width, textutil.WrapWord))
	}
	if m.height == wrappedHeight(autopilotSummaryFixture, m.width, textutil.WrapWord) {
		t.Fatalf("fixture does not discriminate at width %d", m.width)
	}
	// Durable rows reach the transcript tail (late joiners / mobile share).
	if item, ok := transcriptTailItem(sh.entries[summary]); !ok || item.Role != "system" || item.Text != strings.TrimSpace(autopilotSummaryFixture) {
		t.Fatalf("summary transcript tail item = %+v ok=%v, want the raw system text", item, ok)
	}
	// The later status notice is its own plain row after the assistant text,
	// and did not rewrite the summary.
	notice := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySystem && e.Text == "STATUS-LINE-MARK" {
				return i
			}
		}
		return -1
	})
	if notice < 0 || !sh.entries[notice].notice {
		t.Fatalf("status notice row = %d notice=%v, want a plain notice row", notice, sh.entries[notice].notice)
	}
	if got := sh.entryBodyHeight(sh.entries[notice], 40); got != wrappedHeight("STATUS-LINE-MARK", 40, textutil.WrapWord) {
		t.Fatalf("plain notice height = %d, want the wrap height", got)
	}
	// Restored history renders the same: a system message of the same text
	// (entryFromMessage's default branch) is a durable row with the same
	// height at every width.
	uiEval(t, app, func() bool { sh.AppendMessage(Message{Role: "system", Text: autopilotSummaryFixture}); return true })
	restored := uiEval(t, app, func() int {
		for i := len(sh.entries) - 1; i >= 0; i-- {
			if sh.entries[i].Kind == EntrySystem && sh.entries[i].Text == autopilotSummaryFixture && i != summary {
				return i
			}
		}
		return -1
	})
	if restored < 0 || sh.entries[restored].notice {
		t.Fatalf("restored summary row = %d notice=%v", restored, sh.entries[restored].notice)
	}
	for _, cw := range []int{20, 40, 90} {
		a, b := sh.entryBodyHeight(sh.entries[summary], cw), sh.entryBodyHeight(sh.entries[restored], cw)
		want := sh.markdownHeightWithTablesOpts(autopilotSummaryFixture, cw, sh.mutedMarkdownOpts)
		if a != want || b != want {
			t.Fatalf("width %d: live summary height %d, restored %d, want markdown height %d", cw, a, b, want)
		}
	}
}

// TestPlainSystemNoticeStaysPlain pins the other half of the rule: a
// transient notice is a plain text row measured as word-wrapped lines, even
// when its text carries markdown - a block construct (a list marker on the
// second line: the markdown model would set the item off with a blank row and
// a bullet glyph) or inline markers (the markdown model strips them, so at a
// width where the markers are the overflow it wraps one row less). Both the
// height model and the drawn widget are checked at widths where the plain and
// the markdown heights differ, and the screen shows the raw words on
// consecutive rows. Mutations: render notices as markdown (height + draw) ->
// RED for both fixtures at the widget measure, the height model and the screen.
func TestPlainSystemNoticeStaysPlain(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "system-notice-plain", Backend: &fakeBackend{}})
	startRun(t, app)
	cases := []struct {
		name   string
		notice string
		lines  []string // the raw lines as the screen must show them, in order
		widths []int
	}{
		{"block construct", "Reconnecting\u2026\n- attempt one",
			[]string{"Reconnecting\u2026", "- attempt one"}, []int{20, 40, 60}},
		{"inline markers", "Reconnecting\u2026 2/5 *attempt* with `code` and _underscores_",
			[]string{"*attempt*", "`code`"}, []int{20}},
	}
	for _, tc := range cases {
		idx := uiEval(t, app, func() int {
			sh.appendSystemNotice(tc.notice)
			return sh.entryIndex(sh.systemStatusEntry)
		})
		if idx < 0 || !sh.entries[idx].notice {
			t.Fatalf("%s: notice row = %d", tc.name, idx)
		}
		for _, w := range tc.widths {
			want := wrappedHeight(tc.notice, w, textutil.WrapWord)
			if md := sh.markdownHeightWithTablesOpts(tc.notice, w, sh.mutedMarkdownOpts); md == want {
				t.Fatalf("%s: width %d does not discriminate (plain and markdown both %d)", tc.name, w, want)
			}
			if got := sh.entryBodyHeight(sh.entries[idx], w); got != want {
				t.Fatalf("%s: notice height model = %d at %d, want the wrap height %d", tc.name, got, w, want)
			}
			m := measureEntryBody(t, app, sh, idx, w)
			if !m.ok {
				t.Fatalf("%s: notice row body has no measure function", tc.name)
			}
			if want := wrappedHeight(tc.notice, m.width, textutil.WrapWord); m.height != want {
				t.Fatalf("%s: notice body measures %d at %d, want the wrap height %d", tc.name, m.height, m.width, want)
			}
		}
		screen := waitText(t, app, sim, tc.lines[len(tc.lines)-1])
		prev := -1
		for _, line := range tc.lines {
			row := rowContaining(screen, line)
			if row < 0 {
				t.Fatalf("%s: notice line %q not on screen:\n%s", tc.name, line, screen)
			}
			if prev >= 0 && row != prev+1 {
				t.Fatalf("%s: notice line %q at row %d, previous at %d (want consecutive rows):\n%s", tc.name, line, row, prev, screen)
			}
			prev = row
		}
	}
	// A rewrite in place keeps the plain model.
	idx := uiEval(t, app, func() int {
		sh.appendSystemNotice("Reconnected")
		return sh.entryIndex(sh.systemStatusEntry)
	})
	if got := sh.entryBodyHeight(sh.entries[idx], 40); sh.entries[idx].Text != "Reconnected" || got != 1 {
		t.Fatalf("rewritten notice text=%q height=%d", sh.entries[idx].Text, got)
	}
}

// TestSystemRowHeightFollowsMarkdownAtWidths: a durable system row's height
// model equals the markdown height (muted options) at every width, differs
// from the wrap height, and shrinks as the width grows. Mutations: measure
// with wrappedHeight -> RED at every width.
func TestSystemRowHeightFollowsMarkdownAtWidths(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "system-markdown-widths", Backend: &fakeBackend{},
		Messages: []Message{{Role: "system", Text: autopilotSummaryFixture}}})
	startRun(t, app)
	idx := uiEval(t, app, func() int {
		for i, e := range sh.entries {
			if e.Kind == EntrySystem && e.Text == autopilotSummaryFixture {
				return i
			}
		}
		return -1
	})
	if idx < 0 || sh.entries[idx].notice {
		t.Fatalf("restored system row = %d", idx)
	}
	first, prev := 0, 0
	for _, cw := range []int{20, 30, 40, 90} {
		want := sh.markdownHeightWithTablesOpts(autopilotSummaryFixture, cw, sh.mutedMarkdownOpts)
		wrap := wrappedHeight(autopilotSummaryFixture, cw, textutil.WrapWord)
		got := sh.entryBodyHeight(sh.entries[idx], cw)
		if got != want {
			t.Fatalf("entryBodyHeight(%d) = %d, want markdown height %d", cw, got, want)
		}
		if got == wrap {
			t.Fatalf("width %d does not discriminate: both heights %d", cw, wrap)
		}
		if prev != 0 && got > prev {
			t.Fatalf("height grew with width: %d at %d after %d", got, cw, prev)
		}
		if first == 0 {
			first = got
		}
		prev = got
		m := measureEntryBody(t, app, sh, idx, cw)
		if !m.ok || m.height != widgets.MarkdownHeight(autopilotSummaryFixture, m.width, sh.mutedMarkdownOpts(autopilotSummaryFixture)) {
			t.Fatalf("width %d: system body is not the markdown widget: %+v", cw, m)
		}
	}
	if prev >= first {
		t.Fatalf("heights %d -> %d: the narrow width did not wrap more", first, prev)
	}
}
