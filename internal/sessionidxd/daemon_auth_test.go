package sessionidxd

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/sessionidx"
)

type fakePlainTransport struct{}

func (fakePlainTransport) Name() string                  { return "fake" }
func (fakePlainTransport) Listen() (net.Listener, error) { return nil, sessionidx.ErrLeaderAlive }
func (fakePlainTransport) Dial(time.Duration) (net.Conn, error) {
	return nil, sessionidx.ErrLeaderAlive
}
func (fakePlainTransport) Cleanup()           {}
func (fakePlainTransport) Descriptor() string { return "" }

type fakeTokenTransport struct {
	fakePlainTransport
	token string
}

func (f fakeTokenTransport) AuthToken() string { return f.token }

func newStatusMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	return mux
}

// Regression: the host's handlers must be wrapped in bearer auth when the
// transport exposes a token (the Windows loopback), and left open when it
// does not (unix socket, filesystem-scoped).
func TestHostHandlerRequiresTokenOnlyForTokenTransports(t *testing.T) {
	for _, tc := range []struct {
		name       string
		tr         sessionidx.Transport
		wantNoAuth int
		wantAuth   int
	}{
		{"token transport", fakeTokenTransport{token: "secret"}, http.StatusUnauthorized, http.StatusOK},
		{"plain transport", fakePlainTransport{}, http.StatusOK, http.StatusOK},
	} {
		h := hostHandler(tc.tr, newStatusMux())
		do := func(token string) int {
			req := httptest.NewRequest(http.MethodGet, "/status", nil)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code
		}
		if got := do(""); got != tc.wantNoAuth {
			t.Errorf("%s: request without token = %d, want %d", tc.name, got, tc.wantNoAuth)
		}
		if got := do("secret"); got != tc.wantAuth {
			t.Errorf("%s: request with token = %d, want %d", tc.name, got, tc.wantAuth)
		}
	}
}
