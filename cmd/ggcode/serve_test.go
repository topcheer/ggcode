package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// TestServeSetupModeOnboardsAFreshMachine pins the contract the VS Code
// extension relies on for first-run onboarding: with no usable provider the
// backend still comes up, announces itself as unconfigured, and the
// configuration API it serves leaves behind a standard ggcode config that a
// fresh process (the CLI, the TUI, the next backend start) loads as usable.
func TestServeSetupModeOnboardsAFreshMachine(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	// Neutralise everything that could make the default selection usable or
	// trigger the first-launch bootstrap, so the machine is truly fresh: the
	// default endpoint is usable as soon as its ${ZAI_API_KEY} is in the env.
	for _, name := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "ZAI_API_KEY"} {
		t.Setenv(name, "")
	}
	workDir := t.TempDir()
	t.Chdir(workDir)

	cfgPath := config.ConfigPath()
	cfg, err := config.LoadWithInstance(cfgPath, workDir)
	if err != nil {
		t.Fatalf("loading fresh config: %v", err)
	}
	if cfg.ActiveEndpointUsable() {
		t.Fatal("a fresh machine must not report a usable provider")
	}

	readyFile := filepath.Join(t.TempDir(), "serve", "ready.json")
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- runServeSetup(cfg, serveReady{Type: serveType, PID: os.Getpid(), Workspace: workDir, FirstRun: cfg.FirstRun}, readyFile, stop)
	}()

	var ready serveReady
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(readyFile)
		if err == nil && json.Unmarshal(data, &ready) == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("serve never published its ready file")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ready.Type != serveType {
		t.Fatalf("ready type = %q, want %q", ready.Type, serveType)
	}
	if ready.Configured {
		t.Fatal("a fresh machine must be announced as unconfigured (setup mode)")
	}
	if !ready.FirstRun {
		t.Fatal("a machine without a config file must be announced as first run")
	}
	if ready.Addr == "" || ready.Token == "" || ready.URL != "http://"+ready.Addr {
		t.Fatalf("incomplete handshake: %+v", ready)
	}

	base := "http://" + ready.Addr
	if code := serveTestStatus(t, http.MethodGet, base+"/api/vendors", ""); code != http.StatusUnauthorized {
		t.Fatalf("API without token = %d, want 401", code)
	}

	var vendors []struct {
		ID          string   `json:"id"`
		EndpointIDs []string `json:"endpoint_ids"`
	}
	serveTestJSON(t, http.MethodGet, base+"/api/vendors", ready.Token, nil, &vendors)
	if len(vendors) == 0 || len(vendors[0].EndpointIDs) == 0 {
		t.Fatalf("built-in vendor catalog is empty on a fresh machine: %+v", vendors)
	}
	vendor, endpoint := vendors[0].ID, vendors[0].EndpointIDs[0]

	var endpoints map[string]struct {
		DefaultModel string   `json:"default_model"`
		Models       []string `json:"models"`
	}
	serveTestJSON(t, http.MethodGet, base+"/api/vendors/"+vendor+"/endpoints", ready.Token, nil, &endpoints)
	model := endpoints[endpoint].DefaultModel
	if model == "" && len(endpoints[endpoint].Models) > 0 {
		model = endpoints[endpoint].Models[0]
	}
	if model == "" {
		model = "serve-test-model"
	}

	// The onboarding writes: a credential, then the active selection.
	serveTestJSON(t, http.MethodPut,
		base+"/api/vendors/"+vendor+"/endpoints/"+endpoint+"/apikey", ready.Token,
		map[string]any{"api_key": "sk-serve-test-key"}, nil)
	serveTestJSON(t, http.MethodPut, base+"/api/config/active", ready.Token,
		map[string]any{"vendor": vendor, "endpoint": endpoint, "model": model}, nil)

	close(stop)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("setup server stopped with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("setup server did not stop")
	}

	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("onboarding must create the config file %s: %v", cfgPath, err)
	}
	keys, err := os.ReadFile(config.KeysEnvPath())
	if err != nil || !strings.Contains(string(keys), "sk-serve-test-key") {
		t.Fatalf("the API key must be persisted in %s, got err=%v content=%q", config.KeysEnvPath(), err, keys)
	}

	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reloading onboarded config: %v", err)
	}
	if !reloaded.ActiveEndpointUsable() {
		resolved, rerr := reloaded.ResolveActiveEndpoint()
		epCfg := reloaded.Vendors[reloaded.Vendor].Endpoints[reloaded.Endpoint]
		t.Fatalf("config written through the setup API must be usable: vendor=%q endpoint=%q model=%q resolveErr=%v authType=%q baseURL=%q keyRef=%q resolvedKeyEmpty=%v",
			reloaded.Vendor, reloaded.Endpoint, reloaded.Model, rerr,
			resolved.AuthType, resolved.BaseURL, epCfg.APIKey, resolved.APIKey == "")
	}
	if reloaded.Vendor != vendor || reloaded.Endpoint != endpoint || reloaded.Model != model {
		t.Fatalf("active selection = %q/%q/%q, want %q/%q/%q",
			reloaded.Vendor, reloaded.Endpoint, reloaded.Model, vendor, endpoint, model)
	}
}

// TestServeAnnouncesOnlyAfterWiring pins the ordering in runDaemon: the
// handshake must not reach a frontend before the status and agent handlers
// are registered, or a frontend attaching on the handshake races a
// half-initialised API.
func TestServeAnnouncesOnlyAfterWiring(t *testing.T) {
	src, err := os.ReadFile("daemon.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	start := strings.Index(text, "webuiSrv.Start(webuiAddr)")
	status := strings.Index(text, "webuiSrv.SetStatusFn(")
	hook := strings.Index(text, "serveReadyHook(serveReady{")
	if start < 0 || status < 0 || hook < 0 {
		t.Fatalf("runDaemon must start the WebUI, wire status, then announce (start=%d status=%d hook=%d)", start, status, hook)
	}
	if !(start < status && status < hook) {
		t.Fatalf("handshake must be announced after the API is wired: start=%d status=%d hook=%d", start, status, hook)
	}
	if strings.Count(text, "serveReadyHook(serveReady{") != 1 {
		t.Fatal("the handshake must be announced exactly once")
	}
}

// TestWriteServeReadyFileIsAtomicAndPrivate: the file carries the bearer
// token, so it must appear in one piece and be readable by its owner only.
func TestWriteServeReadyFileIsAtomicAndPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "ready.json")
	ready := serveReady{Type: serveType, Addr: "127.0.0.1:1", Token: "secret"}
	line, err := json.Marshal(ready)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeServeReadyFile(path, line); err != nil {
		t.Fatalf("writeServeReadyFile: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtimeSupportsFileMode() && info.Mode().Perm() != 0o600 {
		t.Fatalf("ready file mode = %v, want 0600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "ready.json" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("temporary ready files must not linger, dir has %v", names)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var back serveReady
	if err := json.Unmarshal(got, &back); err != nil || back.Token != "secret" {
		t.Fatalf("ready file content = %q err=%v", got, err)
	}
}

func runtimeSupportsFileMode() bool { return runtime.GOOS != "windows" }

func serveTestJSON(t *testing.T, method, url, token string, body any, out any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s = %d, want 200: %s", method, url, resp.StatusCode, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatalf("%s %s: decoding %q: %v", method, url, data, err)
		}
	}
}

func serveTestStatus(t *testing.T, method, url, token string) int {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}
