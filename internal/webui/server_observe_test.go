package webui

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/observe"
)

// observeReq builds an authenticated request against the server's mux.
func observeReq(s *Server, method, target string) (*httptest.ResponseRecorder, *http.Request) {
	req := httptest.NewRequest(method, target, nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	return w, req
}

// observeServer serves the mux on a real listener for the stream tests.
func observeServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s, _ := newTestServerWithSave(t)
	srv := httptest.NewServer(s.mux)
	t.Cleanup(srv.Close)
	return s, srv
}

func observeGet(s *Server, srv *httptest.Server, target string) (*http.Response, error) {
	req, _ := http.NewRequest(http.MethodGet, srv.URL+target, nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	return http.DefaultClient.Do(req)
}

func TestObserveRoutesRequireTheToken(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/observe/snapshot", nil)
	w := httptest.NewRecorder()
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated snapshot = %d, want 401", w.Code)
	}
}

func TestObserveSnapshotIsLiveAndSeatsAreRead(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	calls := 0
	s.SetObserveSeatsFn(func() []observe.Seat {
		calls++
		return []observe.Seat{{Name: "alpha", Role: "member", Transcript: observe.SeatSize{Items: 3, Bytes: 512}}}
	})
	get := func(goroutines string) observe.Snapshot {
		w, req := observeReq(s, http.MethodGet, "/api/observe/snapshot?goroutines="+goroutines)
		s.mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("snapshot = %d: %s", w.Code, w.Body.String())
		}
		var snap observe.Snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return snap
	}
	a := get("1")
	if a.PID == 0 || a.Mem.MemStats.Sys == 0 || a.GoVersion == "" {
		t.Fatalf("snapshot incomplete: %+v", a)
	}
	if a.Goroutine == nil || a.Goroutine.Total == 0 {
		t.Fatalf("goroutine summary missing")
	}
	if len(a.Seats) != 1 || a.Seats[0].Name != "alpha" || a.Seats[0].Transcript.Bytes != 512 {
		t.Fatalf("seat reading not served: %+v", a.Seats)
	}
	time.Sleep(2 * time.Millisecond)
	b := get("0")
	if !b.At.After(a.At) || b.Goroutine != nil {
		t.Fatalf("goroutines=0 must skip the goroutine profile and be a fresh reading")
	}
	if calls != 2 {
		t.Fatalf("seat fn called %d times, want one per request (no caching)", calls)
	}
}

