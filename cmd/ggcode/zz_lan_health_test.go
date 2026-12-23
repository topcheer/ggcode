package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// tui2-retirement S4#38: the runtime hands the LAN hub the run-health
// reporter, the health prober and the seat's model the legacy TUI registered
// (internal/tui/lanchat_panel.go:57-74). A peer therefore sees the model this
// seat runs and a quota / auth / rate-limit status instead of a silent "ok".

func newLanHealthHub(t *testing.T) *lanchat.Hub {
	t.Helper()
	hub := lanchat.NewHub("health-node", "tui", "http://health", "test-key",
		lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{})
	t.Cleanup(hub.Close)
	return hub
}

// lanHealthTestProvider answers the probe ("ping") and fails real runs with
// runErr when it is set, so the agent's epilogue reports that failure.
type lanHealthTestProvider struct {
	pings  atomic.Int32
	runErr error
}

func (p *lanHealthTestProvider) Name() string { return "lan-health-test" }

func (p *lanHealthTestProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	p.pings.Add(1)
	return &provider.ChatResponse{}, nil
}

func (p *lanHealthTestProvider) ChatStream(context.Context, []provider.Message, []provider.ToolDefinition) (<-chan provider.StreamEvent, error) {
	if p.runErr != nil {
		return nil, p.runErr
	}
	ch := make(chan provider.StreamEvent)
	close(ch)
	return ch, nil
}

func (p *lanHealthTestProvider) CountTokens(context.Context, []provider.Message) (int, error) {
	return 0, nil
}

func TestLanChatRunHealthHandlerMapsRunOutcomes(t *testing.T) {
	hub := newLanHealthHub(t)
	report := lanChatRunHealthHandler(hub)
	if got := hub.AgentStatus(); got != lanchat.AgentStatusOK {
		t.Fatalf("fresh hub status = %q, want ok", got)
	}
	report(errors.New("429: exceeded your current quota"))
	if got := hub.AgentStatus(); got != lanchat.AgentStatusQuota {
		t.Fatalf("after a quota failure status = %q, want %q", got, lanchat.AgentStatusQuota)
	}
	report(nil)
	if got := hub.AgentStatus(); got != lanchat.AgentStatusOK {
		t.Fatalf("after a successful run status = %q, want ok", got)
	}
	report(errors.New("401 unauthorized"))
	if got := hub.AgentStatus(); got != lanchat.AgentStatusAuth {
		t.Fatalf("after an auth failure status = %q, want %q", got, lanchat.AgentStatusAuth)
	}
	report(nil)
	// Rate limits degrade only after the hub's own hysteresis (two in a row).
	report(errors.New("rate limit exceeded, retry after 30s"))
	if got := hub.AgentStatus(); got != lanchat.AgentStatusOK {
		t.Fatalf("after one rate-limit failure status = %q, want ok (hysteresis)", got)
	}
	report(errors.New("rate limit exceeded, retry after 30s"))
	if got := hub.AgentStatus(); got != lanchat.AgentStatusRateLimited {
		t.Fatalf("after two rate-limit failures status = %q, want %q", got, lanchat.AgentStatusRateLimited)
	}
	// A network failure never degrades the seat.
	report(nil)
	report(errors.New("dial tcp: connection refused"))
	if got := hub.AgentStatus(); got != lanchat.AgentStatusOK {
		t.Fatalf("after a network failure status = %q, want ok", got)
	}
	// No hub, no panic.
	lanChatRunHealthHandler(nil)(errors.New("401 unauthorized"))
}

