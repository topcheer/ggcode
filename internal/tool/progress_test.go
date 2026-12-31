package tool

import (
	"context"
	"strings"
	"testing"
	"time"
)

// EmitProgress fans a ProgressEvent out to whichever consumer the ctx
// carries. Folds the former TestEmitProgressStructuredConsumer,
// TestEmitProgressNoConsumer, TestEmitProgressStructuredWinsOverLegacy and
// TestEmitProgressLegacyFallback.
func TestEmitProgressFanOut(t *testing.T) {
	tests := []struct {
		name string
		fn   func(t *testing.T, name string)
	}{
		{name: "StructuredConsumer", fn: func(t *testing.T, name string) {
			var got ProgressEvent
			ctx := context.WithValue(context.Background(), ProgressEmitterKey{}, ProgressEmitter(func(ev ProgressEvent) { got = ev }))
			EmitProgress(ctx, ProgressEvent{ToolName: "wait_agent", Phase: PhaseWaiting, Message: "running tests"})
			if got.Phase != PhaseWaiting || got.Message != "running tests" {
				t.Errorf("%s: structured consumer did not receive event: %+v", name, got)
			}
			if got.TS.IsZero() {
				t.Errorf("%s: TS must be defaulted", name)
			}
		}},
		// Nil-safety of the fan-out: no consumer at all, a typed-nil emitter or
		// legacy func stored in ctx, and a nil ctx must all be silent no-ops. The
		// only failure mode is a panic, which is exactly the regression this pins
		// (dropping an `!= nil` guard dereferences a nil func).
		{name: "NoConsumerNoPanic", fn: func(_ *testing.T, _ string) {
			EmitProgress(context.Background(), ProgressEvent{Message: "x"})
			EmitProgress(nil, ProgressEvent{Message: "x"})
			EmitProgress(context.WithValue(context.Background(), ProgressEmitterKey{}, ProgressEmitter(nil)), ProgressEvent{Message: "x"})
			EmitProgress(context.WithValue(context.Background(), ToolProgressKey{}, ToolProgressFunc(nil)), ProgressEvent{Message: "x"})
		}},
		{name: "StructuredWinsOverLegacy", fn: func(t *testing.T, name string) {
			structured := false
			legacy := false
			ctx := context.WithValue(context.Background(), ToolProgressKey{}, ToolProgressFunc(func(_, _, _ string) { legacy = true }))
			ctx = context.WithValue(ctx, ProgressEmitterKey{}, ProgressEmitter(func(ev ProgressEvent) { structured = true }))
			EmitProgress(ctx, ProgressEvent{Message: "x"})
			if !structured || legacy {
				t.Errorf("%s: structured emitter must take precedence over legacy pipe", name)
			}
		}},
		{name: "LegacyFallback", fn: func(t *testing.T, name string) {
			var lines []string
			ctx := context.WithValue(context.Background(), ToolProgressKey{}, ToolProgressFunc(func(id, name, out string) {
				lines = append(lines, name+"|"+out)
			}))
			p := 42.5
			eta := 30 * time.Second
			EmitProgress(ctx, ProgressEvent{ToolName: "wait_agent", Phase: PhaseWaiting, Message: "building", Percent: &p, ETA: &eta})
			if len(lines) != 1 {
				t.Fatalf("%s: legacy fallback must fire once, got %d", name, len(lines))
			}
			if !strings.Contains(lines[0], "[waiting] building (42%") || !strings.Contains(lines[0], "~30s remaining") {
				t.Errorf("%s: rendered line missing structure: %q", name, lines[0])
			}
		}},
	}
	for _, tt := range tests {
		tt.fn(t, tt.name)
	}
}

func TestProgressEventRenderIndeterminate(t *testing.T) {
	ev := ProgressEvent{Phase: PhaseRunning, Message: "scanning"}
	if r := ev.Render(); r != "[running] scanning" {
		t.Fatalf("indeterminate render wrong: %q", r)
	}
}
