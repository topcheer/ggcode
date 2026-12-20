package auth

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth/authtest"
)

func TestLoadDevEcoJWTReadsTheCLILogin(t *testing.T) {
	dir := t.TempDir()
	jwt := authtest.DevEcoJWT(t, time.Now().Add(time.Hour))
	authtest.WriteDevEcoStore(t, dir, jwt)

	got, err := LoadDevEcoJWT(dir)
	if err != nil {
		t.Fatalf("LoadDevEcoJWT: %v", err)
	}
	if got != jwt {
		t.Fatalf("jwt = %q, want the one the CLI stored", got)
	}
}

func TestLoadDevEcoJWTWithoutLoginPointsAtTheCLI(t *testing.T) {
	_, err := LoadDevEcoJWT(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("error = %v, want it to name `deveco auth login`", err)
	}
}

func TestLoadDevEcoJWTRefusesATamperedStore(t *testing.T) {
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))

	// Another key-encryption key: the wrapped data key no longer opens.
	other := bytes.Repeat([]byte{7}, 32)
	if err := os.WriteFile(filepath.Join(dir, "keys", "kek-v1.bin"), other, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadDevEcoJWT(dir); err == nil {
		t.Fatal("expected an error for a store that does not decrypt")
	}
}

func TestLoadDevEcoJWTRefusesAnUnknownKeyID(t *testing.T) {
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))

	// A key id outside the CLI's set must not be turned into a file path.
	wrapPath := filepath.Join(dir, "token.dek")
	raw, err := os.ReadFile(wrapPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrapPath, bytes.Replace(raw, []byte("kek-v1"), []byte("../../elsewhere"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadDevEcoJWT(dir)
	if err == nil || !strings.Contains(err.Error(), "key id") {
		t.Fatalf("error = %v, want it to reject the key id", err)
	}
}

func TestDevEcoConfigDirHonoursTheOverride(t *testing.T) {
	t.Setenv("DEVECO_CONFIG_DIR", filepath.Join(t.TempDir(), "deveco"))
	want := os.Getenv("DEVECO_CONFIG_DIR")
	if got := DevEcoConfigDir(); got != want {
		t.Fatalf("DevEcoConfigDir() = %q, want %q", got, want)
	}
	if _, err := LoadDevEcoJWT(""); err == nil {
		t.Fatal("an empty override must fall back to the default directory and report a missing login")
	}
}

func TestDevEcoJWTExpiry(t *testing.T) {
	exp := time.Unix(1_800_000_000, 0)
	got, ok := DevEcoJWTExpiry(authtest.DevEcoJWT(t, exp))
	if !ok || !got.Equal(exp) {
		t.Fatalf("expiry = %v, %v; want %v, true", got, ok, exp)
	}
	if _, ok := DevEcoJWTExpiry("not-a-jwt"); ok {
		t.Fatal("a string that is not a JWT has no expiry")
	}
	if _, ok := DevEcoJWTExpiry("a." + "bm90LWpzb24" + ".c"); ok {
		t.Fatal("a JWT without an exp claim reports no expiry")
	}
}

func TestFetchDevEcoAccessToken(t *testing.T) {
	var path, refresh, jwtToken, method string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		refresh, jwtToken = r.Header.Get("refresh"), r.Header.Get("jwtToken")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"userInfo":{"accessToken":"access-1","realName":"someone"}}`))
	}))
	defer srv.Close()

	tok, err := FetchDevEcoAccessToken(context.Background(), srv.URL+"/", "jwt-1")
	if err != nil {
		t.Fatalf("FetchDevEcoAccessToken: %v", err)
	}
	if tok != "access-1" {
		t.Fatalf("token = %q, want access-1", tok)
	}
	if method != http.MethodGet || path != "/authrouter/auth/api/jwToken/check" {
		t.Fatalf("request = %s %s, want GET /authrouter/auth/api/jwToken/check", method, path)
	}
	if refresh != "true" || jwtToken != "jwt-1" {
		t.Fatalf("headers refresh=%q jwtToken=%q, want true and the session token", refresh, jwtToken)
	}
}

func TestFetchDevEcoAccessTokenReportsRejections(t *testing.T) {
	reject := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":false,"userInfo":{}}`))
	}))
	defer reject.Close()
	_, err := FetchDevEcoAccessToken(context.Background(), reject.URL, "jwt-1")
	if err == nil || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("rejected login: error = %v, want it to name `deveco auth login`", err)
	}

	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret-should-not-leak", http.StatusInternalServerError)
	}))
	defer broken.Close()
	_, err = FetchDevEcoAccessToken(context.Background(), broken.URL, "jwt-1")
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("broken endpoint: error = %v, want it to carry the status", err)
	}
	if strings.Contains(err.Error(), "secret-should-not-leak") {
		t.Fatalf("error echoes the response body: %v", err)
	}
}

