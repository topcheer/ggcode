package tui2

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"
)

// registerWaitingFlow registers a login flow the way mcpOAuthStart does, minus
// the goroutine, so a test can drive the flow's transitions itself. The ctx is
// the one cancel ends; the test must cancel it (t.Cleanup) when it is done.
func registerWaitingFlow(t *testing.T, sh *Shell, name string) (*mcpOAuthFlow, context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	fl := &mcpOAuthFlow{cancel: cancel, state: mcpOAuthWaiting, startedAt: time.Now()}
	if sh.mcpOAuth == nil {
		sh.mcpOAuth = map[string]*mcpOAuthFlow{}
	}
	sh.mcpOAuth[name] = fl
	t.Cleanup(cancel)
	return fl, ctx
}

func lastToastMessage(sh *Shell) string {
	records := sh.toastHistorySnapshot()
	if len(records) == 0 {
		return ""
	}
	return records[0].Message
}

// A4 (#6224 review): `l` on an authorized flow was a dead key. When the
// post-save reconnect is refused and the host still reports OAuthRequired, the
// banner stays "authorized · reconnecting..." - `l` now restarts the login
// like it does for an expired one. Once the server no longer asks for a login
// the key stays silent.
func TestMCPOAuthLoginKeyRestartsAuthorizedFlowWhenServerStillRequiresAuth(t *testing.T) {
	cases := []struct {
		name         string
		info         MCPInfo
		wantRestarts int32
	}{
		{"still OAuth-required: l restarts", MCPInfo{Name: "srv", Transport: "http", OAuthRequired: true, Pending: true}, 1},
		{"not asking for a login: l stays silent", MCPInfo{Name: "srv", Transport: "http", Pending: true}, 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 100, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			var calls atomic.Int32
			sh := New(Options{
				App: app, SessionName: "mcp-oauth-restart", Backend: &fakeBackend{},
				MCPProvider: func() []MCPInfo { return []MCPInfo{tc.info} },
				OnMCPOAuthLogin: func(ctx context.Context, _ string, _ func(MCPOAuthPrompt)) error {
					calls.Add(1)
					<-ctx.Done() // a login that waits for the panel
					return ctx.Err()
				},
			})
			stop := startRun(t, app)
			defer stop()
			uiEval(t, app, func() bool { sh.OpenMCP(); return true })
			waitForUI(t, app, "/mcp open", func() bool { return sh.liveTopLayer() != nil })
			t.Cleanup(func() { sh.mcpOAuthCancelAll() })

			// The login succeeded; the server is still parked. (mcpOAuthFinished
			// releases the finished flow's ctx itself, so the restart is pinned
			// by the flow object and the login call, not by the old ctx.)
			fl, _ := registerWaitingFlow(t, sh, "srv")
			uiEval(t, app, func() bool { sh.mcpOAuthFinished("srv", fl, nil); return true })
			if fl.state != mcpOAuthAuthorized {
				t.Fatalf("precondition: state = %q, want authorized", fl.state)
			}
			if got := lastToastMessage(sh); !strings.Contains(got, "authenticated successfully") {
				t.Fatalf("precondition: toast = %q", got)
			}
			toastsBefore := len(sh.toastHistorySnapshot())

			uiEval(t, app, func() bool { sh.mcpOAuthLoginKey("srv"); return true })
			if tc.wantRestarts == 0 {
				if n := calls.Load(); n != 0 {
					t.Fatalf("login calls = %d, want 0: a connected server has nothing to log in to", n)
				}
				if got := sh.mcpOAuth["srv"]; got != fl || fl.state != mcpOAuthAuthorized {
					t.Fatalf("flow = %+v, want the authorized flow untouched", got)
				}
				if n := len(sh.toastHistorySnapshot()); n != toastsBefore {
					t.Fatalf("a silent key toasted %q", lastToastMessage(sh))
				}
				return
			}
			waitForUI(t, app, "the restarted login to start", func() bool { return calls.Load() == 1 })
			got := sh.mcpOAuth["srv"]
			if got == nil || got == fl {
				t.Fatalf("flow = %p, want a fresh flow (old %p)", got, fl)
			}
			if got.state != mcpOAuthWaiting {
				t.Fatalf("state = %q, want waiting", got.state)
			}
			if n := len(sh.toastHistorySnapshot()); n != toastsBefore {
				t.Fatalf("the restart toasted %q; the new flow's own status line is enough", lastToastMessage(sh))
			}
		})
	}
}

