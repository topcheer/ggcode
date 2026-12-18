package a2a

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func delegationDepthOf(t *testing.T, meta json.RawMessage) int {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(meta, &m); err != nil {
		t.Fatalf("message metadata is not a JSON object: %v\n%s", err, meta)
	}
	var d delegationPayload
	if err := json.Unmarshal(m[MetadataKeyDelegation], &d); err != nil {
		t.Fatalf("delegation payload: %v\n%s", err, meta)
	}
	return d.DelegationDepth
}

// delegationHop sends a message that carries the delegation metadata the
// hop received (what a relaying instance forwards) and returns the
// metadata the wire carried.
func delegationHop(t *testing.T, srv *httptest.Server, body *atomic.Value, principal string, incoming json.RawMessage) json.RawMessage {
	t.Helper()
	c := NewClient(srv.URL, "")
	c.SetDelegation(principal, "delegated work")
	if _, err := c.SendMessageWithConfig(ctxBG(), SendMessageParams{
		Message: Message{
			Role:      "user",
			MessageID: generateID(),
			Parts:     []Part{{Kind: "text", Text: "hi"}},
			Metadata:  incoming,
		},
		Skill: "code-edit",
	}); err != nil {
		t.Fatalf("SendMessageWithConfig: %v", err)
	}
	raw, _ := body.Load().(string)
	var req struct {
		Params SendMessageParams `json:"params"`
	}
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatalf("unmarshal request: %v\n%s", err, raw)
	}
	return req.Params.Message.Metadata
}

// The client used to stamp delegation-depth=1 on every message, so a chain
// A -> B -> C never counted past the first hop and MaxDepth was inert.
func TestClientDelegationDepthIncrementsPerHop(t *testing.T) {
	var body atomic.Value
	srv := newDelegationCaptureServer(t, &body)
	defer srv.Close()

	hop1 := delegationHop(t, srv, &body, "alice", nil)
	hop2 := delegationHop(t, srv, &body, "bob", hop1)
	hop3 := delegationHop(t, srv, &body, "carol", hop2)
	for i, meta := range []json.RawMessage{hop1, hop2, hop3} {
		if d := delegationDepthOf(t, meta); d != i+1 {
			t.Fatalf("hop %d declared depth %d, want %d\n%s", i+1, d, i+1, meta)
		}
	}

	// MaxDepth=2 admits the first two hops and rejects the third.
	s := &Server{delegation: DelegationPolicy{MaxDepth: 2}}
	for i, meta := range []json.RawMessage{hop1, hop2} {
		rr := httptest.NewRecorder()
		if !s.checkDelegation(rr, json.RawMessage(`1`), &Message{Metadata: meta}) {
			t.Fatalf("hop %d rejected under MaxDepth=2: %s", i+1, rr.Body.String())
		}
	}
	rr := httptest.NewRecorder()
	if s.checkDelegation(rr, json.RawMessage(`1`), &Message{Metadata: hop3}) {
		t.Fatal("hop 3 must exceed MaxDepth=2")
	}
	if !strings.Contains(rr.Body.String(), "delegation-depth 3 exceeds max 2") {
		t.Fatalf("unexpected rejection body: %s", rr.Body.String())
	}
}

// A forged depth near the int range must not wrap around to a small
// (acceptable) value when the hop increments it.
func TestClientDelegationDepthForgedDeepIsNotIncremented(t *testing.T) {
	var body atomic.Value
	srv := newDelegationCaptureServer(t, &body)
	defer srv.Close()

	forged, _ := json.Marshal(map[string]json.RawMessage{
		MetadataKeyDelegation: json.RawMessage(`{"delegation-depth":` + jsonInt(math.MaxInt) + `}`),
	})
	out := delegationHop(t, srv, &body, "mallory", forged)
	if d := delegationDepthOf(t, out); d != math.MaxInt {
		t.Fatalf("forged depth became %d, want it forwarded unchanged (%d)", d, math.MaxInt)
	}
	s := &Server{delegation: DelegationPolicy{MaxDepth: 2}}
	rr := httptest.NewRecorder()
	if s.checkDelegation(rr, json.RawMessage(`1`), &Message{Metadata: out}) {
		t.Fatal("a MaxInt depth must be rejected by a MaxDepth policy")
	}
}

func jsonInt(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}
