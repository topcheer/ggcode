package acp

import (
	"strings"
	"testing"
	"time"
)

func TestIssue669DeliverResponseNumericStillWorks(t *testing.T) {
	tr := NewTransport(strings.NewReader(""), &strings.Builder{})
	id := tr.nextID.Add(1)
	ch := registerPendingAndGet(t, tr, id)

	resp := &JSONRPCResponse{ID: float64(id)}
	tr.DeliverResponse(resp)

	select {
	case got := <-ch:
		if got != resp {
			t.Fatalf("received wrong response")
		}
	case <-time.After(time.Second):
		t.Fatalf("numeric id response was not delivered")
	}
}

func registerPendingAndGet(t *testing.T, tr *Transport, id int64) chan *JSONRPCResponse {
	t.Helper()
	ch := make(chan *JSONRPCResponse, 1)
	tr.pendingMu.Lock()
	tr.pending[id] = ch
	tr.pendingMu.Unlock()
	return ch
}