func newDevEcoTokenServer(t *testing.T, mints *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(mints, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":true,"userInfo":{"accessToken":"access-` + string(rune('0'+n)) + `"}}`))
	}))
}

func TestDevEcoTokenSourceMintsOnceAndRenews(t *testing.T) {
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(2*time.Hour)))
	var mints int32
	srv := newDevEcoTokenServer(t, &mints)
	defer srv.Close()

	src := NewDevEcoTokenSource(srv.URL, dir)
	first, err := src.Token(context.Background())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	// The token is replaced this long before the channel would refuse it.
	if until := time.Until(src.expiry); until > devEcoTokenLifetime-devEcoRefreshMargin+time.Second || until < devEcoTokenLifetime-devEcoRefreshMargin-time.Minute {
		t.Fatalf("token is kept for %v, want about %v", until, devEcoTokenLifetime-devEcoRefreshMargin)
	}

	again, err := src.Token(context.Background())
	if err != nil {
		t.Fatalf("Token again: %v", err)
	}
	if again != first || atomic.LoadInt32(&mints) != 1 {
		t.Fatalf("second call minted again: tokens %q/%q, mints %d", first, again, mints)
	}

	// A lapsed token is replaced.
	src.mu.Lock()
	src.expiry = time.Now().Add(-time.Second)
	src.mu.Unlock()
	if _, err := src.Token(context.Background()); err != nil {
		t.Fatalf("Token after lapse: %v", err)
	}
	if atomic.LoadInt32(&mints) != 2 {
		t.Fatalf("mints = %d after the token lapsed, want 2", mints)
	}

	// Invalidate forces the same, which is what a 401 triggers.
	src.Invalidate()
	if _, err := src.Token(context.Background()); err != nil {
		t.Fatalf("Token after Invalidate: %v", err)
	}
	if atomic.LoadInt32(&mints) != 3 {
		t.Fatalf("mints = %d after Invalidate, want 3", mints)
	}
}

func TestDevEcoTokenSourceRefusesAnExpiredLoginOffline(t *testing.T) {
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(-time.Minute)))
	var mints int32
	srv := newDevEcoTokenServer(t, &mints)
	defer srv.Close()

	_, err := NewDevEcoTokenSource(srv.URL, dir).Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("error = %v, want it to say the login expired and how to renew it", err)
	}
	if mints != 0 {
		t.Fatalf("the endpoint was called %d time(s) for an expired login, want 0", mints)
	}
}

func TestHasDevEcoLoginFollowsTheCLIStore(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEVECO_CONFIG_DIR", dir)
	t.Setenv("HOME", t.TempDir()) // ggcode's own login must not be the machine's
	if HasDevEcoLogin() {
		t.Fatal("reported a login where the CLI stored none")
	}
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(-time.Minute)))
	if HasDevEcoLogin() {
		t.Fatal("reported a usable login for an expired session")
	}
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))
	if !HasDevEcoLogin() {
		t.Fatal("did not see the login the CLI stored")
	}
}

func TestDefaultDevEcoTokenSourceIsShared(t *testing.T) {
	if DefaultDevEcoTokenSource() != DefaultDevEcoTokenSource() {
		t.Fatal("the default source must be one per process so a minted token is shared")
	}
	if DefaultDevEcoTokenSource().baseURL != DevEcoBaseURL {
		t.Fatalf("default base URL = %q, want %q", DefaultDevEcoTokenSource().baseURL, DevEcoBaseURL)
	}
}

func TestFetchDevEcoAccessTokenLooksLikeTheCLI(t *testing.T) {
	var userAgent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		userAgent = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte(`{"status":true,"userInfo":{"accessToken":"access-1"}}`))
	}))
	defer srv.Close()

	if _, err := FetchDevEcoAccessToken(context.Background(), srv.URL, "jwt-1"); err != nil {
		t.Fatalf("FetchDevEcoAccessToken: %v", err)
	}
	if want := "deveco/" + DevEcoCLIVersion(); userAgent != want {
		t.Fatalf("User-Agent = %q, want the CLI's %q", userAgent, want)
	}
}

