package config

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
)

// countingTokenTransport answers Anthropic refresh POSTs with canned
// responses; respond receives the 1-based call number so a test can turn the
// second refresh into the "late writer".
type countingTokenTransport struct {
	calls   atomic.Int32
	respond func(n int32) (*http.Response, error)
}

func (tr *countingTokenTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return tr.respond(tr.calls.Add(1))
}

func tokenResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func swapDefaultClient(t *testing.T, tr http.RoundTripper) {
	t.Helper()
	orig := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: tr}
	t.Cleanup(func() { http.DefaultClient = orig })
}

// newExpiredClaudeStore returns a store with one expired Claude credential
// and the on-disk snapshot of it that a refresher would have read.
func newExpiredClaudeStore(t *testing.T) (*auth.Store, *auth.Info) {
	t.Helper()
	store := auth.NewStore(filepath.Join(t.TempDir(), "provider_auth.json"))
	if err := store.Save(&auth.Info{
		ProviderID:   auth.ProviderAnthropic,
		Type:         "oauth",
		AccessToken:  "stale-at",
		RefreshToken: "rt-0",
		ExpiresAt:    time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Load(auth.ProviderAnthropic)
	if err != nil || snap == nil {
		t.Fatalf("Load() = %+v, %v", snap, err)
	}
	return store, snap
}

// runTwoConcurrentRefreshes simulates two ggcode processes that both read the
// same expired snapshot and refresh it: the first response is returned at
// once, the second only after the first result has been persisted, so the
// second caller is deterministically the late writer.
func runTwoConcurrentRefreshes(t *testing.T, store *auth.Store, snap *auth.Info, lateResponse func() (*http.Response, error)) []string {
	t.Helper()
	firstPersisted := make(chan struct{})
	var once sync.Once
	swapDefaultClient(t, &countingTokenTransport{respond: func(n int32) (*http.Response, error) {
		if n == 2 {
			<-firstPersisted
			return lateResponse()
		}
		return tokenResponse(200, `{"access_token":"at-1","refresh_token":"rt-1","expires_in":3600}`), nil
	}})

	var wg sync.WaitGroup
	tokens := make([]string, 2)
	for i := range tokens {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tok, err := refreshClaudeOAuthFrom(store, snap)
			if err != nil {
				t.Errorf("refresh %d: %v", i, err)
			}
			tokens[i] = tok
			once.Do(func() { close(firstPersisted) })
		}(i)
	}
	wg.Wait()
	return tokens
}

// Both refreshes succeed (a server that tolerates refresh-token reuse): the
// first result is persisted and the later one is dropped instead of
// overwriting it; both callers get the persisted token.
func TestRefreshClaudeOAuthConcurrent_LateWriterDoesNotOverwrite(t *testing.T) {
	store, snap := newExpiredClaudeStore(t)
	tokens := runTwoConcurrentRefreshes(t, store, snap, func() (*http.Response, error) {
		return tokenResponse(200, `{"access_token":"at-2","refresh_token":"rt-2","expires_in":3600}`), nil
	})

	final, err := store.Load(auth.ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if final == nil {
		t.Fatal("credential vanished after concurrent refreshes")
	}
	if final.AccessToken != "at-1" || final.RefreshToken != "rt-1" {
		t.Fatalf("late writer overwrote the newer credential: at=%s rt=%s", final.AccessToken, final.RefreshToken)
	}
	for i, tok := range tokens {
		if tok != "at-1" {
			t.Errorf("caller %d got %q, want the persisted token", i, tok)
		}
	}
}

// The server rotates refresh tokens, so the late writer's refresh is rejected
// with invalid_grant. That used to trigger store.Delete, wiping the fresh
// credential the first refresher had just stored; it must be kept and serve
// the late caller too.
func TestRefreshClaudeOAuthConcurrent_RotatedTokenDoesNotDeleteNewerCredential(t *testing.T) {
	store, snap := newExpiredClaudeStore(t)
	tokens := runTwoConcurrentRefreshes(t, store, snap, func() (*http.Response, error) {
		return tokenResponse(400, `{"error":"invalid_grant","error_description":"refresh token rotated"}`), nil
	})

	final, err := store.Load(auth.ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if final == nil {
		t.Fatal("newer credential was deleted by the stale refresher")
	}
	if final.AccessToken != "at-1" || final.RefreshToken != "rt-1" {
		t.Fatalf("on disk = at %s / rt %s, want the first refresher's result", final.AccessToken, final.RefreshToken)
	}
	for i, tok := range tokens {
		if tok != "at-1" {
			t.Errorf("caller %d got %q, want the persisted token", i, tok)
		}
	}
}

// A lone refresher whose refresh token is permanently rejected still clears
// the dead credential (#4508 behaviour preserved by DeleteIfStale).
func TestRefreshClaudeOAuthFrom_PermanentFailureClearsUnchangedToken(t *testing.T) {
	store, snap := newExpiredClaudeStore(t)
	swapDefaultClient(t, &countingTokenTransport{respond: func(int32) (*http.Response, error) {
		return tokenResponse(400, `{"error":"invalid_grant"}`), nil
	}})
	tok, err := refreshClaudeOAuthFrom(store, snap)
	if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("err = %v, want the invalid_grant failure", err)
	}
	if tok != "" {
		t.Fatalf("token = %q, want none", tok)
	}
	got, err := store.Load(auth.ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("dead token was not cleared: %+v", got)
	}
}

// The credential is removed while the refresh is in flight (logout in another
// process): the refresh result must not resurrect it.
func TestRefreshClaudeOAuthFrom_DoesNotResurrectRemovedCredential(t *testing.T) {
	store, snap := newExpiredClaudeStore(t)
	swapDefaultClient(t, &countingTokenTransport{respond: func(int32) (*http.Response, error) {
		if err := store.Delete(auth.ProviderAnthropic); err != nil {
			t.Errorf("Delete() error = %v", err)
		}
		return tokenResponse(200, `{"access_token":"at-late","refresh_token":"rt-late","expires_in":3600}`), nil
	}})
	tok, err := refreshClaudeOAuthFrom(store, snap)
	if err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("err = %v, want the removed-during-refresh error", err)
	}
	if tok != "" {
		t.Fatalf("token = %q, want none", tok)
	}
	got, err := store.Load(auth.ProviderAnthropic)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("removed credential was resurrected: %+v", got)
	}
}
