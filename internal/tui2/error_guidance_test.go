package tui2

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

func TestProviderErrorGuidance(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "401", err: errors.New("401 Unauthorized: invalid api key"), want: "Auth failed"},
		{name: "403", err: errors.New("403 Forbidden"), want: "Auth failed"},
		{name: "429", err: errors.New("429 Too Many Requests"), want: "Rate/quota limited"},
		{name: "context", err: errors.New("context_length_exceeded: maximum context length"), want: "Context window exceeded"},
		{name: "notfound", err: errors.New("404 model not found"), want: "Model or endpoint not found"},
		{name: "network", err: errors.New("connection reset by peer"), want: "Network or timeout failure"},
		{name: "timeout", err: errors.New("context deadline exceeded"), want: "Network or timeout failure"},
		{name: "server", err: errors.New("503 Service Unavailable"), want: "Provider temporarily unavailable"},
		{name: "generic", err: errors.New("something unexpected happened"), want: ""},
		{name: "nil", err: nil, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := providerErrorGuidance(tc.err); (tc.want == "" && got != "") || (tc.want != "" && !strings.Contains(got, tc.want)) {
				t.Fatalf("providerErrorGuidance(%v) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

func TestAuthErrorShowsGuidanceAndRetry(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{}
	var attempts atomic.Int64
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		if attempts.Add(1) == 1 {
			return errors.New("401 Unauthorized: invalid api key")
		}
		return nil
	}
	sh := New(Options{App: app, SessionName: "auth-error", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello")
	waitText(t, app, sim, "401 Unauthorized")
	waitText(t, app, sim, "Auth failed")
	waitText(t, app, sim, "/model")

	typeAndEnter(sim, "/retry")
	waitForUI(t, app, "retry runs immediately after auth error", func() bool {
		return attempts.Load() == 2 && !sh.running
	})
}

func TestRateLimitErrorShowsGuidance(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{runErr: errors.New("429 Too Many Requests")}
	sh := New(Options{App: app, SessionName: "rate-error", Backend: backend})
	_ = sh
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello")
	waitText(t, app, sim, "429 Too Many Requests")
	waitText(t, app, sim, "Rate/quota limited")
	waitText(t, app, sim, "/retry")
}

func TestGenericErrorHasNoGuidance(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{runErr: errors.New("something unexpected happened")}
	sh := New(Options{App: app, SessionName: "generic-error", Backend: backend})
	_ = sh
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello")
	// Generic errors keep their (redacted) text under the friendly title.
	waitText(t, app, sim, "Request failed")
	waitText(t, app, sim, "Raw error: something unexpected")
	waitNoText(t, app, sim, "Auth failed")
	waitNoText(t, app, sim, "Rate/quota limited")
	waitNoText(t, app, sim, "Network or timeout")
}
