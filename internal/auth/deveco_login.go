package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// DevEco Code's login is a HUAWEI ID browser login: the CLI opens a page on
// the DevEco Studio site with a one-time state and the port of a local
// callback server; once the account signs in, the page redirects to that
// server with a temporary token, which is exchanged for the session JWT the
// channel's access tokens are minted from. ggcode performs the same flow
// itself (`ggcode login deveco`), so the DevEco Code CLI need not be
// installed to use the channel.

const (
	// devEcoAppID is the application id the DevEco Code CLI identifies as.
	devEcoAppID = "1008"

	devEcoLoginPage    = "/console/DevEcoIDE/apply"
	devEcoTempTokenURL = "/authrouter/auth/api/temptoken/check"
	devEcoLoginOKPage  = "/console/DevEcoCode/loginSuccess"
	devEcoLoginKOPage  = "/console/DevEcoCode/loginFailed"
	devEcoCallbackPath = "/callback"

	// devEcoLoginTimeout is how long the CLI waits for the browser (10 min).
	devEcoLoginTimeout = 10 * time.Minute

	// devEcoLoginUA is what the CLI's auth requests call themselves (a
	// browser agent; the channel identity is applied to model requests).
	devEcoLoginUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// devEcoLoginPorts are the callback ports in the order the CLI tries them.
var devEcoLoginPorts = []int{10101, 34567, 34568, 34569, 34570}

var (
	// ErrDevEcoLoginCancelled: the account closed the page or declined.
	ErrDevEcoLoginCancelled = errors.New("deveco: login cancelled")
	// ErrDevEcoUnsupportedRegion: DevEco Code serves Mainland China accounts only.
	ErrDevEcoUnsupportedRegion = errors.New("deveco: DevEco Code is currently only available for Mainland China HUAWEI IDs")
)

// DevEcoSession is what a login yields: the HUAWEI ID session the channel's
// access tokens are minted from, and the account it belongs to.
type DevEcoSession struct {
	JWT         string
	UserID      string
	UserName    string
	CountryCode string
	ExpiresAt   time.Time
}

// DevEcoLogin is a running HUAWEI ID login: StartDevEcoLogin opens it, Wait
// finishes it, Close must be called.
type DevEcoLogin struct {
	// URL is the page the account signs in on.
	URL string
	// Callback is the local endpoint the page reports back to once the
	// account signed in (loopback only).
	Callback string
	// Timeout is how long Wait accepts the callback.
	Timeout time.Duration

	baseURL  string
	state    string
	ports    []int
	server   *http.Server
	result   chan devEcoCallback
	started  time.Time
	closeOne sync.Once
}

type devEcoCallback struct {
	tempToken string
	err       error
}

// StartDevEcoLogin starts the login against the DevEco deployment at baseURL
// (empty for the default): a local callback server comes up and URL is the
// page to open. Nothing is opened here; OpenBrowser does that on request.
func StartDevEcoLogin(ctx context.Context, baseURL string) (*DevEcoLogin, error) {
	return startDevEcoLogin(ctx, baseURL, devEcoLoginPorts, devEcoLoginTimeout)
}

func startDevEcoLogin(ctx context.Context, baseURL string, ports []int, timeout time.Duration) (*DevEcoLogin, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = DevEcoBaseURL
	}
	state := make([]byte, 16)
	if _, err := rand.Read(state); err != nil {
		return nil, fmt.Errorf("deveco: login state: %w", err)
	}
	l := &DevEcoLogin{
		Timeout: timeout,
		baseURL: baseURL,
		state:   hex.EncodeToString(state),
		ports:   append([]int(nil), ports...),
		result:  make(chan devEcoCallback, 1),
		started: time.Now(),
	}
	mux := http.NewServeMux()
	mux.HandleFunc(devEcoCallbackPath, l.handleCallback)
	l.server = &http.Server{Handler: mux, ReadHeaderTimeout: 15 * time.Second}
	var lastErr error
	for _, port := range l.ports {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			lastErr = err
			continue
		}
		port := ln.Addr().(*net.TCPAddr).Port
		l.URL = fmt.Sprintf("%s%s?port=%d&appid=%s&code=%s", baseURL, devEcoLoginPage, port, devEcoAppID, l.state)
		l.Callback = fmt.Sprintf("http://127.0.0.1:%d%s", port, devEcoCallbackPath)
		safego.Go("auth.devecoLogin.serve", func() {
			if err := l.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				debug.Log("auth", "deveco: login server stopped: %v", err)
			}
		})
		return l, nil
	}
	return nil, fmt.Errorf("deveco: the login's callback ports are all in use (%v): %w", ports, lastErr)
}

