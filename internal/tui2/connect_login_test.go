package tui2

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// tui2-retirement S5#40 / S5#41: the /connect page offers the GitHub Copilot
// device login and the Claude OAuth login on their rows, runs the host's flow
// with the code and the URL shown, cancels it on esc, and logs a stored login
// out. The host is a fake that records what it was asked.

// connectLoginTestInfos is the /connect snapshot of the login tests: a key
// row, the Copilot GitHub.com row, the Claude OAuth row and the Copilot
// enterprise row, none logged in.
func connectLoginTestInfos() []ConnectInfo {
	return []ConnectInfo{
		{Vendor: "openai", VendorName: "OpenAI", Endpoint: "default", Protocol: "openai", KeyStatus: "key ready", Deletable: true},
		{Vendor: "github-copilot", VendorName: "GitHub Copilot", Endpoint: "github.com", Protocol: "copilot", AuthType: "oauth", KeyStatus: "not logged in", Login: "copilot"},
		{Vendor: "anthropic", VendorName: "Anthropic", Endpoint: "oauth", Protocol: "anthropic", AuthType: "oauth", KeyStatus: "not logged in", Login: "claude"},
		{Vendor: "github-copilot", VendorName: "GitHub Copilot", Endpoint: "enterprise", Protocol: "copilot", AuthType: "oauth", KeyStatus: "not logged in", Login: "copilot", LoginAskURL: true},
	}
}

// connectLoginTestState is the fake host of the login tests: the rows, every
// login / logout it was asked for, and the knobs a test turns meanwhile - a
// gate that holds the login open (the test plays the user), a channel closed
// when the login's ctx ends (esc), and an error to fail with.
type connectLoginTestState struct {
	mu      sync.Mutex
	infos   []ConnectInfo
	logins  []string // vendor/endpoint/enterpriseURL
	logouts []string // vendor/endpoint
	prompts []ConnectLoginPrompt
	gate    chan struct{}
	ctxDone chan struct{}
	err     error
}

func (st *connectLoginTestState) setLoggedIn(vendor string, loggedIn bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i := range st.infos {
		if st.infos[i].Vendor != vendor {
			continue
		}
		st.infos[i].LoggedIn = loggedIn
		st.infos[i].KeyStatus = "not logged in"
		if loggedIn {
			st.infos[i].KeyStatus = "logged in"
		}
	}
}

// connectLoginShell is a /connect panel over connectLoginTestInfos with the
// fake host; the list has focus so the single-key actions fire.
func connectLoginShell(t *testing.T, language string) (*Shell, tcell.SimulationScreen, *opentui.App, *connectLoginTestState) {
	t.Helper()
	st := &connectLoginTestState{infos: connectLoginTestInfos()}
	sim := newSim(t, 120, 36)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "connect-login", Backend: &fakeBackend{info: SessionInfo{Vendor: "openai", Endpoint: "default", Model: "gpt-a", Mode: "supervised"}},
		ConnectProvider: func() []ConnectInfo {
			st.mu.Lock()
			defer st.mu.Unlock()
			return append([]ConnectInfo(nil), st.infos...)
		},
		OnConnectLogin: func(ctx context.Context, vendor, endpoint, enterpriseURL string, show func(ConnectLoginPrompt)) (string, error) {
			st.mu.Lock()
			st.logins = append(st.logins, vendor+"/"+endpoint+"/"+enterpriseURL)
			gate, done, err := st.gate, st.ctxDone, st.err
			st.mu.Unlock()
			prompt := ConnectLoginPrompt{URL: "https://github.com/login/device", UserCode: "ABCD-1234"}
			if vendor == "anthropic" {
				prompt = ConnectLoginPrompt{URL: "https://claude.example/authorize?state=s-1", OpenErr: errors.New("no display")}
			}
			show(prompt)
			st.mu.Lock()
			st.prompts = append(st.prompts, prompt)
			st.mu.Unlock()
			if gate != nil {
				select {
				case <-gate:
				case <-ctx.Done():
					if done != nil {
						close(done)
					}
					return "", ctx.Err()
				}
			}
			if err != nil {
				return "", err
			}
			st.setLoggedIn(vendor, true)
			return "", nil
		},
		OnConnectLogout: func(vendor, endpoint string) error {
			st.mu.Lock()
			st.logouts = append(st.logouts, vendor+"/"+endpoint)
			st.mu.Unlock()
			st.setLoggedIn(vendor, false)
			return nil
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "connect")
	typeAndEnter(sim, "/connect")
	waitForUI(t, app, "connect panel listed", func() bool {
		return sh.connectPanel != nil && sh.connectPanel.sel != nil && len(sh.connectPanel.sel.Items) == len(st.infos)
	})
	uiEval(t, app, func() bool { app.Focus(sh.connectPanel.sel.Node); return true })
	return sh, sim, app, st
}

