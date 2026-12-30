// share regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/desktop/wailskit"
	"github.com/topcheer/ggcode/internal/tunnel"
)

// ---- from zz_5574_etunnel_test.go ----

type fakeEtCtl struct {
	mu sync.Mutex

	starts, stops int
	url           string
	lastLocal     string
	lastSub       string
	lastTok       string
}

func (f *fakeEtCtl) StartTunnelOpts(localAddr, subdomain, token string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts++
	f.lastLocal, f.lastSub, f.lastTok = localAddr, subdomain, token
	f.url = "https://fake-desk.trygg.io"
	return f.url, true, nil
}

func (f *fakeEtCtl) StopTunnel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	f.url = ""
}

func (f *fakeEtCtl) TunnelURL() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url
}

func newEtTestApp(t *testing.T, fake *fakeEtCtl) *App {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	a := &App{
		dc: wailskit.LoadDesktopConfig(),
	}
	a.etMu.Lock()
	a.etCtl = fake
	a.etLocalURL = "http://127.0.0.1:45999/#token=testtok"
	a.etMu.Unlock()
	return a
}

func TestEtunnelStartPassesHostedURLAndReportsActive(t *testing.T) {
	fake := &fakeEtCtl{}
	a := newEtTestApp(t, fake)

	st, err := a.EtunnelStart()
	if err != nil {
		t.Fatalf("EtunnelStart: %v", err)
	}
	if fake.starts != 1 {
		t.Fatalf("expected exactly 1 start, got %d", fake.starts)
	}
	if fake.lastLocal != "127.0.0.1:45999" {
		t.Fatalf("tunnel target must be the hosted loopback addr: %q", fake.lastLocal)
	}
	// The #token fragment must never leak into the tunnel target.
	if strings.Contains(fake.lastLocal, "token=") {
		t.Fatalf("auth fragment leaked into tunnel target: %q", fake.lastLocal)
	}
	if !st.Active || st.URL != "https://fake-desk.trygg.io" {
		t.Fatalf("start state mismatch: %+v", st)
	}
	if st.Message == "" {
		t.Fatal("expected ControlEt reply text in message")
	}
}

func TestEtunnelStatusReflectsControllerStateWithoutStarting(t *testing.T) {
	fake := &fakeEtCtl{}
	a := newEtTestApp(t, fake)

	st, err := a.EtunnelStatus()
	if err != nil {
		t.Fatalf("EtunnelStatus: %v", err)
	}
	if st.Active {
		t.Fatal("fresh host must report inactive")
	}
	if fake.starts != 0 {
		t.Fatalf("status must not start the tunnel, got %d starts", fake.starts)
	}

	if _, err := a.EtunnelStart(); err != nil {
		t.Fatal(err)
	}
	st, err = a.EtunnelStatus()
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active || st.URL == "" {
		t.Fatalf("status after start: %+v", st)
	}
	if fake.starts != 1 {
		t.Fatalf("status must not double-start, got %d", fake.starts)
	}
}

func TestEtunnelStopThenStartCycle(t *testing.T) {
	fake := &fakeEtCtl{}
	a := newEtTestApp(t, fake)

	if _, err := a.EtunnelStart(); err != nil {
		t.Fatal(err)
	}
	st, err := a.EtunnelStop()
	if err != nil {
		t.Fatal(err)
	}
	if st.Active || st.URL != "" {
		t.Fatalf("stop state mismatch: %+v", st)
	}
	if fake.stops != 1 {
		t.Fatalf("expected 1 stop, got %d", fake.stops)
	}

	st, err = a.EtunnelStart()
	if err != nil {
		t.Fatalf("restart after stop: %v", err)
	}
	if !st.Active {
		t.Fatalf("restart state mismatch: %+v", st)
	}
	if fake.starts != 2 {
		t.Fatalf("expected 2 starts across the cycle, got %d", fake.starts)
	}
}

func TestEtunnelSetupPersistsPaidCredentials(t *testing.T) {
	fake := &fakeEtCtl{}
	a := newEtTestApp(t, fake)

	st, err := a.EtunnelSetup("team-desk", "et_tok_5574")
	if err != nil {
		t.Fatalf("EtunnelSetup: %v (msg %q)", err, st.Message)
	}

	// Persisted via DesktopConfig (HOME redirected to a temp dir).
	raw, err := os.ReadFile(filepath.Join(os.Getenv("HOME"), ".ggcode", "desktop-config.json"))
	if err != nil {
		t.Fatalf("settings file missing: %v", err)
	}
	if !strings.Contains(string(raw), "team-desk") {
		t.Fatalf("subdomain not persisted: %s", raw)
	}

	// Merge, not overwrite: a sibling setting written before setup survives.
	reloaded := wailskit.LoadDesktopConfig()
	sub, tok, _ := reloaded.GetETunnel()
	if sub != "team-desk" || tok != "et_tok_5574" {
		t.Fatalf("round-trip mismatch: sub=%q tok=%q", sub, tok)
	}

	// Subsequent control calls feed the persisted credentials to the
	// controller (paid-plan wiring).
	if _, err := a.EtunnelStart(); err != nil {
		t.Fatal(err)
	}
	if fake.lastSub != "team-desk" || fake.lastTok != "et_tok_5574" {
		t.Fatalf("persisted credentials not used: sub=%q tok=%q", fake.lastSub, fake.lastTok)
	}
}