// handleCallback takes the redirect the login page makes once the account
// signed in: code must echo the state, tempToken is what the session is
// exchanged for, siteId 1 is Mainland China, quit marks a cancelled login.
// The browser is then sent on to the page the CLI sends it to.
func (l *DevEcoLogin) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err == nil && len(r.PostForm) > 0 {
			q = r.PostForm
		}
	}
	finish := func(cb devEcoCallback, page string) {
		select {
		case l.result <- cb:
		default:
		}
		http.Redirect(w, r, l.baseURL+page, http.StatusFound)
	}
	switch {
	case q.Get("code") == "" || q.Get("code") != l.state:
		// Not our login's answer (a stray request or a replay): ignored,
		// the login keeps waiting like the CLI's server does.
		debug.Log("auth", "deveco: login callback without a matching code, ignored")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "login callback ignored")
	case q.Get("quit") == "true" || q.Get("quit") == "access_denied":
		reason := ErrDevEcoLoginCancelled
		if q.Get("quit") == "access_denied" {
			reason = fmt.Errorf("%w: access denied", ErrDevEcoLoginCancelled)
		}
		finish(devEcoCallback{err: reason}, devEcoLoginKOPage)
	case q.Get("tempToken") == "" || q.Get("siteId") == "":
		finish(devEcoCallback{err: ErrDevEcoLoginCancelled}, devEcoLoginKOPage)
	case q.Get("siteId") != "1":
		finish(devEcoCallback{err: ErrDevEcoUnsupportedRegion}, devEcoLoginKOPage)
	default:
		finish(devEcoCallback{tempToken: q.Get("tempToken")}, devEcoLoginOKPage)
	}
}

// OpenBrowser opens the login page in the user's browser (best effort: URL
// is printed for the manual way as well).
func (l *DevEcoLogin) OpenBrowser() error {
	name, args := devEcoBrowserCommand(l.URL)
	if name == "" {
		return fmt.Errorf("no browser opener on %s", runtime.GOOS)
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	safego.Go("auth.devecoLogin.browserWait", func() { _ = cmd.Wait() })
	return nil
}

func devEcoBrowserCommand(rawURL string) (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", []string{rawURL}
	case "linux":
		return "xdg-open", []string{rawURL}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", rawURL}
	}
	return "", nil
}

// Wait blocks until the browser reports back (or Timeout passes, or ctx
// ends), exchanges the temporary token for the session, checks the account
// with DevEco's auth router the way the CLI does, and returns the session.
func (l *DevEcoLogin) Wait(ctx context.Context) (*DevEcoSession, error) {
	var cb devEcoCallback
	select {
	case cb = <-l.result:
	case <-time.After(l.Timeout - time.Since(l.started)):
		return nil, fmt.Errorf("deveco: no answer from the login page within %s", l.Timeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if cb.err != nil {
		return nil, cb.err
	}
	jwt, err := exchangeDevEcoTempToken(ctx, l.baseURL, cb.tempToken)
	if err != nil {
		return nil, err
	}
	return devEcoSessionFromJWT(ctx, l.baseURL, jwt)
}

// Close stops the callback server; a login that is still waiting ends with
// an error on its next Wait.
func (l *DevEcoLogin) Close() {
	l.closeOne.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = l.server.Shutdown(ctx)
	})
}