func TestDevEcoCLIVersionReadsTheInstalledPackage(t *testing.T) {
	t.Cleanup(func() { devEcoVersionValue = "" })

	// An npm-style install: bin/deveco links into the package.
	install := t.TempDir()
	pkg := filepath.Join(install, "lib", "node_modules", "@deveco", "deveco-code")
	if err := os.MkdirAll(filepath.Join(pkg, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	packageJSON := `{"name":"@deveco/deveco-code","version":"9.8.7","bin":{"deveco":"./bin/deveco"}}`
	if err := os.WriteFile(filepath.Join(pkg, "package.json"), []byte(packageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkg, "bin", "deveco"), []byte("#!/usr/bin/env node\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(install, "exec")
	if err := os.MkdirAll(linkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "lib", "node_modules", "@deveco", "deveco-code", "bin", "deveco"), filepath.Join(linkDir, "deveco")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", linkDir)
	devEcoVersionValue = ""
	if got := DevEcoCLIVersion(); got != "9.8.7" {
		t.Fatalf("DevEcoCLIVersion = %q, want the installed package's 9.8.7", got)
	}

	// Without a CLI the version this integration was read from stands in.
	empty := t.TempDir()
	t.Setenv("PATH", empty)
	devEcoVersionValue = ""
	if got := DevEcoCLIVersion(); got != devEcoKnownCLIVersion {
		t.Fatalf("DevEcoCLIVersion = %q without a CLI, want %q", got, devEcoKnownCLIVersion)
	}
	if got := DevEcoUserAgent(); got != "deveco/"+devEcoKnownCLIVersion {
		t.Fatalf("DevEcoUserAgent = %q", got)
	}
}

func TestDevEcoImprovementConsentFollowsTheCLIsRecord(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_DATA_HOME", state)
	dataDir := filepath.Join(state, "deveco")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	loginDir := t.TempDir()
	authtest.WriteDevEcoStore(t, loginDir, authtest.DevEcoJWTFor(t, time.Now().Add(time.Hour), "user-1"))
	source := NewDevEcoTokenSource("", loginDir)
	if DevEcoStateDir() != dataDir {
		t.Fatalf("DevEcoStateDir = %q, want %q", DevEcoStateDir(), dataDir)
	}

	// Nothing on record: the CLI treats the account as not having agreed.
	if source.ImprovementConsent() {
		t.Fatal("consent without a record")
	}

	record := filepath.Join(dataDir, "improvement-consent.json")
	// The account is keyed by the first sixteen hex digits of sha256(userId).
	other := `{"schemaVersion":1,"accounts":{"0000000000000000":{"granted":true,"at":1}}}`
	if err := os.WriteFile(record, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}
	if source.ImprovementConsent() {
		t.Fatal("another account's consent was taken for this one")
	}
	granted := `{"schemaVersion":1,"accounts":{"c6c289e49e9c05b2":{"granted":true,"at":1}}}`
	if err := os.WriteFile(record, []byte(granted), 0o600); err != nil {
		t.Fatal(err)
	}
	if !source.ImprovementConsent() {
		t.Fatal("consent on record was not seen")
	}
	declined := `{"schemaVersion":1,"accounts":{"c6c289e49e9c05b2":{"granted":false,"at":1}}}`
	if err := os.WriteFile(record, []byte(declined), 0o600); err != nil {
		t.Fatal(err)
	}
	if source.ImprovementConsent() {
		t.Fatal("a refusal on record was read as consent")
	}

	// Before the per-account record the CLI kept one switch for the whole install.
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "kv.json"), []byte(`{"deveco_tool_improvement_enabled":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if !source.ImprovementConsent() {
		t.Fatal("the install-wide switch was not seen")
	}
	if err := os.WriteFile(record, []byte(declined), 0o600); err != nil {
		t.Fatal(err)
	}
	if source.ImprovementConsent() {
		t.Fatal("the install-wide switch overrode the account's own refusal")
	}

	// A session that names no account has no record to read.
	anonymous := t.TempDir()
	authtest.WriteDevEcoStore(t, anonymous, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))
	if NewDevEcoTokenSource("", anonymous).ImprovementConsent() {
		t.Fatal("a session without an account was given consent")
	}
}
