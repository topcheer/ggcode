package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// installSingleSearchBackend points the backend chain at one provider named
// name whose URL is fixed to url and resets the breaker, cache and degrade
// state, restoring the package defaults when the test ends.
func installSingleSearchBackend(t *testing.T, name, url string) {
	t.Helper()
	oldProviders, oldBackends, oldDegrade := searchProviders, searchBackends, searchDegrade
	searchProviders = []searchProvider{
		{name: name, url: func(string) string { return url }, parse: func(string, int) []searchResult { return nil }},
	}
	searchBackends = &searchBackendState{failures: map[string]int{}, skipUntil: map[string]time.Time{}, cache: map[string]searchCacheEntry{}}
	searchDegrade = &searchHealth{}
	t.Cleanup(func() {
		searchProviders, searchBackends, searchDegrade = oldProviders, oldBackends, oldDegrade
	})
}

// newHangingSearchServer serves a handler that reports the first request on
// started and then holds every request until the client goes away.
func newHangingSearchServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	started := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	return srv, started
}

func assertNoBreakerStrike(t *testing.T, backend string) {
	t.Helper()
	if cd, cooling := searchBackends.cooldownFor(backend); cooling {
		t.Fatalf("backend %q is in cooldown for %s; a caller-side abort must not trip the breaker", backend, cd.Round(time.Second))
	}
	searchBackends.mu.Lock()
	defer searchBackends.mu.Unlock()
	if n := searchBackends.failures[backend]; n != 0 {
		t.Fatalf("backend %q has %d breaker strike(s) from a cancelled call, want 0", backend, n)
	}
}

const testSearchBackend = "test-engine"

// A user pressing Esc cancels the in-flight search. The resulting
// context.Canceled used to be recorded as a backend failure, so every
// cancelled search doubled the cooldown and a few of them locked a healthy
// engine out for up to 30 minutes.
func TestQuerySearchBackends_CancelledContextDoesNotTripBreaker(t *testing.T) {
	srv, started := newHangingSearchServer(t)
	installSingleSearchBackend(t, testSearchBackend, srv.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		results, source := querySearchBackends(ctx, "go context cancellation", 5)
		if len(results) != 0 || source != "" {
			t.Errorf("cancelled search returned results=%v source=%q", results, source)
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backend never received the request")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("querySearchBackends did not return after cancel")
	}
	assertNoBreakerStrike(t, testSearchBackend)
}

// The caller's own deadline expiring is equally not the engine's fault.
func TestQuerySearchBackends_CallerDeadlineDoesNotTripBreaker(t *testing.T) {
	srv, started := newHangingSearchServer(t)
	installSingleSearchBackend(t, testSearchBackend, srv.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		querySearchBackends(ctx, "go context deadline", 5)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backend never received the request")
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("querySearchBackends did not return after the caller deadline")
	}
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("fixture: caller context should have expired, got %v", ctx.Err())
	}
	assertNoBreakerStrike(t, testSearchBackend)
}

// Control: a genuine backend failure (HTTP 500 with a live context) still
// trips the breaker and the next call skips the engine.
func TestQuerySearchBackends_RealFailureStillTripsBreaker(t *testing.T) {
	var mu sync.Mutex
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	installSingleSearchBackend(t, testSearchBackend, srv.URL)

	if results, _ := querySearchBackends(context.Background(), "go context cancellation", 5); len(results) != 0 {
		t.Fatalf("500 must yield no results, got %v", results)
	}
	if cd, cooling := searchBackends.cooldownFor(testSearchBackend); !cooling {
		t.Fatal("a genuine HTTP 500 must still trip the breaker")
	} else if cd < searchBackendMinCooldown-time.Second {
		t.Fatalf("first strike cooldown = %s, want about %s", cd, searchBackendMinCooldown)
	}

	querySearchBackends(context.Background(), "another query", 5)
	mu.Lock()
	defer mu.Unlock()
	if hits != 1 {
		t.Fatalf("cooling backend was contacted again (%d hits), want 1", hits)
	}
}

func TestSearchCallerAborted(t *testing.T) {
	bg := context.Background()
	if searchCallerAborted(bg, errors.New("connection reset")) {
		t.Fatal("an unrelated error with a live context is a backend failure")
	}
	if searchCallerAborted(bg, context.DeadlineExceeded) {
		t.Fatal("the per-backend timeout with a live caller context is a backend failure")
	}
	if !searchCallerAborted(bg, context.Canceled) {
		t.Fatal("context.Canceled must be treated as a caller abort")
	}
	if !searchCallerAborted(bg, fmt.Errorf("Get %q: %w", "https://engine.invalid/q", context.Canceled)) {
		t.Fatal("wrapped context.Canceled must be treated as a caller abort")
	}
	cancelled, cancel := context.WithCancel(bg)
	cancel()
	if !searchCallerAborted(cancelled, errors.New("something else")) {
		t.Fatal("a done caller context must be treated as a caller abort whatever the error")
	}
}

// The consecutive-empty streak behind the [search-degraded] advisory must not
// grow on a cancelled call either: the backends never got the chance to answer.
func TestWebSearchExecute_CancelledContextDoesNotExtendDegradeStreak(t *testing.T) {
	srv, started := newHangingSearchServer(t)
	installSingleSearchBackend(t, testSearchBackend, srv.URL)

	// Two genuine empties: one more would cross the advisory threshold.
	recordSearchEmpty()
	recordSearchEmpty()

	input, err := json.Marshal(map[string]any{"query": "go context cancellation"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if res, err := (WebSearch{}).Execute(ctx, input); err != nil || !res.IsError && res.Content == "" {
			t.Errorf("Execute = %+v, %v", res, err)
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("backend never received the request")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Execute did not return after cancel")
	}

	searchDegrade.mu.Lock()
	n := searchDegrade.consecutiveEmpties
	searchDegrade.mu.Unlock()
	if n != 2 {
		t.Fatalf("cancelled call moved the degrade streak to %d, want it unchanged at 2", n)
	}
	assertNoBreakerStrike(t, testSearchBackend)

	// Control: a third genuine empty does raise the advisory.
	if advisory := recordSearchOutcome(0); !strings.Contains(advisory, "search-degraded") {
		t.Fatalf("third genuine empty must raise the advisory, got %q", advisory)
	}
}