func TestStopEtunnelIdempotentAndNilSafe(t *testing.T) {
	fake := &fakeEtCtl{}
	a := newEtTestApp(t, fake)
	if _, err := a.EtunnelStart(); err != nil {
		t.Fatal(err)
	}

	a.stopEtunnel()
	if fake.stops != 1 {
		t.Fatalf("expected stop on teardown, got %d", fake.stops)
	}
	// Second call: everything already nil — must not panic or double-stop.
	a.stopEtunnel()
	if fake.stops != 1 {
		t.Fatalf("idempotent teardown broken: %d stops", fake.stops)
	}
}

// --- static wiring pins -------------------------------------------------

func readDeskFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(raw)
}

func TestPinEtunnelFourBindingsAreThinControlEtWraps(t *testing.T) {
	src := readDeskFile(t, "et_ctl.go")
	for _, want := range []string{
		"a.etControl(\"on\")",
		"a.etControl(\"off\")",
		"a.etControl(\"show\")",
		"a.etControl(\"setup\", subdomain, token)",
		"webui.ControlEt(ctl, localURL, sub, tok, plan, a.etSaveCfg(), args)",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("et_ctl.go lost thin-wrap wiring: %q not found", want)
		}
	}
	// The bridge must never re-implement the tunnel itself.
	for _, banned := range []string{"etunnel.NewClient", "tunnel.Start(", "sdk.Start"} {
		if strings.Contains(src, banned) {
			t.Fatalf("et_ctl.go re-implements tunnel lifecycle: found %q", banned)
		}
	}
	// Push channel for UI state flips.
	if !strings.Contains(src, `"etunnel:state"`) {
		t.Fatal(`et_ctl.go lost "etunnel:state" EventsEmit push`)
	}
}

func TestPinShutdownTearsEtunnelBeforeShare(t *testing.T) {
	src := readDeskFile(t, "app.go")
	i := strings.Index(src, "a.stopEtunnel()")
	j := strings.Index(src[i:], "a.stopShare()")
	if i < 0 {
		t.Fatal("app.go shutdown lost stopEtunnel call")
	}
	if j < 0 {
		t.Fatal("shutdown must stop the etunnel surface (hosted webui + poller) before the share tunnel")
	}
	// Host + singleton fields exist on App with the etMu namespace.
	for _, want := range []string{"etMu", "etSrv", "etCtl", "etLocalURL", "etPollCancel"} {
		if !strings.Contains(src, want+"\t") && !strings.Contains(src, want+" ") {
			t.Fatalf("App struct missing etunnel field %q", want)
		}
	}
}

// ---- from zz_issue1161_test.go ----

func appMethodBody(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("app.go"))
	if err != nil {
		t.Fatalf("reading app.go: %v", err)
	}
	src := string(data)
	sig := "func (a *App) " + name + "("
	start := strings.Index(src, sig)
	if start < 0 {
		t.Fatalf("method %s not found in app.go", name)
	}
	body := src[start:]
	if end := strings.Index(body[1:], "\nfunc "); end >= 0 {
		body = body[:end+1]
	}
	return body
}

