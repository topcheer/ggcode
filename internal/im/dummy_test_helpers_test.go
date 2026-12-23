package im

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// startDummyAdapterForTest starts the dummy adapter through the real
// StartNamedAdapter path and returns its HTTP base URL. The adapter writes the
// address to Extra["port_file"] once it is listening (after its auto-bind), so
// the binding exists by the time this returns. The adapter stops with the test.
func startDummyAdapterForTest(t *testing.T, mgr *Manager, name string) string {
	t.Helper()
	portFile := filepath.Join(t.TempDir(), name+".port")
	cfg := config.IMConfig{Adapters: map[string]config.IMAdapterConfig{
		name: {Enabled: true, Platform: string(PlatformDummy), Extra: map[string]interface{}{"port_file": portFile}},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = StartNamedAdapter(ctx, cfg, name, mgr) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(portFile)
		if err == nil {
			addr := strings.TrimSpace(strings.SplitN(string(data), "\n", 2)[0])
			if addr != "" {
				return "http://" + addr
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("dummy adapter %q did not report its address in %s", name, portFile)
	return ""
}

// dummyEvent is one /events SSE payload of the dummy adapter: "text" and
// "round_done" carry content, "tool_result" the tool name, result and error
// flag. The "hello" event has no kind.
type dummyEvent struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
	Tool    string `json:"tool"`
	Result  string `json:"result"`
	IsError bool   `json:"is_error"`
}

// readDummyEventStream opens GET /events (replaying the whole buffer) and
// returns the first `want` events keep accepts, in delivery order.
func readDummyEventStream(t *testing.T, base string, want int, keep func(dummyEvent) bool) []dummyEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events?since=0", nil)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events: status %d", resp.StatusCode)
	}

	var events []dummyEvent
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev dummyEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			t.Fatalf("bad SSE data %q: %v", data, err)
		}
		if ev.Kind == "" || !keep(ev) {
			continue
		}
		events = append(events, ev)
		if len(events) >= want {
			break
		}
	}
	if len(events) < want {
		t.Fatalf("read %d of %d events from /events: %+v", len(events), want, events)
	}
	return events
}

// readDummyEventsFor reads /events for d and returns whatever keep accepts in
// that window - the "nothing else must arrive" counterpart of
// readDummyEventStream.
func readDummyEventsFor(t *testing.T, base string, d time.Duration, keep func(dummyEvent) bool) []dummyEvent {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/events?since=0", nil)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("GET /events: %v", err)
	}
	defer resp.Body.Close()
	var events []dummyEvent
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var ev dummyEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		if ev.Kind != "" && keep(ev) {
			events = append(events, ev)
		}
	}
	return events
}