// exchangeDevEcoTempToken trades the callback's temporary token for the
// HUAWEI ID session JWT, the way `deveco auth login` does: a plain GET on the
// auth router whose body is the JWT.
func exchangeDevEcoTempToken(ctx context.Context, baseURL, tempToken string) (string, error) {
	tempToken = strings.TrimSpace(tempToken)
	if tempToken == "" {
		return "", errors.New("deveco: the login page returned no temporary token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+devEcoTempTokenURL, nil)
	if err != nil {
		return "", err
	}
	q := req.URL.Query()
	q.Set("tempToken", strings.Split(tempToken, "&")[0])
	q.Set("site", "CN")
	q.Set("version", "1.0.0")
	q.Set("appid", devEcoAppID)
	req.URL.RawQuery = q.Encode()
	req.Header.Set("User-Agent", devEcoLoginUA)
	req.Header.Set("accept-language", "zh-CN")
	jwt, err := devEcoAuthText(req)
	if err != nil {
		return "", fmt.Errorf("deveco: exchanging the login: %w", err)
	}
	if strings.Count(jwt, ".") != 2 {
		return "", errors.New("deveco: the auth server returned no session")
	}
	return jwt, nil
}

// devEcoAuthText performs one request of the login flow and returns the body.
// The body may carry tokens, so it never appears in an error.
func devEcoAuthText(req *http.Request) (string, error) {
	resp, err := devEcoClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, devEcoResponseLimit))
	if err != nil {
		return "", fmt.Errorf("reading response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("the auth server answered HTTP %d", resp.StatusCode)
	}
	return strings.TrimSpace(string(body)), nil
}

// devEcoSessionFromJWT asks the auth router to check the session (as the CLI
// does right after the exchange) and reads the account from it. Only a
// Mainland China account is accepted: the channel serves no other.
func devEcoSessionFromJWT(ctx context.Context, baseURL, jwt string) (*DevEcoSession, error) {
	info, err := checkDevEcoSession(ctx, baseURL, jwt, false)
	if err != nil {
		return nil, err
	}
	if !info.Status || info.UserInfo.AccessToken == "" {
		return nil, errors.New("deveco: the auth server did not confirm the login")
	}
	country := strings.ToUpper(strings.TrimSpace(info.UserInfo.NationalCode))
	if country != "CN" {
		return nil, ErrDevEcoUnsupportedRegion
	}
	sess := &DevEcoSession{JWT: jwt, CountryCode: country}
	if id := devEcoUserID(jwt); id != "" {
		sess.UserID = id
	}
	if exp, ok := DevEcoJWTExpiry(jwt); ok {
		sess.ExpiresAt = exp
	}
	if claims := devEcoJWTAccount(jwt); claims != nil {
		sess.UserName = strings.TrimSpace(claims.UserName)
	}
	return sess, nil
}

// devEcoSessionInfo is the auth router's answer to a session check.
type devEcoSessionInfo struct {
	Status   bool `json:"status"`
	UserInfo struct {
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
		NationalCode string `json:"nationalCode"`
		// RealName is a JSON bool on the wire; the CLI compares its string
		// form with "true", and so does RealNameVerified.
		RealName any `json:"realName"`
	} `json:"userInfo"`
}

// RealNameVerified reports whether the account completed real-name
// verification, read the way the CLI reads it.
func (i *devEcoSessionInfo) RealNameVerified() bool {
	return fmt.Sprint(i.UserInfo.RealName) == "true"
}

// checkDevEcoSession is the auth router's jwToken/check: with refresh it
// mints a fresh access token, without it only confirms the session.
func checkDevEcoSession(ctx context.Context, baseURL, jwt string, refresh bool) (*devEcoSessionInfo, error) {
	if strings.TrimSpace(jwt) == "" {
		return nil, errors.New("deveco: no session token")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+devEcoTokenCheckPath, nil)
	if err != nil {
		return nil, err
	}
	if refresh {
		req.Header.Set("refresh", "true")
	} else {
		req.Header.Set("refresh", "false")
	}
	req.Header.Set("jwtToken", jwt)
	// The CLI calls itself this on every request it makes to DevEco.
	req.Header.Set("User-Agent", DevEcoUserAgent())
	resp, err := devEcoClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("deveco: token request failed: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, devEcoResponseLimit))
	if err != nil {
		return nil, fmt.Errorf("deveco: reading token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("deveco: token request answered HTTP %d", resp.StatusCode)
	}
	var info devEcoSessionInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("deveco: token response is not JSON: %w", err)
	}
	return &info, nil
}

// devEcoJWTClaims are the account claims the CLI reads off the session.
type devEcoJWTClaims struct {
	UserID   string `json:"userId"`
	UserName string `json:"userName"`
	Exp      int64  `json:"exp"`
	Iat      int64  `json:"iat"`
}

// devEcoJWTAccount reads the account claims the CLI reads off the session.
func devEcoJWTAccount(jwt string) *devEcoJWTClaims {
	parts := strings.Split(strings.TrimSpace(jwt), ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil
	}
	var claims devEcoJWTClaims
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return &claims
}

// SaveDevEcoSession keeps a login in ggcode's credential store: the session
// JWT is the long-lived credential the channel's access tokens come from.
func SaveDevEcoSession(sess *DevEcoSession, store *Store) error {
	if sess == nil || strings.TrimSpace(sess.JWT) == "" {
		return errors.New("deveco: no session to keep")
	}
	if store == nil {
		store = DefaultStore()
	}
	return store.Save(&Info{
		ProviderID:   ProviderDevEco,
		Type:         "oauth",
		RefreshToken: strings.TrimSpace(sess.JWT),
		ExpiresAt:    sess.ExpiresAt,
	})
}

// ForgetDevEcoSession removes ggcode's own DevEco login (the DevEco Code
// CLI's login, if any, is left alone).
func ForgetDevEcoSession(store *Store) error {
	if store == nil {
		store = DefaultStore()
	}
	return store.Delete(ProviderDevEco)
}

// storedDevEcoSession is the session ggcode's own login kept, when it has
// not expired.
func storedDevEcoSession(store *Store) (string, bool) {
	if store == nil {
		store = DefaultStore()
	}
	info, err := store.Load(ProviderDevEco)
	if err != nil || info == nil {
		return "", false
	}
	jwt := strings.TrimSpace(info.RefreshToken)
	if jwt == "" || strings.Count(jwt, ".") != 2 {
		return "", false
	}
	if exp, ok := DevEcoJWTExpiry(jwt); ok && !time.Now().Before(exp) {
		return "", false
	}
	return jwt, true
}