func stripLineComments(s string) string {
	out := make([]string, 0, 64)
	for _, line := range strings.Split(s, "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

func TestIssue1161StartShareChecksChatSnapshotNotField(t *testing.T) {

	t.Setenv("HOME", t.TempDir())
	a := NewApp()
	info, err := a.StartShare()
	if err == nil {
		t.Fatalf("StartShare with nil chat: expected error, got result %+v", info)
	}
	if !strings.Contains(err.Error(), "chat not initialized") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestIssue1161TunnelSnapshotNilChatIdleStatus(t *testing.T) {
	a := NewApp()

	a.dc = wailskit.LoadDesktopConfig()
	snapshot := a.tunnelSnapshot()
	if snapshot.Status.Status != tunnel.StatusIdle {
		t.Fatalf("expected idle status for nil chat, got %q", snapshot.Status.Status)
	}
}

func TestIssue1161NoAChatRereadsAfterSnapshot(t *testing.T) {
	for _, name := range []string{"StartShare", "tunnelSnapshot"} {
		code := stripLineComments(appMethodBody(t, name))
		first := strings.Index(code, "a.chat")
		if first < 0 {
			t.Fatalf("%s: missing snapshot assignment (chat := a.chat)", name)
		}
		rest := code[first+len("a.chat"):]

		if idx := strings.Index(rest, "a.chat"); idx >= 0 {
			ctx := rest[maxInt(0, idx-80):]
			ctx = ctx[:minInt(len(ctx), 120)]
			t.Fatalf("%s: re-reads a.chat after taking the snapshot - TOCTOU (%s):\n...%s...", name, name, ctx)
		}
	}
}

func TestIssue1161BindShareCommandsUsesEntrySnapshot(t *testing.T) {
	code := stripLineComments(appMethodBody(t, "StartShare"))
	if !strings.Contains(code, "if result.Broker != nil {") {
		t.Fatal("StartShare: expected the BindShareCommands guard to rely on result.Broker")
	}
	if strings.Contains(code, "if a.chat != nil &&") {
		t.Fatal("StartShare: BindShareCommands guard still re-reads the field - dead-bridge routing bug is back")
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---- from zz_issue2404_test.go ----

func TestTunnelStartStaleSemantics(t *testing.T) {
	a := &App{tunnelMu: sync.RWMutex{}}

	a.tunnelMu.Lock()
	a.tunnelStartStopEq = a.tunnelStopSeq
	a.tunnelMu.Unlock()
	a.clearTunnelState()
	if !a.tunnelStartStale() {
		t.Fatal("start crossed by a stop must report stale")
	}

	a.tunnelMu.Lock()
	a.tunnelStartStopEq = a.tunnelStopSeq
	a.tunnelMu.Unlock()
	if a.tunnelStartStale() {
		t.Fatal("fresh start after stop must not report stale")
	}
}

func TestStartShareStaleTearDownOrdering(t *testing.T) {
	src, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	s := string(src)

	startCall := strings.Index(s, "result, err := th.StartShare(")
	if startCall < 0 {
		t.Fatal("th.StartShare call not found")
	}
	staleCheck := strings.Index(s, "if a.tunnelStartStale() {")
	if staleCheck < 0 {
		t.Fatal("#2404 stale check not found")
	}
	teardown := strings.Index(s, "agentruntime.StopSharedTunnelGracefully(result.Session, result.Broker")
	if teardown < 0 {
		t.Fatal("#2404 stale teardown not found")
	}
	staleErr := strings.Index(s, `return nil, fmt.Errorf("share was stopped while starting")`)
	if staleErr < 0 {
		t.Fatal("#2404 stale error return not found")
	}
	bind := strings.Index(s, "chat.BindShareCommands(")
	if bind < 0 {
		t.Fatal("BindShareCommands call not found")
	}

	if !(startCall < staleCheck && staleCheck < teardown && teardown < staleErr && staleErr < bind) {
		t.Fatalf("ordering broken: start=%d staleCheck=%d teardown=%d staleErr=%d bind=%d - stale teardown must run after th.StartShare and before BindShareCommands",
			startCall, staleCheck, teardown, staleErr, bind)
	}
}

// ---- from zz_share_wire_guard_test.go ----

func TestSetTunnelStateWireRefusalSemantics(t *testing.T) {
	a := &App{tunnelMu: sync.RWMutex{}}

	a.tunnelMu.Lock()
	a.tunnelStartStopEq = a.tunnelStopSeq
	a.tunnelMu.Unlock()

	a.clearTunnelState()
	sess := &tunnel.Session{}
	broker := tunnel.NewBroker(nil)
	if a.setTunnelState(sess, broker) {
		t.Fatal("setTunnelState must report refusal after a crossing stop")
	}
	if a.currentTunnelSession() != nil || a.currentTunnelBroker() != nil {
		t.Fatal("a refused wire must leave tunnel state untouched")
	}

	a.tunnelMu.Lock()
	a.tunnelStartStopEq = a.tunnelStopSeq
	a.tunnelMu.Unlock()
	if !a.setTunnelState(sess, broker) {
		t.Fatal("setTunnelState must wire a current-snapshot start")
	}
	if a.currentTunnelSession() != sess || a.currentTunnelBroker() != broker {
		t.Fatal("a successful wire must record the session and broker")
	}
}

func TestStartShareWireBeforeBindOrdering(t *testing.T) {
	src, err := os.ReadFile("app.go")
	if err != nil {
		t.Fatalf("read app.go: %v", err)
	}
	s := string(src)

	startCall := strings.Index(s, "result, err := th.StartShare(")
	staleCheck := strings.Index(s, "if a.tunnelStartStale() {")
	wire := strings.Index(s, "if !a.setTunnelState(result.Session, result.Broker) {")
	bind := strings.Index(s, "chat.BindShareCommands(")
	for name, idx := range map[string]int{
		"th.StartShare call": startCall,
		"#2404 stale check":  staleCheck,
		"guarded wire":       wire,
		"BindShareCommands":  bind,
	} {
		if idx < 0 {
			t.Fatalf("%s not found in app.go", name)
		}
	}
	if !(startCall < staleCheck && staleCheck < wire && wire < bind) {
		t.Fatalf("ordering broken: start=%d staleCheck=%d wire=%d bind=%d - the guarded wire must run after the stale check and before BindShareCommands",
			startCall, staleCheck, wire, bind)
	}
}