// A5 (#6224 review): OpenMCPForm closes the panel with the keep flag so a
// login survives the edit round trip. When the server is not found the form
// does not open and nothing reopens the panel - the kept flows used to keep
// polling with no panel to cancel or show them. They are now cancelled like a
// plain panel close would have; the existing-server round trip keeps them.
func TestOpenMCPFormMissingServerCancelsKeptFlows(t *testing.T) {
	cases := []struct {
		name          string
		edit          string
		wantCancelled bool
	}{
		{"missing server: the kept flows end", "ghost", true},
		{"existing server: the keep-flag contract holds", "srv", false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 100, 30)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			cancelled := make(chan struct{}, 1)
			sh := New(Options{
				App: app, SessionName: "mcp-oauth-form", Backend: &fakeBackend{},
				MCPProvider: func() []MCPInfo {
					return []MCPInfo{{Name: "srv", Transport: "http", OAuthRequired: true}}
				},
				MCPConfigProvider: func() []MCPServerConfigInfo {
					return []MCPServerConfigInfo{{Name: "srv", Type: "http", URL: "http://127.0.0.1:1/mcp"}}
				},
				OnMCPSave: func(MCPServerConfigInfo) error { return nil },
				OnMCPOAuthLogin: func(ctx context.Context, _ string, _ func(MCPOAuthPrompt)) error {
					<-ctx.Done() // the device poll, from the panel's point of view
					select {
					case cancelled <- struct{}{}:
					default:
					}
					return ctx.Err()
				},
			})
			stop := startRun(t, app)
			defer stop()
			uiEval(t, app, func() bool { sh.OpenMCP(); return true })
			waitForUI(t, app, "/mcp open", func() bool { return sh.liveTopLayer() != nil })
			uiEval(t, app, func() bool { sh.mcpOAuthStart("srv"); return true })
			waitForUI(t, app, "the login to start", func() bool { return sh.mcpOAuth["srv"] != nil })
			t.Cleanup(func() { sh.mcpOAuthCancelAll() })

			uiEval(t, app, func() bool { sh.OpenMCPForm(tc.edit); return true })
			if !tc.wantCancelled {
				// The form opened on top of the closed panel; the flow and its
				// ctx live on until the form closes and the panel reopens.
				select {
				case <-cancelled:
					t.Fatal("the edit round trip cancelled a kept flow")
				case <-time.After(300 * time.Millisecond):
				}
				if sh.mcpForm == nil {
					t.Fatal("the edit form did not open")
				}
				if fl := sh.mcpOAuth["srv"]; fl == nil || fl.state != mcpOAuthWaiting {
					t.Fatalf("flow = %+v, want the waiting flow kept", fl)
				}
				uiEval(t, app, func() bool { sh.mcpForm.dlg.Close(); return true })
				waitForUI(t, app, "the panel to reopen", func() bool { return sh.mcpPanel != nil })
				return
			}
			select {
			case <-cancelled:
			case <-time.After(2 * time.Second):
				t.Fatal("the kept flow kept polling with no panel to cancel it")
			}
			waitForUI(t, app, "the flows to be forgotten", func() bool { return len(sh.mcpOAuth) == 0 })
			if sh.mcpForm != nil {
				t.Fatal("a form for a missing server must not open")
			}
			if sh.mcpPanel != nil {
				t.Fatal("the panel must stay closed: the form was the reason it closed")
			}
			if got := lastToastMessage(sh); got != "MCP server not found" {
				t.Fatalf("toast = %q, want the missing-server notice", got)
			}
		})
	}
}