// connectSelectRow selects a row by id on the UI goroutine.
func connectSelectRow(t *testing.T, app *opentui.App, sh *Shell, vendor, endpoint string) {
	t.Helper()
	uiEval(t, app, func() bool { return sh.connectPanel.selectByID(connectRowID(vendor, endpoint)) })
}

func connectToasts(sh *Shell) []string {
	var out []string
	for _, rec := range sh.toastHistorySnapshot() {
		out = append(out, rec.Message)
	}
	return out
}

// The offer follows the auth state: a row that takes a login offers the login
// whether or not one is stored, the logout only with one; a key row offers
// neither. The detail pane says so in the interface language.
func TestConnectLoginOfferDetailAndValidation(t *testing.T) {
	en := &Shell{}
	zh := &Shell{}
	zh.SetLanguage("zh")
	key := ConnectInfo{Vendor: "openai", KeyStatus: "key ready"}
	if login, logout := connectLoginOffer(key); login || logout {
		t.Fatalf("key row offers (%v, %v), want neither", login, logout)
	}
	if en.connectLoginDetail(key) != "" || strings.Contains(en.connectDetail(key), "**Login**") {
		t.Fatalf("key row carries a login line: %q", en.connectLoginDetail(key))
	}
	out := ConnectInfo{Vendor: "github-copilot", VendorName: "GitHub Copilot", KeyStatus: "not logged in", Login: "copilot"}
	if login, logout := connectLoginOffer(out); !login || logout {
		t.Fatalf("logged-out row offers (%v, %v), want the login only", login, logout)
	}
	if got := en.connectLoginDetail(out); got != "`o` log in" {
		t.Fatalf("logged-out detail = %q", got)
	}
	if got := zh.connectLoginDetail(out); got != "`o` 登录" {
		t.Fatalf("zh logged-out detail = %q", got)
	}
	in := out
	in.LoggedIn, in.KeyStatus, in.LoginURL = true, "logged in", "github.example.com"
	if login, logout := connectLoginOffer(in); !login || !logout {
		t.Fatalf("logged-in row offers (%v, %v), want both", login, logout)
	}
	if got := en.connectLoginDetail(in); got != "github.example.com \u00b7 `o` log in \u00b7 `x` log out" {
		t.Fatalf("logged-in detail = %q", got)
	}
	if got := zh.connectLoginDetail(in); got != "github.example.com \u00b7 `o` 登录 \u00b7 `x` 登出" {
		t.Fatalf("zh logged-in detail = %q", got)
	}
	if got := en.connectDetail(in); !strings.Contains(got, "**Login**: github.example.com \u00b7 `o` log in \u00b7 `x` log out\n") {
		t.Fatalf("detail pane missing the login line:\n%s", got)
	}
	if connectLoginName(in) != "GitHub Copilot" || connectLoginName(ConnectInfo{Vendor: "v"}) != "v" {
		t.Fatal("login name must be the display name, the id without one")
	}
	// The enterprise prompt accepts a host with or without the scheme; blank
	// means GitHub.com.
	for raw, want := range map[string]bool{"": true, "  ": true, "github.example.com": true, "https://github.example.com/": true,
		"https://": false, "https://?bad=1": false, "not a url": false, "https://github.example.com:8443": true} {
		if got := connectValidEnterpriseURL(raw); got != want {
			t.Errorf("connectValidEnterpriseURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

// The footer offers Log in / Log out by the selected row's auth state, and the
// labels follow the selection (listPanelState.updateDetail syncs them).
func TestConnectPanelOffersLoginAndLogoutByAuthState(t *testing.T) {
	sh, sim, app, st := connectLoginShell(t, "")
	// The Copilot GitHub.com row, nobody logged in: Log in only.
	connectSelectRow(t, app, sh, "github-copilot", "github.com")
	if b := sh.connectPanel.actionButton("Log in"); b == nil || !b.Node.Visible {
		t.Fatalf("logged-out Copilot row must offer Log in; buttons = %+v", sh.connectPanel.buttons)
	}
	if b := sh.connectPanel.actionButton("Log out"); b != nil {
		t.Fatalf("logged-out Copilot row must not offer Log out: %+v", b)
	}
	// The detail pane renders Markdown: bold and code styling, no markup.
	screen := waitText(t, app, sim, "Login: o log in")
	if strings.Contains(screen, "log out") {
		t.Fatalf("logged-out row names the logout:\n%s", screen)
	}
	// A key row: neither.
	connectSelectRow(t, app, sh, "openai", "default")
	if sh.connectPanel.actionButton("Log in") != nil || sh.connectPanel.actionButton("Log out") != nil {
		t.Fatal("key row must offer neither login nor logout")
	}
	// Stored login: both, and the detail pane names the logout.
	st.setLoggedIn("anthropic", true)
	connectSelectRow(t, app, sh, "anthropic", "oauth")
	if b := sh.connectPanel.actionButton("Log in"); b == nil || !b.Node.Visible {
		t.Fatal("logged-in row must still offer Log in (a re-login)")
	}
	if b := sh.connectPanel.actionButton("Log out"); b == nil || !b.Node.Visible {
		t.Fatal("logged-in row must offer Log out")
	}
	waitText(t, app, sim, "Login: o log in \u00b7 x log out")
	waitText(t, app, sim, "logged in")
	// Chinese renders the same line from the catalogs (the detail pane's
	// Markdown source; screen text spaces CJK glyphs out cell by cell).
	uiEval(t, app, func() bool { sh.SetLanguage("zh"); sh.connectPanel.refresh(true); return true })
	waitForUI(t, app, "zh detail line", func() bool {
		return strings.Contains(sh.connectPanel.detailMD.Text, "**登录**: `o` 登录 \u00b7 `x` 登出\n")
	})
	// Clicking Log out runs the host's logout and the row reads logged out (the
	// label is translated with the language switch).
	uiEval(t, app, func() bool {
		for _, a := range sh.connectPanel.actions {
			if label := a.Label(sh.connectPanel); label == "Log out" || label == "登出" {
				a.OnClick(sh.connectPanel)
				return true
			}
		}
		return false
	})
	waitForUI(t, app, "zh logout toast", func() bool {
		for _, msg := range connectToasts(sh) {
			if msg == "已登出 Anthropic" {
				return true
			}
		}
		return false
	})
	st.mu.Lock()
	logouts := append([]string(nil), st.logouts...)
	st.mu.Unlock()
	if strings.Join(logouts, ",") != "anthropic/oauth" {
		t.Fatalf("logouts = %q, want anthropic/oauth", logouts)
	}
}

// `o` on the Copilot row runs the host's login: the dialog shows the code and
// the verification URL while the flow waits, and on success the row reads
// logged in; `x` then logs out through the host. (The status bar is under
// the page's full-screen dialog while /connect is open; the dialog and the
// toasts are what the user sees.)
func TestConnectPanelLoginShowsTheCodeAndStoresThroughTheHost(t *testing.T) {
	sh, sim, app, st := connectLoginShell(t, "")
	st.mu.Lock()
	st.gate = make(chan struct{})
	st.mu.Unlock()
	connectSelectRow(t, app, sh, "github-copilot", "github.com")
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "login dialog open", func() bool { return sh.connectLogin != nil && sh.connectLogin.dlg != nil })
	waitText(t, app, sim, "Visit https://github.com/login/device and enter:")
	waitText(t, app, sim, "ABCD-1234")
	waitText(t, app, sim, "esc to cancel")
	// The status line is set for when the page closes (it is under the page
	// now); the login's own dialog is what the user reads.
	if got := uiEval(t, app, func() string { return sh.statusRaw }); got != "GitHub Copilot: waiting for the browser login" {
		t.Fatalf("status = %q while the login waits", got)
	}
	st.mu.Lock()
	logins := append([]string(nil), st.logins...)
	st.mu.Unlock()
	if strings.Join(logins, ",") != "github-copilot/github.com/" {
		t.Fatalf("logins = %q, want github-copilot/github.com/ (no enterprise URL for GitHub.com)", logins)
	}
	// The dialog is modal over the list: the list stays open underneath.
	if sh.connectPanel == nil {
		t.Fatal("the panel must stay open under the login dialog")
	}
	// A second `o` while the login waits is refused.
	uiEval(t, app, func() bool { sh.connectLoginKey(ConnectInfo{Vendor: "github-copilot", Login: "copilot"}); return true })
	waitText(t, app, sim, "Login already in progress")

	// The user authorizes: the host stores the login and the row reads it.
	close(st.gate)
	waitText(t, app, sim, "Logged in to GitHub Copilot")
	waitForUI(t, app, "login settled", func() bool { return sh.connectLogin == nil && sh.connectPanel != nil })
	waitNoText(t, app, sim, "Visit https://github.com/login/device")
	waitText(t, app, sim, "logged in")
	if got := uiEval(t, app, func() string { return sh.statusRaw }); got != "GitHub Copilot: logged in" {
		t.Fatalf("status = %q after the login", got)
	}
	for _, msg := range connectToasts(sh) {
		if strings.HasPrefix(msg, "Login failed") || msg == "Login cancelled" {
			t.Fatalf("a successful login must not read as failed or cancelled: %q", msg)
		}
	}

	// `x` logs out through the host and the row goes back to the login hint.
	sim.InjectKey(tcell.KeyRune, 'x', 0)
	waitText(t, app, sim, "Logged out of GitHub Copilot")
	waitForUI(t, app, "logged out", func() bool {
		return sh.connectPanel.actionButton("Log in") != nil && sh.connectPanel.actionButton("Log out") == nil
	})
	st.mu.Lock()
	logouts := append([]string(nil), st.logouts...)
	st.mu.Unlock()
	if strings.Join(logouts, ",") != "github-copilot/github.com" {
		t.Fatalf("logouts = %q, want github-copilot/github.com", logouts)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.connectPanel == nil })
}

// Esc on the login dialog cancels the pending flow: the host's ctx ends, the
// page says so, the panel stays open and nothing is logged in. A login the
// host fails is a red toast with its text and changes nothing either.
func TestConnectPanelLoginEscCancelsTheFlow(t *testing.T) {
	sh, sim, app, st := connectLoginShell(t, "")
	st.mu.Lock()
	st.gate = make(chan struct{})
	st.ctxDone = make(chan struct{})
	st.mu.Unlock()
	connectSelectRow(t, app, sh, "anthropic", "oauth")
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "login dialog open", func() bool { return sh.connectLogin != nil && sh.connectLogin.dlg != nil })
	// The Claude login has no code: the page URL is shown, and the transcript
	// keeps it because the browser did not open.
	waitText(t, app, sim, "Visit https://claude.example/authorize?state=s-1")
	waitText(t, app, sim, "The browser did not open by itself.")
	waitForUI(t, app, "transcript keeps the URL", func() bool {
		for _, e := range sh.entries {
			if e != nil && strings.Contains(e.Text, "https://claude.example/authorize?state=s-1") && strings.HasPrefix(e.Text, "Anthropic: ") {
				return true
			}
		}
		return false
	})

	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case <-st.ctxDone:
	case <-time.After(3 * time.Second):
		t.Fatal("esc did not cancel the login's ctx")
	}
	waitText(t, app, sim, "Login cancelled")
	waitForUI(t, app, "login dropped, panel open", func() bool {
		return sh.connectLogin == nil && sh.connectPanel != nil
	})
	waitNoText(t, app, sim, "Visit https://claude.example")
	st.mu.Lock()
	loggedIn := false
	for _, info := range st.infos {
		loggedIn = loggedIn || info.LoggedIn
	}
	st.mu.Unlock()
	if loggedIn {
		t.Fatal("a cancelled login must not log in")
	}
	for _, msg := range connectToasts(sh) {
		if strings.HasPrefix(msg, "Logged in") || strings.HasPrefix(msg, "Login failed") {
			t.Fatalf("a cancelled login must not read as logged in or failed: %q", msg)
		}
	}

	// A login the host fails: the toast carries its text, the row is unchanged.
	st.mu.Lock()
	st.gate = nil
	st.err = errors.New("device flow refused")
	st.mu.Unlock()
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitText(t, app, sim, "Login failed: device flow refused")
	waitForUI(t, app, "failed login settled", func() bool { return sh.connectLogin == nil && sh.connectPanel != nil })
	if got := uiEval(t, app, func() string { return sh.statusRaw }); got != "Anthropic: login failed" {
		t.Fatalf("status = %q after the failed login", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.connectPanel == nil })
}