func TestLanChatHealthProberDelegatesToTheAgent(t *testing.T) {
	if err := lanChatHealthProber(nil)(context.Background()); err == nil || err.Error() != "agent not ready" {
		t.Fatalf("prober without an agent = %v, want \"agent not ready\"", err)
	}
	prov := &lanHealthTestProvider{}
	ag := agent.NewAgent(prov, toolpkg.NewRegistry(), "", 1)
	probe := lanChatHealthProber(ag)
	if err := probe(context.Background()); err != nil {
		t.Fatalf("probe through a healthy provider = %v, want nil", err)
	}
	if got := prov.pings.Load(); got != 1 {
		t.Fatalf("provider pings = %d, want 1", got)
	}
	failing := &lanHealthTestProvider{runErr: errors.New("429: exceeded your current quota")}
	ag2 := agent.NewAgent(failing, toolpkg.NewRegistry(), "", 1)
	// The probe uses Chat, not ChatStream; a failing Chat surfaces as is.
	if err := lanChatHealthProber(ag2)(context.Background()); err != nil {
		t.Fatalf("probe with a healthy Chat path = %v, want nil", err)
	}
}

func TestLanChatHealthProberSurfacesProviderErrors(t *testing.T) {
	prov := &lanHealthFailChatProvider{}
	ag := agent.NewAgent(prov, toolpkg.NewRegistry(), "", 1)
	err := lanChatHealthProber(ag)(context.Background())
	if err == nil || provider.ClassifyLLMError(err) != provider.FailureAuth {
		t.Fatalf("probe through a failing provider = %v, want an auth-class error", err)
	}
}

type lanHealthFailChatProvider struct{ lanHealthTestProvider }

func (p *lanHealthFailChatProvider) Chat(context.Context, []provider.Message, []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return nil, errors.New("401 unauthorized")
}

func TestWireOpenTUILanChatHealthSetsModelAndReporter(t *testing.T) {
	hub := newLanHealthHub(t)
	cfg := &config.Config{Model: "glm-5.4"}
	// The agent rewrites provider failures on the way out (a 429 becomes
	// "Rate limited (429) ...", the hub's hysteresis class), so an auth
	// failure is the immediate signal here.
	prov := &lanHealthTestProvider{runErr: errors.New("401 unauthorized")}
	ag := agent.NewAgent(prov, toolpkg.NewRegistry(), "", 1)
	wireOpenTUILanChatHealth(hub, ag, cfg)
	if got := hub.SelfParticipant().Model; got != "glm-5.4" {
		t.Fatalf("presence model = %q, want the config model", got)
	}
	// The reporter is attached to the agent: one failed run degrades the seat.
	runErr := ag.RunStream(context.Background(), "hello", func(provider.StreamEvent) {})
	if runErr == nil {
		t.Fatal("run against a failing provider succeeded, want an error")
	}
	if got := hub.AgentStatus(); got != lanchat.AgentStatusAuth {
		t.Fatalf("status after a failed run (%v) = %q, want %q (reporter not wired)", runErr, got, lanchat.AgentStatusAuth)
	}
	// Without an agent the model is still advertised and nothing panics.
	hub2 := newLanHealthHub(t)
	wireOpenTUILanChatHealth(hub2, nil, cfg)
	if got := hub2.SelfParticipant().Model; got != "glm-5.4" {
		t.Fatalf("presence model without an agent = %q, want the config model", got)
	}
	wireOpenTUILanChatHealth(nil, ag, cfg)
}

func TestLanChatEffectiveModelFollowsTheSession(t *testing.T) {
	if got := lanChatEffectiveModel(nil, nil); got != "" {
		t.Fatalf("model without config = %q, want empty", got)
	}
	cfg := &config.Config{Model: "glm-5.4"}
	if got := lanChatEffectiveModel(cfg, nil); got != "glm-5.4" {
		t.Fatalf("model without a session = %q, want the config model", got)
	}
	if got := lanChatEffectiveModel(cfg, &session.Session{Model: " glm-5.3 "}); got != "glm-5.3" {
		t.Fatalf("model with a session selection = %q, want the session model trimmed", got)
	}
	if got := lanChatEffectiveModel(cfg, &session.Session{Model: "  "}); got != "glm-5.4" {
		t.Fatalf("model with a blank session selection = %q, want the config model", got)
	}
}