// #6228 review: the missing-server notice goes through trUI.
func TestOpenMCPFormMissingServerToastLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-oauth-form-zh", Backend: &fakeBackend{}, Language: "zh",
		MCPProvider: func() []MCPInfo {
			return []MCPInfo{{Name: "srv", Transport: "http"}}
		},
		MCPConfigProvider: func() []MCPServerConfigInfo {
			return []MCPServerConfigInfo{{Name: "srv", Type: "http", URL: "http://127.0.0.1:1/mcp"}}
		},
		OnMCPSave: func(MCPServerConfigInfo) error { return nil },
	})
	stop := startRun(t, app)
	defer stop()
	uiEval(t, app, func() bool { sh.OpenMCPForm("ghost"); return true })
	waitForUI(t, app, "the missing-server toast", func() bool { return lastToastMessage(sh) != "" })
	if got := lastToastMessage(sh); got != "未找到 MCP 服务器" {
		t.Fatalf("toast = %q, want the zh missing-server notice", got)
	}
}

// A2 on the finished path (#6224 review): the host's expired text lands the
// flow in its expired state (the `l` retry) with no endpoint in the status
// line or the toast; a cancelled login never reads as expired - on a live
// flow it is a plain failure, and after the panel close dropped the flows the
// late result is a no-op. A1: the generic login-failure text reaches the
// status line and the toast verbatim, with nothing appended.
func TestMCPOAuthFinishedExpiredTextAndCancelledError(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-oauth-finished", Backend: &fakeBackend{},
		MCPProvider: func() []MCPInfo { return []MCPInfo{{Name: "srv", Transport: "http", OAuthRequired: true}} },
	})
	stop := startRun(t, app)
	defer stop()

	finish := func(err error) *mcpOAuthFlow {
		t.Helper()
		fl, _ := registerWaitingFlow(t, sh, "srv")
		uiEval(t, app, func() bool { sh.mcpOAuthFinished("srv", fl, err); return true })
		return fl
	}

	fl := finish(errors.New("Device code expired, please try again"))
	if fl.state != mcpOAuthExpired {
		t.Fatalf("state = %q, want expired", fl.state)
	}
	const expiredStatus = "MCP OAuth failed for srv: Device code expired, please try again"
	if sh.statusRaw != expiredStatus || lastToastMessage(sh) != expiredStatus {
		t.Fatalf("status %q / toast %q, want %q", sh.statusRaw, lastToastMessage(sh), expiredStatus)
	}

	// A1: the host's generic text, exactly as sent.
	if fl := finish(errors.New("Login failed; see the debug log for details")); fl.state != mcpOAuthFailed {
		t.Fatalf("state = %q, want failed", fl.state)
	}
	if want := "MCP OAuth failed for srv: Login failed; see the debug log for details"; sh.statusRaw != want || lastToastMessage(sh) != want {
		t.Fatalf("status %q / toast %q, want %q", sh.statusRaw, lastToastMessage(sh), want)
	}
	for _, text := range []string{sh.statusRaw, lastToastMessage(sh)} {
		if strings.Contains(text, "://") || strings.Contains(text, "dial tcp") {
			t.Fatalf("%q carries an endpoint", text)
		}
	}

	// A raw cancel on a flow the panel still holds: never the expired state.
	if fl := finish(context.Canceled); fl.state != mcpOAuthExpired {
		t.Logf("cancel on a live flow lands in %q (not expired), as wanted", fl.state)
	} else {
		t.Fatal("a cancelled login must not read as expired")
	}
	if strings.Contains(strings.ToLower(sh.statusRaw+lastToastMessage(sh)), "expired") {
		t.Fatalf("a cancelled login reads as expired: %q", sh.statusRaw)
	}

	// The real close path: the panel close cancelled and dropped the flows;
	// the goroutine's late result finds no flow and does nothing.
	sh.mcpOAuthCancelAll()
	statusBefore, toastsBefore := sh.statusRaw, len(sh.toastHistorySnapshot())
	uiEval(t, app, func() bool { sh.mcpOAuthFinished("srv", fl, context.Canceled); return true })
	if len(sh.mcpOAuth) != 0 {
		t.Fatalf("a late result resurrected the flows: %v", sh.mcpOAuth)
	}
	if sh.statusRaw != statusBefore || len(sh.toastHistorySnapshot()) != toastsBefore {
		t.Fatalf("a late cancelled result reached the UI: status %q, toast %q", sh.statusRaw, lastToastMessage(sh))
	}
}

