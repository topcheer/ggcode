package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/provider"
)

// usageStreamProvider answers each ChatStream call with the next scripted
// event slice - the shape every real provider streams: text deltas, then a
// Done event carrying the call's token usage. Chat is refused on purpose:
// screen_agent streams (ScreenAgentTool.chat), and a test that reached Chat
// would be exercising the wrong path.
type usageStreamProvider struct {
	mu      sync.Mutex
	scripts [][]provider.StreamEvent
	calls   int
}

func (p *usageStreamProvider) Name() string { return "usage-stream" }

func (p *usageStreamProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, errors.New("usageStreamProvider: Chat is not wired, screen_agent streams")
}

func (p *usageStreamProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func (p *usageStreamProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.calls >= len(p.scripts) {
		return nil, fmt.Errorf("usageStreamProvider: call %d has no script (%d scripted)", p.calls+1, len(p.scripts))
	}
	script := p.scripts[p.calls]
	p.calls++
	ch := make(chan provider.StreamEvent, len(script))
	for _, ev := range script {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

func (p *usageStreamProvider) callsMade() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// usageScript is one streamed answer: the text, then Done with the usage.
func usageScript(text string, usage *provider.TokenUsage) []provider.StreamEvent {
	return []provider.StreamEvent{
		{Type: provider.StreamEventText, Text: text},
		{Type: provider.StreamEventDone, Usage: usage},
	}
}

// usageCollector records what OnUsage receives, in order.
type usageCollector struct {
	got []provider.TokenUsage
}

func (c *usageCollector) cb(u provider.TokenUsage) { c.got = append(c.got, u) }

// TestScreenAgentChatForwardsStreamUsage pins the forwarding itself: every
// event carrying a usage report reaches OnUsage exactly once, in stream
// order; a Done without usage, a stream that ends without Done and an error
// event forward nothing, and a nil callback neither forwards nor panics.
// Before the callback existed chat() read text only, so a run's inner calls
// (planner, verifier, fast-model score and replan decision - up to 40 rounds
// plus their checks) never reached /cost or the session totals (#6285).
func TestScreenAgentChatForwardsStreamUsage(t *testing.T) {
	a := provider.TokenUsage{InputTokens: 11, OutputTokens: 2, CacheRead: 3, CacheWrite: 1, PromptTokensTotal: 14}
	b := provider.TokenUsage{InputTokens: 22}
	for _, c := range []struct {
		name        string
		events      []provider.StreamEvent
		nilCallback bool
		want        []provider.TokenUsage
		wantText    string
		wantErr     bool
	}{
		{name: "usage on done", events: usageScript("done", &a), want: []provider.TokenUsage{a}, wantText: "done"},
		{name: "usage on an earlier event is forwarded too", events: []provider.StreamEvent{{Type: provider.StreamEventText, Text: "x", Usage: &b}, {Type: provider.StreamEventDone}}, want: []provider.TokenUsage{b}, wantText: "x"},
		{name: "done without usage", events: []provider.StreamEvent{{Type: provider.StreamEventText, Text: "ok"}, {Type: provider.StreamEventDone}}, want: nil, wantText: "ok"},
		{name: "stream ends without done", events: []provider.StreamEvent{{Type: provider.StreamEventText, Text: "partial"}}, want: nil, wantText: "partial"},
		{name: "error event", events: []provider.StreamEvent{{Type: provider.StreamEventText, Text: "cut"}, {Type: provider.StreamEventError, Error: errors.New("boom")}}, want: nil, wantText: "cut", wantErr: true},
		{name: "nil callback", events: usageScript("done", &a), nilCallback: true, want: nil, wantText: "done"},
	} {
		p := &usageStreamProvider{scripts: [][]provider.StreamEvent{c.events}}
		col := &usageCollector{}
		tool := ScreenAgentTool{Provider: p}
		if !c.nilCallback {
			tool.OnUsage = col.cb
		}
		text, err := tool.chat(context.Background(), p, []provider.Message{{Role: "user", Content: []provider.ContentBlock{provider.TextBlock("go")}}})
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, want err %v", c.name, err, c.wantErr)
		}
		if text != c.wantText {
			t.Errorf("%s: text = %q, want %q", c.name, text, c.wantText)
		}
		if !reflect.DeepEqual(col.got, c.want) {
			t.Errorf("%s: OnUsage got %+v, want %+v", c.name, col.got, c.want)
		}
	}
}

// TestScreenAgentRunForwardsNestedUsage runs whole screen_agent turns through
// the real streaming path (no chatFn seam) with a fast model and a screen
// that changes under the planner, so each kind of inner call happens once and
// must reach OnUsage exactly once, in order:
//   - "dry run": planner round, replan decision (fast model keeps the plan),
//     fast-model risk score of the click, second planner round ("done"). The
//     verifier is skipped in a dry run, by design.
//   - "live run": a note + done plan never reaches desktop_control, so the
//     run is hermetic while the done verifier (fast model) does run.
//
// The forwarded reports are what a sink such as tui2.AgentBackend.RecordUsage
// adds into the session totals /cost reads, so "each inner call exactly once"
// is the whole accounting contract; a nil callback runs the same turn
// unchanged.
func TestScreenAgentRunForwardsNestedUsage(t *testing.T) {
	plan1 := provider.TokenUsage{InputTokens: 1200, OutputTokens: 18, CacheRead: 300}
	decide := provider.TokenUsage{InputTokens: 90, OutputTokens: 4}
	score := provider.TokenUsage{InputTokens: 80, OutputTokens: 6}
	plan2 := provider.TokenUsage{InputTokens: 1300, OutputTokens: 12, CacheRead: 350}
	verify := provider.TokenUsage{InputTokens: 700, OutputTokens: 9}
	dryScripts := [][]provider.StreamEvent{
		usageScript("click 10 20", &plan1),
		usageScript(`{"replan": false}`, &decide),
		usageScript(`{"risk": 1, "reason": "a navigation click"}`, &score),
		usageScript("done saved", &plan2),
	}
	liveScripts := [][]provider.StreamEvent{
		usageScript("note opening\nnote more\ndone saved", &plan1),
		usageScript(`{"replan": false}`, &decide),
		usageScript("VERIFIED\nthe observation shows the result", &verify),
	}
	for _, c := range []struct {
		name        string
		params      string
		scripts     [][]provider.StreamEvent
		nilCallback bool
		want        []provider.TokenUsage
		wantCalls   string
	}{
		{name: "dry run: planner, replan decision, risk score, planner", params: `{"task":"click it","dry_run":true,"fast_model":"fast-1","risk_timeout_ms":2000,"max_steps":3}`, scripts: dryScripts, want: []provider.TokenUsage{plan1, decide, score, plan2}, wantCalls: "2 planner calls"},
		{name: "live run: planner, replan decision, verifier", params: `{"task":"note it","fast_model":"fast-1","risk_timeout_ms":2000,"max_steps":3}`, scripts: liveScripts, want: []provider.TokenUsage{plan1, decide, verify}, wantCalls: "1 planner calls"},
		{name: "dry run with a nil callback", params: `{"task":"click it","dry_run":true,"fast_model":"fast-1","risk_timeout_ms":2000,"max_steps":3}`, scripts: dryScripts, nilCallback: true, want: nil, wantCalls: "2 planner calls"},
	} {
		p := &usageStreamProvider{scripts: c.scripts}
		col := &usageCollector{}
		probes := 0
		tool := ScreenAgentTool{
			Provider: p,
			observeFn: func(context.Context, desktopParams) (Result, error) {
				return Result{Content: "Observed 120ms after observe\n@e1 button Save\n@e2 field"}, nil
			},
			probeFn: func(context.Context) ([]uint8, int, int, bool) {
				probes++
				// The baseline probe sees a dark screen, every later one a
				// bright screen: the planner was "slow" once, then it is stable.
				thumb := make([]uint8, 96*60)
				if probes >= 2 {
					for i := range thumb {
						thumb[i] = 255
					}
				}
				return thumb, 1368, 2432, true
			},
			sleepFn: func(context.Context, time.Duration) error { return nil },
		}
		if !c.nilCallback {
			tool.OnUsage = col.cb
		}
		res, err := tool.Execute(context.Background(), json.RawMessage(c.params))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if res.IsError || !strings.Contains(res.Content, "status: done") || !strings.Contains(res.Content, c.wantCalls) {
			t.Errorf("%s: the run did not finish as scripted: %+v", c.name, res)
		}
		if got := p.callsMade(); got != len(c.scripts) {
			t.Errorf("%s: %d inner model calls, want %d: %q", c.name, got, len(c.scripts), res.Content)
		}
		if !reflect.DeepEqual(col.got, c.want) {
			t.Errorf("%s: OnUsage got %+v (%d calls), want %+v (%d calls)", c.name, col.got, len(col.got), c.want, len(c.want))
		}
	}
}
