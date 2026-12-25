package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

// pcFakeRelay is the slice of relay.privateclaw.us the provider client needs
// to run offline (lifted from internal/im/pc_relay_reconnect_test.go): it
// upgrades /ws/provider, announces relay:provider_ready, answers
// provider:create_session with relay:session_created and
// provider:renew_session with relay:session_renewed, and records every
// provider:* frame it saw.
type pcFakeRelay struct {
	srv    *httptest.Server
	url    string
	host   string
	mu     sync.Mutex
	conns  []*websocket.Conn
	frames []string
	writes sync.Mutex
}

func newPCFakeRelay(t *testing.T) *pcFakeRelay {
	t.Helper()
	fr := &pcFakeRelay{}
	upgrader := websocket.Upgrader{}
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/provider", func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		fr.mu.Lock()
		fr.conns = append(fr.conns, conn)
		fr.mu.Unlock()
		fr.send(conn, map[string]string{"type": "relay:provider_ready"})
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var msg struct {
				Type      string `json:"type"`
				RequestID string `json:"requestId"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(data, &msg) != nil {
				continue
			}
			fr.mu.Lock()
			fr.frames = append(fr.frames, msg.Type+":"+msg.SessionID)
			fr.mu.Unlock()
			switch msg.Type {
			case "provider:create_session":
				fr.send(conn, map[string]string{
					"type": "relay:session_created", "requestId": msg.RequestID,
					"sessionId": "sess-" + msg.RequestID, "expiresAt": pcFakeExpiry(),
				})
			case "provider:renew_session":
				fr.send(conn, map[string]string{
					"type": "relay:session_renewed", "requestId": msg.RequestID,
					"sessionId": msg.SessionID, "expiresAt": pcFakeExpiry(),
				})
			}
		}
	})
	fr.srv = httptest.NewServer(mux)
	t.Cleanup(func() {
		fr.kill()
	})
	fr.url = "ws" + strings.TrimPrefix(fr.srv.URL, "http") + "/ws/provider"
	if u, err := url.Parse(fr.srv.URL); err == nil {
		fr.host = u.Hostname()
	}
	return fr
}

func pcFakeExpiry() string {
	return time.Now().Add(7 * 24 * time.Hour).UTC().Format(time.RFC3339)
}

func (fr *pcFakeRelay) send(conn *websocket.Conn, payload map[string]string) {
	data, _ := json.Marshal(payload)
	fr.writes.Lock()
	defer fr.writes.Unlock()
	_ = conn.WriteMessage(websocket.TextMessage, data)
}

func (fr *pcFakeRelay) seen() []string {
	fr.mu.Lock()
	defer fr.mu.Unlock()
	return append([]string(nil), fr.frames...)
}

// waitFrame polls the recorded frames until want is present (L2b c, A9): the
// server's read loop records a frame asynchronously after the client's write
// returns, and close_session has no reply to synchronise on (the create and
// renew replies are what make those deterministic), so a read right after the
// close races the read loop - not reproduced in 45 runs (#6252 comment 12),
// but real under CI load.
func (fr *pcFakeRelay) waitFrame(t *testing.T, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(fr.seen(), "\n"), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("relay did not see %q; frames:\n%s", want, strings.Join(fr.seen(), "\n"))
}

// kill takes the relay offline: the listener and every accepted connection
// go, so the next relay call has to dial again and fails fast.
func (fr *pcFakeRelay) kill() {
	fr.mu.Lock()
	conns := fr.conns
	fr.conns = nil
	fr.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
	fr.srv.Close()
}

// pcHostSetup is a /pc host over a fresh HOME (the session store lives
// under ~/.ggcode), a binding store and a bound session, with or without a
// configured privateclaw adapter pointing at the fake relay.
func pcHostSetup(t *testing.T, configured bool) (*tuiPC, *im.Manager, *pcFakeRelay) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fr := newPCFakeRelay(t)
	cfg := &config.Config{}
	if configured {
		cfg.IM.Adapters = map[string]config.IMAdapterConfig{
			"privateclaw": {Enabled: true, Platform: string(im.PlatformPrivateClaw), Extra: map[string]interface{}{"relay_base_url": fr.url}},
		}
	}
	mgr := newTestIMManager(t)
	mgr.BindSession(im.SessionBinding{SessionID: "sess-1", Workspace: "/tmp/ws"})
	pc := newTuiPC(cfg, func() *im.Manager { return mgr })
	t.Cleanup(pc.stop)
	return pc, mgr, fr
}

// runPC executes an operation the way the page does: prepare on the "UI"
// goroutine, the blocking half off it, the finish back on it.
func runPC(t *testing.T, pc *tuiPC, op, id, label string, group bool) (tui2.PCResult, error) {
	t.Helper()
	req := tui2.PCRequest{Op: op, SessionID: id, Label: label, Group: group}
	run, err := pc.action(op, req)
	if err != nil {
		return tui2.PCResult{}, err
	}
	if run == nil {
		t.Fatalf("%s: the host returned no blocking half", op)
	}
	res, err := run()
	if derr := pc.done(op, req, res, err); derr != nil && err == nil {
		err = derr
	}
	return res, err
}

func pcBindingFor(mgr *im.Manager, adapter string) *im.ChannelBinding {
	for _, b := range mgr.Snapshot().CurrentBindings {
		if b.Adapter == adapter {
			bb := b
			return &bb
		}
	}
	return nil
}

func pcCreate(t *testing.T, pc *tuiPC, label string, group bool) tui2.PCResult {
	t.Helper()
	res, err := runPC(t, pc, "create", "", label, group)
	if err != nil {
		t.Fatalf("create over the fake relay: %v", err)
	}
	if !strings.HasPrefix(res.SessionID, "sess-") {
		t.Fatalf("created session id = %q", res.SessionID)
	}
	return res
}

// Before any operation the page reports the configured adapter as not running
// with the relay host and no sessions; the hooks are wired.
func TestTuiPCInfosBeforeStartAndHooks(t *testing.T) {
	t.Setenv("GGCODE_PC_RELAY_BASE_URL", "") // the status line pins the public default, not a shell override
	pc, _, fr := pcHostSetup(t, true)
	if pc.provider() == nil || pc.inviteHook() == nil || pc.actionHook() == nil || pc.doneHook() == nil {
		t.Fatal("hooks must be wired with an IM runtime")
	}
	info := pc.infos()
	if info.Status != "not running" || info.Adapter != "privateclaw" || info.Relay != fr.host || len(info.Sessions) != 0 {
		t.Fatalf("infos before start = %+v, want not running / privateclaw / %s / no sessions", info, fr.host)
	}
	// Without an IM runtime every hook is nil: the page reports unavailability.
	none := newTuiPC(nil, func() *im.Manager { return nil })
	if none.provider() != nil || none.inviteHook() != nil || none.actionHook() != nil || none.doneHook() != nil {
		t.Fatal("hooks must stay nil without an IM runtime")
	}
	if got := none.infos(); got.Status != "not running" || got.Relay != pcDefaultRelayHost {
		t.Fatalf("infos without runtime = %+v", got)
	}
	if _, err := none.action("create", tui2.PCRequest{Op: "create"}); err == nil {
		t.Fatal("action without runtime must refuse")
	} else {
		var refusal *tui2.PCRefusal
		if !errors.As(err, &refusal) || refusal.Reason != "PrivateClaw is unavailable in this session" {
			t.Fatalf("refusal = %v", err)
		}
	}
}

// The full round trip over the fake relay through the real client: create
// (invite URI handed to the page only), list, invite, bind, renew, unbind,
// close; the relay sees every frame and the binding follows.
func TestTuiPCCreateInviteRenewBindCloseOverFakeRelay(t *testing.T) {
	pc, mgr, fr := pcHostSetup(t, true)
	res := pcCreate(t, pc, "phone", false)
	if !strings.HasPrefix(res.InviteURI, im.PCInviteURIPrefix) {
		t.Fatalf("invite URI = %q, want the privateclaw://connect prefix", res.InviteURI)
	}
	info := pc.infos()
	if len(info.Sessions) != 1 || info.Sessions[0].SessionID != res.SessionID || info.Sessions[0].Label != "phone" || info.Sessions[0].GroupMode {
		t.Fatalf("infos after create = %+v", info.Sessions)
	}
	if info.Status != "connected" || info.Adapter != "privateclaw" || info.Sessions[0].Bound {
		t.Fatalf("adapter state after create = %q / %q / bound=%v", info.Status, info.Adapter, info.Sessions[0].Bound)
	}
	// The list snapshot is secret-free by construction; the relay URL is the
	// configured one, host only.
	dump := fmt.Sprintf("%+v", info)
	if strings.Contains(dump, "privateclaw://") || strings.Contains(dump, "payload=") || strings.Contains(dump, fr.url) {
		t.Fatalf("infos carries invite material or the raw relay URL: %s", dump)
	}
	// Invite resolves in memory.
	uri, err := pc.invite(res.SessionID)
	if err != nil || !strings.HasPrefix(uri, im.PCInviteURIPrefix) {
		t.Fatalf("invite = %q, %v", uri, err)
	}
	// Bind the workspace to the session: the adapter binding names the session.
	if _, err := runPC(t, pc, "bind", res.SessionID, "", false); err != nil {
		t.Fatalf("bind: %v", err)
	}
	b := pcBindingFor(mgr, "privateclaw")
	if b == nil || b.ChannelID != res.SessionID || b.TargetID != res.SessionID || filepath.Base(b.Workspace) != "ws" {
		t.Fatalf("binding after bind = %+v (workspace is symlink-normalised on macOS; base name compared so Windows separators pass)", b)
	}
	if info = pc.infos(); !info.Sessions[0].Bound {
		t.Fatal("the bound session must read as bound")
	}
	// Renew reaches the relay.
	if _, err := runPC(t, pc, "renew", res.SessionID, "", false); err != nil {
		t.Fatalf("renew: %v", err)
	}
	// Unbind (enter on a bound row) clears the selection, keeps the adapter bound.
	if _, err := runPC(t, pc, "unbind", res.SessionID, "", false); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	if b = pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != "" {
		t.Fatalf("binding after unbind = %+v", b)
	}
	if pc.infos().Sessions[0].Bound {
		t.Fatal("the unbound session must read as unbound")
	}
	if _, err := runPC(t, pc, "bind", res.SessionID, "", false); err != nil {
		t.Fatalf("rebind: %v", err)
	}
	// Close: the relay sees provider:close_session, the session and the
	// binding's selection are gone.
	if _, err := runPC(t, pc, "close", res.SessionID, "", false); err != nil {
		t.Fatalf("close: %v", err)
	}
	if got := pc.infos(); len(got.Sessions) != 0 {
		t.Fatalf("sessions after close = %+v", got.Sessions)
	}
	if b = pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != "" {
		t.Fatalf("binding after close = %+v", b)
	}
	// The relay saw every frame. create and renew are recorded before their
	// reply (deterministic); the close frame is fire-and-forget, so the
	// relay's read loop may record it after close returned - waitFrame polls.
	for _, want := range []string{"provider:create_session:", "provider:renew_session:" + res.SessionID, "provider:close_session:" + res.SessionID} {
		fr.waitFrame(t, want)
	}
	// A group session carries groupMode.
	gres := pcCreate(t, pc, "team", true)
	if info = pc.infos(); len(info.Sessions) != 1 || info.Sessions[0].SessionID != gres.SessionID || !info.Sessions[0].GroupMode {
		t.Fatalf("group create = %+v", info.Sessions)
	}
}

// The close error path: the client cannot connect, so the local session
// stays (the relay may still hold it) but the page calls done() on the error
// too, and the host unbinds the workspace so nothing routes to a session the
// user asked to close - the legacy page left the binding dangling.
func TestTuiPCCloseUnbindsEvenWhenTheRelayIsDown(t *testing.T) {
	pc, mgr, fr := pcHostSetup(t, true)
	res := pcCreate(t, pc, "phone", false)
	if _, err := runPC(t, pc, "bind", res.SessionID, "", false); err != nil {
		t.Fatalf("bind: %v", err)
	}
	fr.kill()
	// Let the client's read loop notice the peer close: the adapter drops its
	// client and publishes "reconnecting". A close issued right after the kill
	// could still write into the dead socket's kernel buffer and "succeed";
	// once the client is gone the next relay call has to redial, and the
	// closed listener refuses it.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && pc.infos().Status == "connected" {
		time.Sleep(20 * time.Millisecond)
	}
	if got := pc.infos().Status; got == "connected" {
		t.Fatalf("adapter still reports connected after the relay died: %q", got)
	}
	_, err := runPC(t, pc, "close", res.SessionID, "", false)
	if err == nil {
		t.Fatal("close over a dead relay must fail")
	}
	// The client could not connect, so the session row stays for a retry; the
	// binding no longer selects it.
	if got := pc.infos(); len(got.Sessions) != 1 || got.Sessions[0].SessionID != res.SessionID {
		t.Fatalf("a close that could not reach the relay must keep the session: %+v", got.Sessions)
	}
	if b := pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != "" || b.TargetID != "" {
		t.Fatalf("binding after a failed close = %+v (the legacy page left it dangling)", b)
	}
	if pc.infos().Sessions[0].Bound {
		t.Fatal("the session must read as unbound after the failed close")
	}
	// The error text is the relay's, never an invite.
	if strings.Contains(err.Error(), "privateclaw://") || strings.Contains(err.Error(), "payload=") {
		t.Fatalf("close error carries invite material: %v", err)
	}
}

// Refusals: a bind without an active session, an operation on a session the
// adapter no longer has.
func TestTuiPCRefusals(t *testing.T) {
	pc, _, _ := pcHostSetup(t, true)
	mgr2 := newTestIMManager(t) // no session bound
	pcNoSession := newTuiPC(pc.cfg, func() *im.Manager { return mgr2 })
	t.Cleanup(pcNoSession.stop)
	_, err := pcNoSession.action("bind", tui2.PCRequest{Op: "bind", SessionID: "sess-x"})
	var refusal *tui2.PCRefusal
	if !errors.As(err, &refusal) || refusal.Reason != "No active session - open a session first" {
		t.Fatalf("bind without a session = %v", err)
	}
	if _, err := pcNoSession.action("unbind", tui2.PCRequest{Op: "unbind"}); !errors.As(err, &refusal) || refusal.Reason != "No active session - open a session first" {
		t.Fatalf("unbind without a session = %v", err)
	}
	// Nothing is running yet: renew / close refuse with the catalog reason.
	_, err = pc.action("renew", tui2.PCRequest{Op: "renew", SessionID: "sess-x"})
	if !errors.As(err, &refusal) || refusal.Reason != "Session not found: it may have been closed." {
		t.Fatalf("renew without an adapter = %v", err)
	}
	res := pcCreate(t, pc, "phone", false)
	_, err = pc.action("close", tui2.PCRequest{Op: "close", SessionID: "sess-missing"})
	if !errors.As(err, &refusal) || refusal.Reason != "Session not found: it may have been closed." {
		t.Fatalf("close of a missing session = %v", err)
	}
	// An unknown op is a plain error, not a refusal.
	if _, err := pc.action("explode", tui2.PCRequest{Op: "explode", SessionID: res.SessionID}); err == nil || errors.As(err, &refusal) {
		t.Fatalf("unknown op = %v", err)
	}
	// An invite for a missing session is an error from the client.
	if _, err := pc.invite("sess-missing"); err == nil {
		t.Fatal("invite of a missing session must fail")
	}
}

// A create against a dead relay fails within the dial timeout and the error
// carries no key material (the session key is generated before the request).
func TestTuiPCCreateWithTheRelayDownCarriesNoPayload(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// A port that was listening a moment ago: connection refused at once.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "ws://" + l.Addr().String() + "/ws/provider"
	_ = l.Close()
	cfg := &config.Config{}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{
		"privateclaw": {Enabled: true, Platform: string(im.PlatformPrivateClaw), Extra: map[string]interface{}{"relay_base_url": deadURL}},
	}
	mgr := newTestIMManager(t)
	mgr.BindSession(im.SessionBinding{SessionID: "sess-1", Workspace: "/tmp/ws"})
	pc := newTuiPC(cfg, func() *im.Manager { return mgr })
	t.Cleanup(pc.stop)
	start := time.Now()
	_, err = runPC(t, pc, "create", "", "phone", false)
	if err == nil {
		t.Fatal("create over a dead relay must fail")
	}
	if time.Since(start) > 30*time.Second {
		t.Fatalf("create took %s against a closed port", time.Since(start))
	}
	for _, leak := range []string{"privateclaw://", "payload=", "sessionKey"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("create error carries %q: %v", leak, err)
		}
	}
	// The adapter reports the error state for the status line.
	if info := pc.infos(); info.Status != "error" || info.LastError == "" {
		t.Fatalf("infos after a failed create = %+v, want the error state", info)
	}
}

// The host's LastError is redacted before it reaches the page (the
// PCInfo.LastError contract, backend.go): the adapter publishes its error
// verbatim (a relay may echo a key-shaped value), the page gets the sentence
// with the value masked in place (L2b d1). Mutation: infos() hands out
// st.LastError unredacted -> the secret assertion fails.
func TestTuiPCInfosRedactsLastError(t *testing.T) {
	pc, mgr, _ := pcHostSetup(t, true)
	secret := "sk-" + strings.Repeat("a", 24)
	mgr.PublishAdapterState(im.AdapterState{
		Name: "privateclaw", Platform: im.PlatformPrivateClaw, Status: "error",
		LastError: "dial wss://relay.example/ws/provider failed: " + secret,
	})
	info := pc.infos()
	if info.Status != "error" || info.Adapter != "privateclaw" {
		t.Fatalf("infos after the error state = %+v, want the error state for privateclaw", info)
	}
	if strings.Contains(info.LastError, secret) {
		t.Fatalf("LastError carries the relay secret unmasked: %q", info.LastError)
	}
	// security.RedactForDisplay keeps the first and last four characters.
	masked := "sk-a" + strings.Repeat("*", len(secret)-8) + "aaaa"
	if want := "dial wss://relay.example/ws/provider failed: " + masked; info.LastError != want {
		t.Fatalf("LastError = %q, want %q", info.LastError, want)
	}
}

// pcSessionWriteRefusingStore is the binding store with one failure seam
// (L2b d3): while the refused count is positive, Save refuses a binding that
// names a session - the /pc bind's BindChannel write - so the bind fails
// after BindAdapterToWorkspace already bound the adapter to the workspace.
// Every other call (the workspace bind's BindExclusive, the rollback's
// Delete, the reads) goes through to the file store.
type pcSessionWriteRefusingStore struct {
	im.BindingStore
	refused atomic.Int32
}

func (s *pcSessionWriteRefusingStore) refuseSessionWrites(n int32) { s.refused.Store(n) }

func (s *pcSessionWriteRefusingStore) Save(b im.ChannelBinding) error {
	if b.ChannelID != "" && s.refused.Add(-1) >= 0 {
		return errors.New("session write: bindings file locked")
	}
	return s.BindingStore.Save(b)
}

// A bind whose session write fails after the workspace bind succeeded must
// not leave the adapter bound to the workspace with no session: the binding
// this bind created is rolled back (nothing persisted), the adapter is back
// the way the bind found it - running, with its session rows - so the user
// can retry, and the error stays the session write's. A workspace binding
// that predates the bind is not the bind's to undo and survives the same
// failure (L2b d3). Mutation: drop the rollback -> the first scenario
// leaves the workspace binding in place -> RED.
func TestTuiPCBindRollsBackTheWorkspaceBindingWhenTheChannelWriteFails(t *testing.T) {
	pc, mgr, _ := pcHostSetup(t, true)
	res := pcCreate(t, pc, "phone", false)
	fileStore, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &pcSessionWriteRefusingStore{BindingStore: fileStore}
	if err := mgr.SetBindingStore(store); err != nil {
		t.Fatal(err)
	}
	store.refuseSessionWrites(1)
	_, err = runPC(t, pc, "bind", res.SessionID, "", false)
	if err == nil || !strings.HasPrefix(err.Error(), "bind session: ") {
		t.Fatalf("bind with a refused session write = %v, want bind session: ...", err)
	}
	if b := pcBindingFor(mgr, "privateclaw"); b != nil {
		t.Fatalf("the adapter stayed workspace-bound after the failed bind: %+v", b)
	}
	if persisted, err := fileStore.List(); err != nil || len(persisted) != 0 {
		t.Fatalf("persisted bindings after the rollback = %v, %v", persisted, err)
	}
	// The rollback stopped the adapter (UnbindAdapter) and brought it back:
	// the session row is still there for a retry.
	info := pc.infos()
	if info.Status == "not running" || len(info.Sessions) != 1 || info.Sessions[0].SessionID != res.SessionID || info.Sessions[0].Bound {
		t.Fatalf("the adapter must be running and unbound after the rollback: %+v", info)
	}
	if _, err := runPC(t, pc, "bind", res.SessionID, "", false); err != nil {
		t.Fatalf("bind after the store takes writes again: %v", err)
	}
	if b := pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != res.SessionID || b.TargetID != res.SessionID {
		t.Fatalf("binding after the retry = %+v", b)
	}
	// Unbind the session: the adapter stays bound to the workspace. That
	// binding predates the next bind, so a failed session write must leave
	// it alone.
	if _, err := runPC(t, pc, "unbind", res.SessionID, "", false); err != nil {
		t.Fatalf("unbind: %v", err)
	}
	store.refuseSessionWrites(1)
	_, err = runPC(t, pc, "bind", res.SessionID, "", false)
	if err == nil || !strings.HasPrefix(err.Error(), "bind session: ") {
		t.Fatalf("bind on a bound adapter with a refused session write = %v, want bind session: ...", err)
	}
	if b := pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != "" || b.TargetID != "" {
		t.Fatalf("the pre-existing workspace binding must survive the failed bind: %+v", b)
	}
}

// The rollback guard is per workspace, not per adapter (F1 NB1). AdapterBindings
// lists every workspace's row of the adapter and BindExclusive replaces another
// workspace's row with this one, so with an adapter-global guard a bind in W2
// while W1 had the adapter read as "already bound" and the rollback was
// skipped: the failed bind left W2's session-less row behind, and W1's row had
// already been replaced at bind time (the /im one-workspace rule), so W1 lost
// its binding into the bargain. Now W2's row is rolled back. Precisely what the
// file holds afterwards: nothing for the adapter - W1's row is not restored,
// because BindExclusive removed it before the session write ran and the
// rollback (UnbindAdapter) has no copy to put back; that replacement is what a
// successful bind performs too. That is a documented limit, not an oversight
// (F2 #6274 note 4; docs/guide/privateclaw.md, Binding): a faithful restore
// needs a verbatim snapshot/restore manager API - BindChannel would claim W1's
// row for this session, BindAdapterToWorkspace drops its session selection -
// so the two "nothing for the adapter" assertions below are the pin of the
// documented state. Mutation: the guard back to
// len(AdapterBindings) > 0 -> W2's row stays -> RED.
func TestTuiPCBindRollbackIsScopedToThisWorkspace(t *testing.T) {
	pc, mgr, _ := pcHostSetup(t, true)
	res := pcCreate(t, pc, "phone", false)
	fileStore, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &pcSessionWriteRefusingStore{BindingStore: fileStore}
	if err := mgr.SetBindingStore(store); err != nil {
		t.Fatal(err)
	}
	// W1: another workspace the adapter is bound to, with a session of its own.
	w1 := t.TempDir()
	if err := fileStore.Save(im.ChannelBinding{Adapter: "privateclaw", Workspace: w1, TargetID: "sess-w1", ChannelID: "sess-w1"}); err != nil {
		t.Fatal(err)
	}
	rows := mgr.AdapterBindings("privateclaw")
	if len(rows) != 1 {
		t.Fatalf("precondition: the adapter must be bound to W1 only, got %v", rows)
	}
	// The corner: the adapter-global guard reads this as bound, the
	// workspace-scoped one does not (W1 != the session's /tmp/ws).
	if pcBindingNamesWorkspace(rows, "/tmp/ws") {
		t.Fatalf("W1's row %v must not count as this workspace's binding", rows)
	}
	// Bind in W2 with the session write refused.
	store.refuseSessionWrites(1)
	_, err = runPC(t, pc, "bind", res.SessionID, "", false)
	if err == nil || !strings.HasPrefix(err.Error(), "bind session: ") {
		t.Fatalf("bind with a refused session write = %v, want bind session: ...", err)
	}
	if rows := mgr.AdapterBindings("privateclaw"); len(rows) != 0 {
		t.Fatalf("this workspace's row stayed after the failed bind: %v", rows)
	}
	if persisted, err := fileStore.List(); err != nil || len(persisted) != 0 {
		t.Fatalf("persisted bindings after the rollback = %v, %v", persisted, err)
	}
	// The rollback stopped the adapter and brought it back: the session row is
	// still there for a retry, unbound.
	info := pc.infos()
	if info.Status == "not running" || len(info.Sessions) != 1 || info.Sessions[0].SessionID != res.SessionID || info.Sessions[0].Bound {
		t.Fatalf("the adapter must be running and unbound after the rollback: %+v", info)
	}
	if _, err := runPC(t, pc, "bind", res.SessionID, "", false); err != nil {
		t.Fatalf("bind after the store takes writes again: %v", err)
	}
	if b := pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != res.SessionID || b.TargetID != res.SessionID {
		t.Fatalf("binding after the retry = %+v", b)
	}
	if rows := mgr.AdapterBindings("privateclaw"); len(rows) != 1 || !pcBindingNamesWorkspace(rows, "/tmp/ws") {
		t.Fatalf("after the retry this workspace must be the adapter's only binding, got %v", rows)
	}
}

// pcUnbindRefusingStore is the second binding-store seam (F1 NB3), in the
// d3 style: while the refused count is positive, Delete refuses - the
// rollback's UnbindAdapter - so a failed bind's rollback fails after the
// session write already did. It wraps the session-write seam so one store can
// fail the write and then the rollback.
type pcUnbindRefusingStore struct {
	im.BindingStore
	refused atomic.Int32
}

func (s *pcUnbindRefusingStore) refuseDeletes(n int32) { s.refused.Store(n) }

func (s *pcUnbindRefusingStore) Delete(workspace, adapter string) error {
	if s.refused.Add(-1) >= 0 {
		return errors.New("bindings file locked")
	}
	return s.BindingStore.Delete(workspace, adapter)
}

// A failed rollback is reported, not only logged (F1 NB3): the session write
// fails, UnbindAdapter fails too, so the adapter may stay bound to the
// workspace - and the error the page toasts says so, after the session write's
// own message (the primary error stays first: the "bind session:" prefix and
// its wrapped cause still read the same, errors.Is / As on them hold). The
// unbind failed before stopAdapter, so the adapter keeps running and the
// workspace binding is exactly the leftover the sentence names. Mutation:
// rollbackBind back to debug.Log only -> the error is "bind session: ..." alone
// -> RED.
func TestTuiPCBindReportsAFailedRollback(t *testing.T) {
	pc, mgr, _ := pcHostSetup(t, true)
	res := pcCreate(t, pc, "phone", false)
	fileStore, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeStore := &pcSessionWriteRefusingStore{BindingStore: fileStore}
	store := &pcUnbindRefusingStore{BindingStore: writeStore}
	if err := mgr.SetBindingStore(store); err != nil {
		t.Fatal(err)
	}
	writeStore.refuseSessionWrites(1)
	store.refuseDeletes(1)
	_, err = runPC(t, pc, "bind", res.SessionID, "", false)
	if err == nil {
		t.Fatal("bind with a refused session write must fail")
	}
	// The primary error leads and still wraps its cause; the rollback failure
	// follows in the same line, naming what may be left behind.
	if !strings.HasPrefix(err.Error(), "bind session: ") || !strings.HasSuffix(err.Error(), "unbind adapter: bindings file locked") {
		t.Fatalf("bind error = %q, want the session write first and the unbind failure last", err)
	}
	if !strings.Contains(err.Error(), "may stay bound to this workspace") {
		t.Fatalf("bind error = %q, want it to say the adapter may stay bound", err)
	}
	// What the sentence describes is the state on disk: the unbind was refused
	// before stopAdapter ran, so the adapter is up and the session-less
	// workspace binding this bind made is still there.
	if b := pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != "" {
		t.Fatalf("after a refused unbind the workspace binding must still be in place: %+v", b)
	}
	if info := pc.infos(); info.Status == "not running" {
		t.Fatalf("a refused unbind must not stop the adapter: %+v", info)
	}
	// With both seams spent the next bind takes and replaces the leftover.
	if _, err := runPC(t, pc, "bind", res.SessionID, "", false); err != nil {
		t.Fatalf("bind after the store takes writes and deletes again: %v", err)
	}
	if b := pcBindingFor(mgr, "privateclaw"); b == nil || b.ChannelID != res.SessionID {
		t.Fatalf("binding after the retry = %+v", b)
	}
}

// The rollback's restart-failure branch (F2 #6274 note 2): the session write
// fails, UnbindAdapter takes - the rows are deleted and the adapter stopped -
// and the re-run ensure() cannot start the adapter again. The production start
// cannot be made to fail from outside (newPCAdapter never errors;
// StartNamedAdapter refuses only a muted or unconfigured adapter, neither of
// which is possible here), so the start seam fails the one call that is the
// restart: the bind's own ensure found the adapter running and never started
// one. The error leads with the session write, carries the restart failure
// (errors.Is through the fold), and the sentence says the adapter is unbound
// and stopped - the state after UnbindAdapter took and the start did not -
// never the unbind sentence, which describes the opposite state, and never a
// hedge: every restart-failure path leaves the adapter stopped (F3 #6280 note
// 1), so the sentence states it. On disk:
// no row, no adapter. Mutation: rollbackBind ignoring the restart failure (the
// reviewer's `rerr = nil`) -> the fold is gone -> RED; the two sentences
// swapped -> the sentence assertion RED (and the unbind test above with it);
// the sentence back to "may be stopped" -> the hedge assertion RED.
func TestTuiPCBindReportsAFailedRollbackRestart(t *testing.T) {
	pc, mgr, _ := pcHostSetup(t, true)
	res := pcCreate(t, pc, "phone", false)
	fileStore, err := im.NewJSONFileBindingStore(filepath.Join(t.TempDir(), "bindings.json"))
	if err != nil {
		t.Fatal(err)
	}
	store := &pcSessionWriteRefusingStore{BindingStore: fileStore}
	if err := mgr.SetBindingStore(store); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("adapter bootstrap refused")
	starts := 0
	pc.startAdapter = func(context.Context, config.IMConfig, string, *im.Manager) error {
		starts++
		return boom
	}
	store.refuseSessionWrites(1)
	_, err = runPC(t, pc, "bind", res.SessionID, "", false)
	if err == nil || !strings.HasPrefix(err.Error(), "bind session: ") {
		t.Fatalf("bind with a refused session write = %v, want bind session: ...", err)
	}
	if starts != 1 {
		t.Fatalf("the start seam ran %d times, want exactly the rollback's restart", starts)
	}
	// The primary error leads and the restart failure is folded after it,
	// reachable for errors.Is; its text ends the line as the unbind's does.
	if !errors.Is(err, boom) || !strings.HasSuffix(err.Error(), "restart adapter: start adapter \"privateclaw\": adapter bootstrap refused") {
		t.Fatalf("bind error = %q, want the session write first and the restart failure last (errors.Is boom = %v)", err, errors.Is(err, boom))
	}
	if !strings.Contains(err.Error(), "it is unbound and stopped") {
		t.Fatalf("bind error = %q, want it to say the adapter is unbound and stopped", err)
	}
	if strings.Contains(err.Error(), "may stay bound to this workspace") {
		t.Fatalf("bind error = %q: the unbind sentence describes a state the restart failure did not leave", err)
	}
	if strings.Contains(err.Error(), "may be stopped") {
		t.Fatalf("bind error = %q: a failed restart leaves the adapter stopped, so the sentence must state it, not hedge over it", err)
	}
	// What the sentence describes is the state on disk: the unbind took (no
	// row) and the restart did not (no adapter).
	if rows := mgr.AdapterBindings("privateclaw"); len(rows) != 0 {
		t.Fatalf("the rollback must have removed the workspace binding: %v", rows)
	}
	if persisted, err := fileStore.List(); err != nil || len(persisted) != 0 {
		t.Fatalf("persisted bindings after the rollback = %v, %v", persisted, err)
	}
	// "disconnected" is the state the manager records when it stops an adapter
	// (pcRunningAdapterName treats it as not live); no PC adapter is registered.
	if info := pc.infos(); info.Status != "disconnected" || mgr.PCAdapter() != nil {
		t.Fatalf("a failed restart leaves the adapter stopped: %+v", info)
	}
}

// pcRollbackError names the step that failed and what it leaves behind (F2
// #6274 note 2), for every combination rollbackBind can return: the text ends
// with the failed step's own error as the bind error has since NB3, both causes
// are reachable through errors.Is, and the sentence is the step's - the unbind
// sentence only when the unbind failed, the stopped sentence only when the
// restart did. Mutation: the two sentences swapped -> RED; the restart sentence
// hedged ("may be stopped") -> RED.
func TestPCRollbackErrorNamesTheFailedStep(t *testing.T) {
	unbindErr := errors.New("bindings file locked")
	restartErr := errors.New("adapter bootstrap refused")
	for _, tc := range []struct {
		name         string
		err          *pcRollbackError
		wantText     string
		wantSentence string
		notSentence  string
		isUnbind     bool
		isRestart    bool
	}{
		{"unbind only", &pcRollbackError{unbind: unbindErr},
			"unbind adapter: bindings file locked",
			"rolling back the workspace binding failed, the adapter may stay bound to this workspace",
			"unbound and stopped", true, false},
		{"restart only", &pcRollbackError{restart: restartErr},
			"restart adapter: adapter bootstrap refused",
			"the workspace binding was rolled back but the adapter was not restarted: it is unbound and stopped",
			"may stay bound to this workspace", false, true},
		{"both", &pcRollbackError{unbind: unbindErr, restart: restartErr},
			"unbind adapter: bindings file locked; restart adapter: adapter bootstrap refused",
			"rolling back the workspace binding failed and the adapter was not restarted: it may stay bound to this workspace and is stopped",
			"", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error = tc.err
			if got := err.Error(); got != tc.wantText {
				t.Fatalf("Error() = %q, want %q", got, tc.wantText)
			}
			if got := tc.err.Sentence(); got != tc.wantSentence {
				t.Fatalf("Sentence() = %q, want %q", got, tc.wantSentence)
			}
			if tc.notSentence != "" && strings.Contains(tc.err.Sentence(), tc.notSentence) {
				t.Fatalf("Sentence() = %q carries the other step's wording %q", tc.err.Sentence(), tc.notSentence)
			}
			if tc.isRestart && strings.Contains(tc.err.Sentence(), "may be stopped") {
				t.Fatalf("Sentence() = %q hedges over a state the failed restart always leaves (stopped)", tc.err.Sentence())
			}
			if errors.Is(err, unbindErr) != tc.isUnbind || errors.Is(err, restartErr) != tc.isRestart {
				t.Fatalf("errors.Is through the fold: unbind=%v restart=%v, want %v / %v", errors.Is(err, unbindErr), errors.Is(err, restartErr), tc.isUnbind, tc.isRestart)
			}
			// The bind error wraps it once more; both causes still resolve.
			folded := fmt.Errorf("bind session: %w; %s: %w", errors.New("session write"), tc.err.Sentence(), tc.err)
			if errors.Is(folded, unbindErr) != tc.isUnbind || errors.Is(folded, restartErr) != tc.isRestart {
				t.Fatalf("errors.Is through the bind fold: unbind=%v restart=%v, want %v / %v", errors.Is(folded, unbindErr), errors.Is(folded, restartErr), tc.isUnbind, tc.isRestart)
			}
		})
	}
}

// ensure() starts the configured adapter through StartNamedAdapter (the legacy
// page only knew StartPCAdapterOnly, which skips when a privateclaw adapter
// is configured - the configured-but-unbound gap) and otherwise the builtin,
// whose controller is kept and stopped with the runtime.
func TestTuiPCEnsurePicksTheConfiguredAdapterThenTheBuiltin(t *testing.T) {
	pc, mgr, _ := pcHostSetup(t, true)
	pcCreate(t, pc, "phone", false)
	names := map[string]bool{}
	for _, st := range mgr.Snapshot().Adapters {
		if st.Platform == im.PlatformPrivateClaw {
			names[st.Name] = true
		}
	}
	if !names["privateclaw"] || names[pcBuiltinAdapter] {
		t.Fatalf("configured adapter must start under its own name, got %v", names)
	}
	pc.mu.Lock()
	ctrl := pc.ctrl
	pc.mu.Unlock()
	if ctrl != nil {
		t.Fatal("a configured adapter start must not create a builtin controller")
	}

	pcB, mgrB, frB := pcHostSetup(t, false)
	// The builtin adapter has no config entry, so it dials the default relay -
	// here the GGCODE_PC_RELAY_BASE_URL override points that at the fake
	// (L2b d6), so the start path is exercised offline and an eager start
	// would hit the fake, never the public relay. The start is lazy: it dials
	// nothing, and the status line names the override's host.
	t.Setenv("GGCODE_PC_RELAY_BASE_URL", frB.url)
	a, name, err := pcB.ensure(context.Background(), pcB.cfg.IMSnapshot(), pcB.configuredName())
	if err != nil || a == nil || name != pcBuiltinAdapter {
		t.Fatalf("ensure without a config = %v / %q, want the builtin adapter", err, name)
	}
	if seen := frB.seen(); len(seen) != 0 {
		t.Fatalf("the builtin start must be lazy (no relay frame); the fake relay saw %q", seen)
	}
	if pcB.configuredName() != "" {
		t.Fatal("no privateclaw entry may be configured in the builtin case")
	}
	names = map[string]bool{}
	for _, st := range mgrB.Snapshot().Adapters {
		if st.Platform == im.PlatformPrivateClaw {
			names[st.Name] = true
		}
	}
	if !names[pcBuiltinAdapter] {
		t.Fatalf("without a config the builtin adapter must start, got %v", names)
	}
	if info := pcB.infos(); info.Adapter != pcBuiltinAdapter || info.Relay != frB.host {
		t.Fatalf("infos name the adapter %q / relay %q, want the builtin / the override's host %q", info.Adapter, info.Relay, frB.host)
	}
	// "idle" is the lazy start's state; "connected" would mean the start
	// dialed the relay (the connect sends no provider frame, so the frame
	// check above alone could miss it).
	if info := pcB.infos(); info.Status != "idle" {
		t.Fatalf("the builtin start must be lazy: adapter status = %q, want idle", info.Status)
	}
	pcB.mu.Lock()
	ctrl = pcB.ctrl
	pcB.mu.Unlock()
	if ctrl == nil {
		t.Fatal("the builtin controller must be kept (the legacy page dropped it)")
	}
	// The page names the builtin, and stop() is idempotent.
	if got := pcB.adapterName(); got != pcBuiltinAdapter {
		t.Fatalf("adapterName = %q, want the builtin", got)
	}
	if b := pcBindingFor(mgrB, pcBuiltinAdapter); b != nil {
		t.Fatal("ensure must not bind anything by itself")
	}
	pcB.stop()
	pcB.stop()
	pcB.mu.Lock()
	ctrl = pcB.ctrl
	pcB.mu.Unlock()
	if ctrl != nil {
		t.Fatal("stop() must drop the controller")
	}
}

// pcRelayDisplayHost: host only, default when empty, raw text when unparsable.
func TestPCRelayDisplayHost(t *testing.T) {
	for in, want := range map[string]string{
		"":                                       pcDefaultRelayHost,
		"wss://relay.privateclaw.us/ws/provider": "relay.privateclaw.us",
		"http://127.0.0.1:8080":                  "127.0.0.1",
		"https://user:pw@relay.example/x":        "relay.example",
		"relay.example":                          "relay.example",
	} {
		if got := pcRelayDisplayHost(in); got != want {
			t.Errorf("pcRelayDisplayHost(%q) = %q, want %q", in, got, want)
		}
	}
}
