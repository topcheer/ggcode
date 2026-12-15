package tool

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// gateProbeRunCommand stands in for run_command inside the sandbox and
// records whether it ran.
type gateProbeRunCommand struct{ ran int }

func (g *gateProbeRunCommand) Name() string        { return "run_command" }
func (g *gateProbeRunCommand) Description() string { return "records that it ran" }
func (g *gateProbeRunCommand) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (g *gateProbeRunCommand) Execute(context.Context, json.RawMessage) (Result, error) {
	g.ran++
	return Result{Content: "ran"}, nil
}

// The sandbox runs a tool itself instead of going through the caller's
// pipeline, so the caller's gate has to be asked here too: a command the
// user refused is refused wherever it is launched from.
func TestCodeExecution_AsksTheCallersGateBeforeAToolRuns(t *testing.T) {
	const code = `{"code":"return await tools.run_command({command: \"git push --force\", description: \"push\"});"}`
	for _, tc := range []struct {
		name    string
		gated   bool
		wantRan int
	}{
		{name: "gated", gated: true, wantRan: 0},
		{name: "not gated", wantRan: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &gateProbeRunCommand{}
			reg := NewRegistry()
			reg.Register(probe)
			ctx := context.Background()
			if tc.gated {
				ctx = WithToolGate(ctx, func(toolName string, args json.RawMessage) string {
					if toolName != "run_command" || !strings.Contains(string(args), "git push --force") {
						return ""
					}
					return "blocked by a persisted refusal (test)"
				})
			}
			res, err := CodeExecution{Registry: reg}.Execute(ctx, json.RawMessage(code))
			if probe.ran != tc.wantRan {
				t.Fatalf("the tool ran %d time(s), want %d", probe.ran, tc.wantRan)
			}
			if !tc.gated {
				if err != nil || res.IsError {
					t.Fatalf("ungated call failed: err=%v result=%+v", err, res)
				}
				return
			}
			got := res.Content
			if err != nil {
				got += err.Error()
			}
			if !strings.Contains(got, "blocked by a persisted refusal") {
				t.Fatalf("the gate's reason did not reach the caller: err=%v result=%q", err, res.Content)
			}
		})
	}
}
