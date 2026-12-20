package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/auth/authtest"
)

// devEcoTestJWT is a session the way the CLI's login yields it: userId,
// userName and exp claims, unsigned.
func devEcoTestJWT(t testing.TB, exp time.Time, userID, userName string) string {
	t.Helper()
	part := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	claims := fmt.Sprintf(`{"userId":%q,"userName":%q,"exp":%d,"iat":%d}`, userID, userName, exp.Unix(), exp.Unix()-1)
	return part(`{"alg":"HS256","typ":"JWT"}`) + "." + part(claims) + ".signature"
}

// devEcoAuthServer stands in for DevEco's auth router: the temporary-token
// exchange of the login and the session check behind it, plus the mint the
// token source does. It records what it was asked.
type devEcoAuthServer struct {
	*httptest.Server
	jwt       string
	national  string
	mu        sync.Mutex
	exchanges []string // tempToken values
	checks    []string // "refresh=<v>" per session check
	ua        []string
	lang      []string
}

func newDevEcoAuthServer(t testing.TB, jwt, nationalCode string) *devEcoAuthServer {
	t.Helper()
	s := &devEcoAuthServer{jwt: jwt, national: nationalCode}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch r.URL.Path {
		case devEcoTempTokenURL:
			if r.URL.Query().Get("site") != "CN" || r.URL.Query().Get("version") != "1.0.0" || r.URL.Query().Get("appid") != devEcoAppID {
				http.Error(w, "unexpected exchange query", http.StatusBadRequest)
				return
			}
			s.exchanges = append(s.exchanges, r.URL.Query().Get("tempToken"))
			s.ua = append(s.ua, r.Header.Get("User-Agent"))
			s.lang = append(s.lang, r.Header.Get("accept-language"))
			if r.Header.Get("jwtToken") != "" {
				http.Error(w, "the exchange carries no session", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(" " + s.jwt + "\n"))
		case devEcoTokenCheckPath:
			if r.Header.Get("jwtToken") != s.jwt {
				http.Error(w, "unknown session", http.StatusUnauthorized)
				return
			}
			s.checks = append(s.checks, "refresh="+r.Header.Get("refresh"))
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"status":true,"userInfo":{"accessToken":"at-%d","nationalCode":%q,"realName":true}}`, len(s.checks), s.national)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

// devEcoAnswerLogin plays the login page: it sends the browser to ggcode's
// callback server with the login's own state and the given parameters, and
// returns what the callback answered.
func devEcoAnswerLogin(t testing.TB, login *DevEcoLogin, extra string) *http.Response {
	t.Helper()
	return devEcoAnswerLoginWithCode(t, login, login.state, extra)
}

// devEcoAnswerLoginWithCode is devEcoAnswerLogin for a page that echoes
// another code (a replay, or another login's answer).
func devEcoAnswerLoginWithCode(t testing.TB, login *DevEcoLogin, code, extra string) *http.Response {
	t.Helper()
	callback := login.Callback + "?code=" + code
	if extra != "" {
		callback += "&" + extra
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Get(callback)
	if err != nil {
		t.Fatalf("answering the login: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestDevEcoLoginExchangesTheCallbackLikeTheCLI(t *testing.T) {
	exp := time.Now().Add(2 * time.Hour)
	jwt := devEcoTestJWT(t, exp, "u-1", "Ada")
	srv := newDevEcoAuthServer(t, jwt, "cn")
	login, err := startDevEcoLogin(context.Background(), srv.URL, []int{0}, 10*time.Second)
	if err != nil {
		t.Fatalf("startDevEcoLogin: %v", err)
	}
	defer login.Close()
	if !strings.HasPrefix(login.URL, srv.URL+"/console/DevEcoIDE/apply?") || !strings.Contains(login.URL, "appid=1008&code=") {
		t.Fatalf("login URL = %q", login.URL)
	}
	resp := devEcoAnswerLogin(t, login, "tempToken=abc%261&siteId=1")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != srv.URL+devEcoLoginOKPage {
		t.Fatalf("callback answered %d -> %q, want 302 to the success page", resp.StatusCode, resp.Header.Get("Location"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := login.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if sess.JWT != jwt || sess.UserID != "u-1" || sess.UserName != "Ada" || sess.CountryCode != "CN" {
		t.Fatalf("session = %+v", sess)
	}
	if sess.ExpiresAt.Unix() != exp.Unix() {
		t.Fatalf("session expiry = %v, want %v", sess.ExpiresAt, exp)
	}
	// The exchange takes the token's first part, with the CLI's headers; the
	// session is then checked once, without refresh.
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.exchanges) != 1 || srv.exchanges[0] != "abc" {
		t.Fatalf("exchanges = %v, want [abc]", srv.exchanges)
	}
	if srv.ua[0] != devEcoLoginUA || srv.lang[0] != "zh-CN" {
		t.Fatalf("exchange headers: ua=%q lang=%q", srv.ua[0], srv.lang[0])
	}
	if len(srv.checks) != 1 || srv.checks[0] != "refresh=false" {
		t.Fatalf("session checks = %v, want one without refresh", srv.checks)
	}
}

func TestDevEcoLoginIgnoresAForeignCodeThenAcceptsTheAnswer(t *testing.T) {
	srv := newDevEcoAuthServer(t, devEcoTestJWT(t, time.Now().Add(time.Hour), "u-1", ""), "CN")
	login, err := startDevEcoLogin(context.Background(), srv.URL, []int{0}, 10*time.Second)
	if err != nil {
		t.Fatalf("startDevEcoLogin: %v", err)
	}
	defer login.Close()
	// A request with the wrong state is not this login's answer: nothing
	// is resolved, and the right answer still works afterwards.
	resp := devEcoAnswerLoginWithCode(t, login, "not-the-state", "tempToken=x&siteId=1")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("foreign code answered %d, want it ignored", resp.StatusCode)
	}
	select {
	case <-login.result:
		t.Fatal("a foreign code was taken as the login's answer")
	case <-time.After(50 * time.Millisecond):
	}
	resp = devEcoAnswerLogin(t, login, "tempToken=good&siteId=1")
	if resp.Header.Get("Location") != srv.URL+devEcoLoginOKPage {
		t.Fatalf("the real answer went to %q", resp.Header.Get("Location"))
	}
	sess, err := login.Wait(context.Background())
	if err != nil || sess.UserID != "u-1" {
		t.Fatalf("Wait = (%+v, %v)", sess, err)
	}
}

func TestDevEcoLoginCancelledAndOtherSites(t *testing.T) {
	srv := newDevEcoAuthServer(t, devEcoTestJWT(t, time.Now().Add(time.Hour), "u-1", ""), "CN")
	for _, tc := range []struct {
		query string
		want  error
	}{
		{"tempToken=abc&siteId=1&quit=true", ErrDevEcoLoginCancelled},
		{"tempToken=abc&siteId=1&quit=access_denied", ErrDevEcoLoginCancelled},
		{"tempToken=abc&siteId=1&quit=whatever", nil}, // quit with another value is not a cancel
		{"siteId=1", ErrDevEcoLoginCancelled},         // no temporary token
		{"tempToken=abc&siteId=2", ErrDevEcoUnsupportedRegion},
	} {
		login, err := startDevEcoLogin(context.Background(), srv.URL, []int{0}, 10*time.Second)
		if err != nil {
			t.Fatalf("startDevEcoLogin: %v", err)
		}
		resp := devEcoAnswerLogin(t, login, ""+tc.query)
		sess, err := login.Wait(context.Background())
		login.Close()
		if tc.want == nil {
			if err != nil || sess == nil {
				t.Errorf("%s: Wait = (%+v, %v), want a session", tc.query, sess, err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: Wait error = %v, want %v", tc.query, err, tc.want)
		}
		if tc.want == ErrDevEcoLoginCancelled && resp.Header.Get("Location") != srv.URL+devEcoLoginKOPage {
			t.Errorf("%s: cancelled login sent the browser to %q", tc.query, resp.Header.Get("Location"))
		}
	}
}

func TestDevEcoLoginRefusesAnAccountOutsideMainlandChina(t *testing.T) {
	srv := newDevEcoAuthServer(t, devEcoTestJWT(t, time.Now().Add(time.Hour), "u-1", ""), "US")
	login, err := startDevEcoLogin(context.Background(), srv.URL, []int{0}, 10*time.Second)
	if err != nil {
		t.Fatalf("startDevEcoLogin: %v", err)
	}
	defer login.Close()
	devEcoAnswerLogin(t, login, "tempToken=abc&siteId=1")
	if _, err := login.Wait(context.Background()); !errors.Is(err, ErrDevEcoUnsupportedRegion) {
		t.Fatalf("Wait error = %v, want the region refusal", err)
	}
}

func TestDevEcoLoginTimesOut(t *testing.T) {
	srv := newDevEcoAuthServer(t, "", "CN")
	login, err := startDevEcoLogin(context.Background(), srv.URL, []int{0}, 120*time.Millisecond)
	if err != nil {
		t.Fatalf("startDevEcoLogin: %v", err)
	}
	defer login.Close()
	start := time.Now()
	if _, err := login.Wait(context.Background()); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("Wait error = %v, want the timeout", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("the timeout took %s", time.Since(start))
	}
}

func TestDevEcoLoginUsesTheDefaultSiteAndPorts(t *testing.T) {
	login, err := StartDevEcoLogin(context.Background(), "")
	if err != nil {
		t.Fatalf("StartDevEcoLogin: %v", err)
	}
	defer login.Close()
	if !strings.HasPrefix(login.URL, DevEcoBaseURL+"/console/DevEcoIDE/apply?port=") {
		t.Fatalf("URL = %q", login.URL)
	}
	if login.Timeout != devEcoLoginTimeout {
		t.Fatalf("timeout = %s", login.Timeout)
	}
}

// devEcoTempHome keeps the test away from the user's real credential store
// and DevEco CLI login: both hang off the home directory.
func devEcoTempHome(t testing.TB) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DEVECO_CONFIG_DIR", filepath.Join(home, ".config", "deveco"))
	if err := os.MkdirAll(os.Getenv("DEVECO_CONFIG_DIR"), 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestDevEcoSessionPrefersGGCodesOwnLogin(t *testing.T) {
	home := devEcoTempHome(t)
	exp := time.Now().Add(time.Hour)
	mine := devEcoTestJWT(t, exp, "mine", "")
	srv := newDevEcoAuthServer(t, mine, "CN")
	// The CLI's login is someone else's: ggcode's own must win.
	authtest.WriteDevEcoStore(t, os.Getenv("DEVECO_CONFIG_DIR"), devEcoTestJWT(t, exp, "the-cli", ""))
	if err := SaveDevEcoSession(&DevEcoSession{JWT: mine, UserID: "mine", ExpiresAt: exp}, nil); err != nil {
		t.Fatalf("SaveDevEcoSession: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".ggcode", "provider_auth.json")); err != nil {
		t.Fatalf("the login was not kept in ggcode's store: %v", err)
	}
	if !HasDevEcoLogin() {
		t.Fatal("HasDevEcoLogin did not see ggcode's own login")
	}
	token, err := NewDevEcoTokenSource(srv.URL, "").Token(context.Background())
	if err != nil || token != "at-1" {
		t.Fatalf("Token = (%q, %v)", token, err)
	}
	if got := devEcoUserID(mustDevEcoSession(t, NewDevEcoTokenSource(srv.URL, ""))); got != "mine" {
		t.Fatalf("minted for %q, want ggcode's own account", got)
	}
	// Forgotten: the CLI's login serves again.
	if err := ForgetDevEcoSession(nil); err != nil {
		t.Fatalf("ForgetDevEcoSession: %v", err)
	}
	if got := devEcoUserID(mustDevEcoSession(t, NewDevEcoTokenSource(srv.URL, ""))); got != "the-cli" {
		t.Fatalf("after forgetting, session = %q, want the CLI's", got)
	}
}

func mustDevEcoSession(t testing.TB, s *DevEcoTokenSource) string {
	t.Helper()
	jwt, err := s.session()
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	return jwt
}

func TestDevEcoSessionFallsBackToTheCLILikeBefore(t *testing.T) {
	devEcoTempHome(t)
	exp := time.Now().Add(time.Hour)
	jwt := devEcoTestJWT(t, exp, "the-cli", "")
	srv := newDevEcoAuthServer(t, jwt, "CN")
	if HasDevEcoLogin() {
		t.Fatal("a login was reported with none anywhere")
	}
	_, err := NewDevEcoTokenSource(srv.URL, "").Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ggcode login deveco") || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("without any login, error = %v, want both ways named", err)
	}
	authtest.WriteDevEcoStore(t, os.Getenv("DEVECO_CONFIG_DIR"), jwt)
	if !HasDevEcoLogin() {
		t.Fatal("the CLI's login was not seen")
	}
	token, err := NewDevEcoTokenSource(srv.URL, "").Token(context.Background())
	if err != nil || token != "at-1" {
		t.Fatalf("Token = (%q, %v)", token, err)
	}
	// An expired login ggcode kept itself is not a login.
	if err := SaveDevEcoSession(&DevEcoSession{JWT: devEcoTestJWT(t, time.Now().Add(-time.Minute), "old", "")}, nil); err != nil {
		t.Fatal(err)
	}
	if got := devEcoUserID(mustDevEcoSession(t, NewDevEcoTokenSource(srv.URL, ""))); got != "the-cli" {
		t.Fatalf("session = %q, want the CLI's valid one over ggcode's expired one", got)
	}
}

func TestDevEcoTokenSourcePointedAtACLIStoreReadsThatOneAlone(t *testing.T) {
	devEcoTempHome(t)
	exp := time.Now().Add(time.Hour)
	own := devEcoTestJWT(t, exp, "mine", "")
	cli := devEcoTestJWT(t, exp, "the-cli", "")
	srv := newDevEcoAuthServer(t, cli, "CN")
	if err := SaveDevEcoSession(&DevEcoSession{JWT: own, UserID: "mine", ExpiresAt: exp}, nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, cli)
	// A source told where the CLI keeps its login uses that one alone, so
	// an override (or a fixture) is exactly what is used.
	if got := devEcoUserID(mustDevEcoSession(t, NewDevEcoTokenSource(srv.URL, dir))); got != "the-cli" {
		t.Fatalf("session = %q, want the CLI store's", got)
	}
}

func TestDevEcoBrowserCommandPerPlatform(t *testing.T) {
	if name, args := devEcoBrowserCommand("https://example.invalid/x"); name == "" || len(args) == 0 || args[len(args)-1] != "https://example.invalid/x" {
		t.Fatalf("devEcoBrowserCommand = %q %v", name, args)
	}
}