// The generic text the host sends for an unmapped failure is an exact zh table
// key, so a zh session sees it translated in the status line and the toast.
func TestMCPOAuthGenericFailureTextLocalizedZh(t *testing.T) {
	cases := []struct{ key, want string }{
		{"Login failed; see the debug log for details", "登录失败；详情见调试日志"},
		{"Device code expired, please try again", "设备码已过期，请重试"},
		{"Login timed out; check the connection and try again", "登录超时；请检查网络连接后重试"},
		{"MCP server not found", "未找到 MCP 服务器"},
	}
	for _, tc := range cases {
		sh := &Shell{language: "zh"}
		if got := sh.trUI(tc.key); got != tc.want {
			t.Fatalf("trUI(%q) = %q, want %q", tc.key, got, tc.want)
		}
	}
}

// D7 (#6232 A8b-4): the create / update toasts after an MCP form save are
// translated (they used to be "Created MCP server <name>" verbatim); the
// status line reads its key through SetStatus, which needed the catalog entry.
func TestOpenMCPFormSaveToastsLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "mcp-form-save-zh", Backend: &fakeBackend{}, Language: "zh",
		MCPProvider: func() []MCPInfo { return nil },
		MCPConfigProvider: func() []MCPServerConfigInfo {
			return []MCPServerConfigInfo{{Name: "srv", Type: "stdio", Command: "npx"}}
		},
		OnMCPSave: func(MCPServerConfigInfo) error { return nil },
	})
	stop := startRun(t, app)
	defer stop()

	status := func() string {
		var got string
		uiEval(t, app, func() bool { got = sh.statusText.Value; return true })
		return got
	}
	uiEval(t, app, func() bool { sh.OpenMCPForm(""); return true })
	waitForUI(t, app, "create form open", func() bool { return sh.mcpForm != nil })
	uiEval(t, app, func() bool {
		sh.mcpForm.name.SetValue("demo")
		sh.mcpForm.command.SetValue("npx")
		sh.saveMCPForm(sh.mcpForm)
		return true
	})
	waitForUI(t, app, "create toast", func() bool { return lastToastMessage(sh) != "" })
	if got := lastToastMessage(sh); got != "已创建 MCP 服务器 demo" {
		t.Fatalf("create toast = %q, want the zh text", got)
	}
	if got := status(); got != "MCP 服务器已创建" {
		t.Fatalf("create status = %q, want the zh text", got)
	}

	uiEval(t, app, func() bool { sh.OpenMCPForm("srv"); return true })
	waitForUI(t, app, "edit form open", func() bool { return sh.mcpForm != nil && sh.mcpForm.editName == "srv" })
	uiEval(t, app, func() bool {
		sh.saveMCPForm(sh.mcpForm)
		return true
	})
	waitForUI(t, app, "update toast", func() bool {
		return lastToastMessage(sh) != "" && lastToastMessage(sh) != "已创建 MCP 服务器 demo"
	})
	if got := lastToastMessage(sh); got != "已更新 MCP 服务器 srv" {
		t.Fatalf("update toast = %q, want the zh text", got)
	}
	if got := status(); got != "MCP 服务器已更新" {
		t.Fatalf("update status = %q, want the zh text", got)
	}
}
