package tui2

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

type recordingApprovalBridge struct {
	mu        sync.Mutex
	requested []string
	resolved  []string
}

func (b *recordingApprovalBridge) ApprovalRequested(id, toolName, input string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.requested = append(b.requested, id+"|"+toolName)
}

func (b *recordingApprovalBridge) ApprovalResolved(id, toolName, decision string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.resolved = append(b.resolved, id+"|"+toolName+"|"+decision)
}

func TestApprovalBridgeMirrorsRequestAndExternalResolution(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})

	decisions := make(chan permission.Decision, 1)
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		d := req.OnApproval(ctx, "edit_file", `{"file_path":"demo.go","old_text":"old\n","new_text":"new\n"}`)
		decisions <- d
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	bridge := &recordingApprovalBridge{}
	sh := New(Options{App: app, SessionName: "approval-bridge", Backend: backend, ApprovalBridge: bridge})
	stop := startRun(t, app)
	defer stop()

	typeAndEnter(sim, "edit it")
	waitForUI(t, app, "approval dialog", func() bool { return sh.approval != nil })
	bridge.mu.Lock()
	requested := strings.Join(bridge.requested, ",")
	bridge.mu.Unlock()
	if !strings.Contains(requested, "edit_file") {
		t.Fatalf("bridge did not observe approval request: %q", requested)
	}

	id := uiEval(t, app, func() string {
		if sh.approval == nil {
			return ""
		}
		return sh.approval.id
	})
	if id == "" {
		t.Fatal("approval id is empty")
	}
	if sh.ResolveApprovalByID("wrong-id", permission.Allow, false) {
		t.Fatal("mismatched approval id should not resolve")
	}
	if !sh.ResolveApprovalByID(id, permission.Allow, true) {
		t.Fatal("matching approval id should resolve")
	}
	select {
	case d := <-decisions:
		if d != permission.Allow {
			t.Fatalf("decision = %v want allow", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("external approval resolution did not answer the tool call")
	}
	bridge.mu.Lock()
	resolved := strings.Join(bridge.resolved, ",")
	bridge.mu.Unlock()
	if !strings.Contains(resolved, id+"|edit_file|always") {
		t.Fatalf("bridge did not observe approval result: %q", resolved)
	}
}

func TestApprovalCurrentResolutionFromIM(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})

	decisions := make(chan permission.Decision, 1)
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		d := req.OnApproval(ctx, "bash", `{"command":"ls"}`)
		decisions <- d
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	bridge := &recordingApprovalBridge{}
	sh := New(Options{App: app, SessionName: "approval-im", Backend: backend, ApprovalBridge: bridge})
	stop := startRun(t, app)
	defer stop()

	typeAndEnter(sim, "run ls")
	waitForUI(t, app, "approval dialog", func() bool { return sh.approval != nil })
	if !sh.ResolveCurrentApproval(permission.Deny, false) {
		t.Fatal("current approval should resolve from IM reply")
	}
	select {
	case d := <-decisions:
		if d != permission.Deny {
			t.Fatalf("decision = %v want deny", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("IM approval resolution did not answer the tool call")
	}
	bridge.mu.Lock()
	resolved := strings.Join(bridge.resolved, ",")
	bridge.mu.Unlock()
	if !strings.Contains(resolved, "|bash|deny") {
		t.Fatalf("bridge did not observe IM approval result: %q", resolved)
	}
}
