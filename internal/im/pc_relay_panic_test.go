package im

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"sync"
	"testing"
	"time"
)

// pcDecryptExpectError runs pcDecryptPayload and fails the test if it panics
// instead of returning an error. GCM's nonce check is a panic, not an error,
// and a panic unwinding the relay read loop is exactly the zombie this pins.
func pcDecryptExpectError(t *testing.T, sessionID, key string, env *pcEncryptedEnvelope, wantSubstr string) error {
	t.Helper()
	var (
		payload pcPayload
		err     error
	)
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("pcDecryptPayload panicked instead of rejecting the envelope: %v", r)
			}
		}()
		payload, err = pcDecryptPayload(sessionID, key, env)
	}()
	if err == nil {
		t.Fatalf("expected an error, got payload %v", payload)
	}
	if wantSubstr != "" && !strings.Contains(err.Error(), wantSubstr) {
		t.Errorf("error %q does not name the problem (want it to contain %q)", err, wantSubstr)
	}
	return err
}

// TestPCDecryptPayloadRejectsBadIVLength: a hand-built envelope whose IV is
// not exactly pcIVBytes long must be rejected with an error. aesgcm.Open
// PANICS on such a nonce ("crypto/cipher: incorrect nonce length given to
// GCM"), and the relay is an untrusted hop that can forward one at will.
func TestPCDecryptPayloadRejectsBadIVLength(t *testing.T) {
	key, err := pcGenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "sess-iv-length"
	good, err := pcEncryptPayload(sessionID, key, pcPayload{"kind": pcKindUserMessage, "text": "hi", "appId": "app-1"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("iv must be %d bytes", pcIVBytes)

	cases := []struct {
		name string
		iv   []byte
	}{
		{"13-byte IV", make([]byte, pcIVBytes+1)},
		{"11-byte IV", make([]byte, pcIVBytes-1)},
		{"empty IV", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := *good
			env.IV = pcB64.EncodeToString(tc.iv)
			pcDecryptExpectError(t, sessionID, key, &env, want)
		})
	}
}

// TestPCDecryptPayloadRejectsShortSealedPayload: ciphertext+tag must be at
// least the GCM tag (aesgcm.Overhead()) before Open is called, with an error
// that names the lengths rather than a bare authentication failure.
func TestPCDecryptPayloadRejectsShortSealedPayload(t *testing.T) {
	key, err := pcGenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "sess-short-sealed"
	good, err := pcEncryptPayload(sessionID, key, pcPayload{"kind": pcKindUserMessage, "text": "hi", "appId": "app-1"})
	if err != nil {
		t.Fatal(err)
	}

	// The guard is on ciphertext+tag: each case totals fewer than the 16-byte
	// GCM tag. (A full-length ciphertext with a missing tag still totals
	// >= Overhead() and is rejected by Open as an authentication failure.)
	cases := []struct {
		name, ciphertext, tag string
	}{
		{"empty ciphertext and tag", "", ""},
		{"short ciphertext, no tag", pcB64.EncodeToString([]byte("1234567890")), ""},
		{"truncated tag only", "", pcB64.EncodeToString(make([]byte, 15))},
		{"ciphertext plus tag below the tag size", pcB64.EncodeToString([]byte("12345678")), pcB64.EncodeToString(make([]byte, 7))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := *good
			env.Ciphertext = tc.ciphertext
			env.Tag = tc.tag
			pcDecryptExpectError(t, sessionID, key, &env, "sealed payload too short")
		})
	}

	// Boundary: a sealed value of exactly Overhead() bytes (an empty plaintext)
	// is NOT rejected by the length guard - it must reach Open and fail there
	// with an error, proving the guard is "< Overhead", not "<= Overhead".
	t.Run("tag-only sealed payload is not a length error", func(t *testing.T) {
		raw, err := pcDecodeSessionKey(key)
		if err != nil {
			t.Fatal(err)
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			t.Fatal(err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			t.Fatal(err)
		}
		iv := make([]byte, pcIVBytes)
		sealed := gcm.Seal(nil, iv, nil, []byte(sessionID))
		if len(sealed) != gcm.Overhead() {
			t.Fatalf("test setup: sealing empty plaintext should yield exactly Overhead()=%d bytes, got %d", gcm.Overhead(), len(sealed))
		}
		env := &pcEncryptedEnvelope{
			Version: pcEnvelopeVersion,
			IV:      pcB64.EncodeToString(iv),
			Tag:     pcB64.EncodeToString(sealed),
		}
		err = pcDecryptExpectError(t, sessionID, key, env, "")
		if strings.Contains(err.Error(), "too short") {
			t.Errorf("a sealed payload of exactly Overhead() bytes passed the length guard into Open; got length error: %v", err)
		}
	})
}

// TestPCAdapterSurvivesRelayFrameWithBadIV drives the original E2E repro: the
// fake relay sends one relay:frame whose envelope carries a 13-byte IV. Before
// the fix the decrypt panicked inside the read loop goroutine, safego
// swallowed it, and the adapter became a zombie that never read again.
func TestPCAdapterSurvivesRelayFrameWithBadIV(t *testing.T) {
	ts := newPCTestRelayServer(t)
	mgr := NewManager()
	adapter := &pcAdapter{
		name:         "pc-bad-iv",
		manager:      mgr,
		providerID:   "p1",
		relayBaseURL: ts.url,
		sessionTTLMs: 3600000,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	adapter.Start(ctx)
	defer adapter.Close()

	key, err := pcGenerateSessionKey()
	if err != nil {
		t.Fatal(err)
	}
	const sessionID = "sess-bad-iv"
	sess := newPCSession(PCInvite{Version: 1, SessionID: sessionID, SessionKey: key}, "label", false, time.Now().Add(time.Hour))
	adapter.sessions.Store(sessionID, sess)

	client, err := adapter.ensureConnected(context.Background())
	if err != nil {
		t.Fatalf("initial connect: %v", err)
	}

	// The hostile frame: an otherwise valid envelope with an off-length IV.
	good := pcUserFrame(t, sess, "after the bad frame", "cm-good", pcNowISO())
	bad := *good
	bad.IV = pcB64.EncodeToString(make([]byte, pcIVBytes+1))
	conn := ts.latestConn()
	if conn == nil {
		t.Fatal("no server-side connection")
	}
	for i, env := range []*pcEncryptedEnvelope{&bad, good} {
		frame, _ := json.Marshal(pcRelayFrame{Type: pcTypeRelayFrame, SessionID: sessionID, Envelope: *env})
		if err := ts.sendFrame(conn, frame); err != nil {
			t.Fatalf("send frame %d: %v", i, err)
		}
	}

	// The valid frame sent right behind the bad one must still be decrypted
	// and appended: that is the proof the read loop survived the bad frame.
	pcWaitFor(t, 5*time.Second, func() bool { return historyLen(sess) >= 1 },
		"read loop died on the bad-IV frame: the valid frame behind it was never processed")

	sess.mu.RLock()
	turns := len(sess.History)
	text := sess.History[0].Text
	sess.mu.RUnlock()
	if turns != 1 || text != "after the bad frame" {
		t.Fatalf("expected exactly the valid frame in history, got %d turns (first text %q)", turns, text)
	}

	if got := ts.upgrades.Load(); got != 1 {
		t.Fatalf("a rejected frame must not tear the connection down, got %d upgrades", got)
	}
	if !client.isAlive() {
		t.Fatal("relay client must stay alive after a rejected frame")
	}
	mgr.mu.RLock()
	state := mgr.adapters[adapter.name]
	mgr.mu.RUnlock()
	if state.Status != "connected" || !state.Healthy {
		t.Fatalf("expected connected state after a rejected frame, got %+v", state)
	}
}

// TestPCAdapterReconnectsAfterReadLoopPanic injects a panic into the relay
// read path and pins that the client is torn down and the adapter
// reconnects. Before the fix the teardown ran as plain statements after
// ReadLoop returned, so a panic skipped all of them: isAlive() stayed true,
// the conn was never closed and no reconnect ever happened.
func TestPCAdapterReconnectsAfterReadLoopPanic(t *testing.T) {
	ts := newPCTestRelayServer(t)
	mgr := NewManager()
	adapter := &pcAdapter{
		name:         "pc-readloop-panic",
		manager:      mgr,
		providerID:   "p1",
		relayBaseURL: ts.url,
		sessionTTLMs: 3600000,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	adapter.Start(ctx)
	defer adapter.Close()

	// Record every state this adapter publishes so the transient
	// "reconnecting" publication is observed rather than raced.
	var mu sync.Mutex
	var published []AdapterState
	mgr.SetOnUpdate(func(snap StatusSnapshot) {
		mu.Lock()
		defer mu.Unlock()
		for _, st := range snap.Adapters {
			if st.Name == adapter.name {
				published = append(published, st)
			}
		}
	})

	// Wire the first client by hand (what ensureConnected does) so the frame
	// callback panics BEFORE the read loop goroutine exists. That uses only
	// the existing onFrame field: no new seam, no post-connect write race.
	first := newPCRelayClient(pcResolveRelayWSURL(ts.url), "p1")
	first.onFrame = func(string, *pcEncryptedEnvelope) { panic("injected read-path panic") }
	reasons := make(chan string, 1)
	first.onDisconnected = func(reason string) {
		select {
		case reasons <- reason:
		default:
		}
		adapter.handleRelayDisconnected(first, reason)
	}
	if err := first.Connect(ctx); err != nil {
		t.Fatalf("connect: %v", err)
	}
	adapter.mu.Lock()
	adapter.client = first
	adapter.mu.Unlock()
	adapter.publishState(true, "connected", "")

	frame, _ := json.Marshal(pcRelayFrame{Type: pcTypeRelayFrame, SessionID: "sess-any"})
	if err := ts.sendFrame(ts.latestConn(), frame); err != nil {
		t.Fatalf("send frame: %v", err)
	}

	// The panicked read loop must publish the disconnect (naming the panic)
	// instead of leaving a zombie that still reports alive.
	select {
	case reason := <-reasons:
		if !strings.Contains(reason, "panic: injected read-path panic") {
			t.Errorf("disconnect reason must name the panic, got %q", reason)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read loop panic never published a disconnect: onDisconnected was skipped (zombie client)")
	}

	pcWaitFor(t, 5*time.Second, func() bool { return ts.upgrades.Load() >= 2 },
		"adapter did not reconnect after the read loop panic")
	pcWaitFor(t, 5*time.Second, func() bool {
		c := adapter.currentClient()
		return c != nil && c != first && c.isAlive()
	}, "adapter did not replace the panicked relay client")
	if first.isAlive() {
		t.Error("panicked relay client must be torn down: isAlive() still true")
	}

	mu.Lock()
	defer mu.Unlock()
	var sawReconnecting, sawConnected bool
	for _, st := range published {
		switch {
		case st.Status == "reconnecting" && !st.Healthy && strings.Contains(st.LastError, "panic: injected read-path panic"):
			sawReconnecting = true
		case st.Status == "connected" && st.Healthy && sawReconnecting:
			sawConnected = true
		}
	}
	if !sawReconnecting || !sawConnected {
		t.Fatalf("expected a reconnecting publication naming the panic followed by a connected one, got %+v", published)
	}
}

// pcASTCalleeName returns the final identifier of a call's callee
// (x.F -> "F", F -> "F"), or "" for anything else.
func pcASTCalleeName(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

// pcASTCalls reports whether expr's subtree contains a call to name. The
// deferred disconnect publish is wrapped in a closure, so the whole deferred
// expression is inspected.
func pcASTCalls(expr ast.Node, name string) bool {
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok && pcASTCalleeName(call) == name {
			found = true
		}
		return !found
	})
	return found
}

// TestPCRelayReadLoopTearsDownOnPanic pins the structural shape of the relay
// read-loop goroutine: the four teardown steps must be deferred BEFORE
// ReadLoop is entered so they also run while a panic unwinds the goroutine
// (safego recovers it). As plain statements after ReadLoop they were skipped
// on the panic path and the client became a zombie. Deferred calls run LIFO,
// so the execution order is the reverse of the registration order and must
// equal the normal-return sequence.
func TestPCRelayReadLoopTearsDownOnPanic(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "pc_relay_client.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}

	var body *ast.BlockStmt
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 || pcASTCalleeName(call) != "Go" {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Value != `"im.pcRelay.readLoop"` {
			return true
		}
		if fn, ok := call.Args[1].(*ast.FuncLit); ok {
			body = fn.Body
			return false
		}
		return true
	})
	if body == nil {
		t.Fatal(`could not find the safego.Go("im.pcRelay.readLoop", ...) goroutine in pc_relay_client.go`)
	}

	wantOrder := []string{"heartbeatCancel", "lifecycleCancel", "cleanupConn", "onDisconnected"}
	type deferredCall struct {
		name string
		at   int
	}
	var defs []deferredCall
	readLoopAt := -1
	for i, stmt := range body.List {
		if d, ok := stmt.(*ast.DeferStmt); ok {
			for _, name := range wantOrder {
				if pcASTCalls(d.Call, name) {
					defs = append(defs, deferredCall{name, i})
					break
				}
			}
		}
		var call *ast.CallExpr
		switch s := stmt.(type) {
		case *ast.AssignStmt:
			if len(s.Rhs) == 1 {
				call, _ = s.Rhs[0].(*ast.CallExpr)
			}
		case *ast.ExprStmt:
			call, _ = s.X.(*ast.CallExpr)
		}
		if call != nil && pcASTCalleeName(call) == "ReadLoop" {
			readLoopAt = i
		}
	}
	if readLoopAt < 0 {
		t.Fatal("could not find the ReadLoop call in the read-loop goroutine")
	}

	byName := map[string]int{}
	for _, d := range defs {
		byName[d.name] = d.at
	}
	for _, name := range wantOrder {
		at, ok := byName[name]
		switch {
		case !ok:
			t.Errorf("%s is not deferred in the read-loop goroutine: a panic in ReadLoop skips it", name)
		case at > readLoopAt:
			t.Errorf("%s is deferred after ReadLoop is called (stmt %d, ReadLoop at %d): that defer is never registered on the panic path", name, at, readLoopAt)
		}
	}

	var exec []string
	for i := len(defs) - 1; i >= 0; i-- {
		exec = append(exec, defs[i].name)
	}
	if strings.Join(exec, ",") != strings.Join(wantOrder, ",") {
		t.Errorf("deferred teardown execution order = %v, want %v", exec, wantOrder)
	}
}