func TestObserveMemHeapGoroutines(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	// mem with top sites
	w, req := observeReq(s, http.MethodGet, "/api/observe/mem?top=3")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("mem = %d: %s", w.Code, w.Body.String())
	}
	var mem observe.Mem
	if err := json.Unmarshal(w.Body.Bytes(), &mem); err != nil {
		t.Fatal(err)
	}
	if mem.HeapSites == nil || len(mem.HeapSites.Top) == 0 || len(mem.Metrics) == 0 || mem.GC.GCOff {
		t.Fatalf("mem reading incomplete: sites=%v metrics=%d gc=%+v", mem.HeapSites != nil, len(mem.Metrics), mem.GC)
	}
	// heap sites
	w, req = observeReq(s, http.MethodGet, "/api/observe/heap?top=2")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"sampleRate"`) {
		t.Fatalf("heap = %d: %s", w.Code, w.Body.String())
	}
	// raw heap profile: protobuf, no forced GC
	w, req = observeReq(s, http.MethodGet, "/api/observe/heap?profile=1")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/octet-stream" || w.Body.Len() == 0 {
		t.Fatalf("heap profile = %d %q len=%d", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
	// goroutine summary and text
	w, req = observeReq(s, http.MethodGet, "/api/observe/goroutines")
	s.mux.ServeHTTP(w, req)
	var g observe.GoroutineSummary
	if err := json.Unmarshal(w.Body.Bytes(), &g); err != nil || g.Total == 0 {
		t.Fatalf("goroutine summary: %v total=%d", err, g.Total)
	}
	w, req = observeReq(s, http.MethodGet, "/api/observe/goroutines?debug=2")
	s.mux.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "goroutine ") {
		t.Fatalf("goroutine dump empty")
	}
	// bad top
	w, req = observeReq(s, http.MethodGet, "/api/observe/mem?top=-1")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("negative top accepted: %d", w.Code)
	}
}

func TestObserveStreamRejectsABadInterval(t *testing.T) {
	s, srv := observeServer(t)
	resp, err := observeGet(s, srv, "/api/observe/stream?interval=soon")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad interval = %d", resp.StatusCode)
	}
}

// TestObserveStreamPushesFlushedEvents: a poller reads one JSON snapshot per
// tick, line by line, with nothing held back.
func TestObserveStreamPushesFlushedEvents(t *testing.T) {
	s, srv := observeServer(t)
	s.SetObserveSeatsFn(func() []observe.Seat { return []observe.Seat{{Name: "alpha"}} })
	resp, err := observeGet(s, srv, "/api/observe/stream?interval=250ms&goroutines=0")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("content type = %q", ct)
	}
	start := time.Now()
	br := bufio.NewReader(resp.Body)
	first, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(first, "retry:") {
		t.Fatalf("first line = %q err=%v", first, err)
	}
	var snaps []observe.Snapshot
	for len(snaps) < 3 {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatalf("read: %v (events so far %d)", err, len(snaps))
		}
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var snap observe.Snapshot
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &snap); err != nil {
			t.Fatalf("event not JSON: %v", err)
		}
		if snap.Goroutine != nil || len(snap.Seats) != 1 {
			t.Fatalf("stream event shape wrong: %+v", snap)
		}
		snaps = append(snaps, snap)
	}
	// Three ticks at 250 ms: the poller's interval is honoured.
	if el := time.Since(start); el < 400*time.Millisecond || el > 5*time.Second {
		t.Fatalf("3 events took %v, want ~2 ticks of 250ms", el)
	}
}

func TestObserveActionsAndProfiles(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	// gc
	w, req := observeReq(s, http.MethodPost, "/api/observe/gc")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"before"`) || !strings.Contains(w.Body.String(), `"after"`) {
		t.Fatalf("gc = %d: %s", w.Code, w.Body.String())
	}
	// memlimit round trip (the runtime rounds to a page). MemLimit is the
	// read-only query: CI runs under GOMEMLIMIT, and a lifting "read" would
	// make the endpoint's previous differ from the local one.
	prev := observe.MemLimit()
	w, req = observeReq(s, http.MethodPost, "/api/observe/memlimit?bytes=4294967296")
	s.mux.ServeHTTP(w, req)
	var ml struct {
		Previous      int64 `json:"previous"`
		MemLimitBytes int64 `json:"memLimitBytes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ml); err != nil || ml.MemLimitBytes != 4<<30 || ml.Previous != prev {
		t.Fatalf("memlimit = %d: %s (err %v)", w.Code, w.Body.String(), err)
	}
	observe.SetMemLimit(prev)
	// GET on a POST route and missing bytes
	w, req = observeReq(s, http.MethodGet, "/api/observe/memlimit")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET memlimit = %d", w.Code)
	}
	w, req = observeReq(s, http.MethodPost, "/api/observe/memlimit")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("memlimit without bytes = %d", w.Code)
	}
	// profiles: text goroutine, protobuf block, unknown
	w, req = observeReq(s, http.MethodGet, "/api/observe/profile?name=goroutine&debug=1")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "goroutine ") {
		t.Fatalf("goroutine profile = %d", w.Code)
	}
	w, req = observeReq(s, http.MethodGet, "/api/observe/profile?name=nope")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown profile = %d", w.Code)
	}
	w, req = observeReq(s, http.MethodGet, "/api/observe/profile?name=block")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("block profile = %d len=%d", w.Code, w.Body.Len())
	}
	// urls
	w, req = observeReq(s, http.MethodGet, "/api/observe/urls")
	s.mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "go tool pprof") {
		t.Fatalf("urls = %d: %s", w.Code, w.Body.String())
	}
	// seats with no source is an empty list, not null
	w, req = observeReq(s, http.MethodGet, "/api/observe/seats")
	s.mux.ServeHTTP(w, req)
	if strings.TrimSpace(w.Body.String()) != "[]" {
		t.Fatalf("seats without source = %q", w.Body.String())
	}
}
