package im

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// CheckSignalDaemonContext probes {base}/v1/about under the caller's deadline
// with the legacy panel's rule: anything below 500 is "reachable" (a 404 from
// a reverse proxy still means the daemon is up), a 500 and an unreachable
// host are errors, a trailing slash on the base URL is tolerated, and a slow
// daemon ends the probe at the context's deadline rather than the client's
// 5 s timeout (tui2-retirement S4#10). CheckSignalDaemon delegates to it.
func TestCheckSignalDaemonContext(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"200 is reachable", http.StatusOK, ""},
		{"404 is reachable", http.StatusNotFound, ""},
		{"500 is an error", http.StatusInternalServerError, "returned status 500"},
	} {
		var path string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.Path
			w.WriteHeader(tc.status)
		}))
		err := CheckSignalDaemonContext(context.Background(), srv.URL+"/")
		srv.Close()
		if path != "/v1/about" {
			t.Fatalf("%s: probed %q, want /v1/about", tc.name, path)
		}
		switch {
		case tc.want == "" && err != nil:
			t.Fatalf("%s: err = %v, want reachable", tc.name, err)
		case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
			t.Fatalf("%s: err = %v, want it to contain %q", tc.name, err, tc.want)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	live, dead := srv.URL, srv.URL
	srv.Close()
	if err := CheckSignalDaemon(live); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("unreachable host through CheckSignalDaemon: err = %v, want not reachable", err)
	}
	if err := CheckSignalDaemonContext(context.Background(), dead); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("unreachable host: err = %v, want not reachable", err)
	}
	if err := CheckSignalDaemonContext(context.Background(), "127.0.0.1:1"); err == nil || !strings.Contains(err.Error(), "http://127.0.0.1:1") {
		t.Fatalf("a bare host:port must be probed with the http scheme (the adapter's default base URL is local): err = %v", err)
	}

	// A daemon slower than the context: the probe ends at the deadline.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(10 * time.Second):
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	err := CheckSignalDaemonContext(ctx, slow.URL)
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("slow daemon: err = %v, want the context deadline reported as not reachable", err)
	}
	if elapsed < 3*time.Second || elapsed > 3500*time.Millisecond {
		t.Fatalf("slow daemon probe took %v, want the 3 s deadline (within 3.5 s)", elapsed)
	}
}