// The Copilot enterprise row asks for the enterprise URL first: a bad URL is
// explained in the form, a good one reaches the host with the login, blank
// means GitHub.com, and esc on the prompt starts nothing.
func TestConnectPanelEnterpriseLoginAsksForTheURL(t *testing.T) {
	sh, sim, app, st := connectLoginShell(t, "")
	st.mu.Lock()
	st.gate = make(chan struct{})
	st.mu.Unlock()
	connectSelectRow(t, app, sh, "github-copilot", "enterprise")
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "enterprise prompt open", func() bool { return sh.connectLoginURL != nil })
	waitText(t, app, sim, "Enterprise URL (https://github.<enterprise>/ - blank = GitHub.com)")
	waitText(t, app, sim, "enter continue \u00b7 esc cancel")
	// A bad URL stays in the form with the reason; nothing reaches the host.
	sim.InjectKeyBytes([]byte("https://"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	// The sentence is longer than the row: its start shows, truncated.
	waitText(t, app, sim, "Enter a GitHub enterprise URL such as")
	if got := uiEval(t, app, func() string { return sh.connectLoginURL.errText.Value }); got != "Enter a GitHub enterprise URL such as https://github.example.com/, or leave it blank." {
		t.Fatalf("error line = %q, want the whole sentence", got)
	}
	waitForUI(t, app, "form still open", func() bool { return sh.connectLoginURL != nil && sh.connectLogin == nil })
	st.mu.Lock()
	n := len(st.logins)
	st.mu.Unlock()
	if n != 0 {
		t.Fatalf("a bad URL started %d login(s)", n)
	}
	// A good one starts the login with it.
	uiEval(t, app, func() bool { sh.connectLoginURL.input.SetValue(""); return true })
	sim.InjectKeyBytes([]byte("github.example.com"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "login started after the prompt", func() bool { return sh.connectLoginURL == nil && sh.connectLogin != nil })
	waitText(t, app, sim, "ABCD-1234")
	st.mu.Lock()
	logins := append([]string(nil), st.logins...)
	st.mu.Unlock()
	if strings.Join(logins, ",") != "github-copilot/enterprise/github.example.com" {
		t.Fatalf("logins = %q, want the enterprise URL passed through", logins)
	}
	close(st.gate)
	waitText(t, app, sim, "Logged in to GitHub Copilot")
	waitForUI(t, app, "login settled", func() bool { return sh.connectLogin == nil && sh.connectPanel != nil })

	// Esc on the prompt starts nothing; blank signs in to GitHub.com.
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "enterprise prompt open again", func() bool { return sh.connectLoginURL != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "prompt closed", func() bool { return sh.connectLoginURL == nil && sh.connectLogin == nil })
	st.mu.Lock()
	n = len(st.logins)
	st.mu.Unlock()
	if n != 1 {
		t.Fatalf("esc on the prompt started a login (%d)", n)
	}
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitForUI(t, app, "enterprise prompt open for blank", func() bool { return sh.connectLoginURL != nil })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	// The gate is already open, so this login completes at once: the host's
	// record is the evidence, then the page settles.
	waitForUI(t, app, "blank started the login", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return len(st.logins) == 2 && strings.HasSuffix(st.logins[1], "/")
	})
	st.mu.Lock()
	logins = append([]string(nil), st.logins...)
	st.mu.Unlock()
	if strings.Join(logins, ",") != "github-copilot/enterprise/github.example.com,github-copilot/enterprise/" {
		t.Fatalf("logins = %q, want the blank prompt to mean GitHub.com", logins)
	}
	waitText(t, app, sim, "Logged in to GitHub Copilot")
	waitForUI(t, app, "login settled", func() bool { return sh.connectLogin == nil && sh.connectPanel != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "panel closed", func() bool { return sh.connectPanel == nil })
}
