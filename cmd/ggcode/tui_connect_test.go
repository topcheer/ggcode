package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
)

// tui2-retirement U5 (F3): the /connect host. Rows never carry a key value,
// saves keep the secret in keys.env, a rotated key reaches the live agent
// before the next turn, discovery appends the endpoint's models.

// connectFakeVendor is an OpenAI-compatible vendor: GET /v1/models lists
// model-a / model-b, POST /v1/chat/completions streams one chunk and records
// the Authorization header of every chat request.
type connectFakeVendor struct {
	server   *httptest.Server
	auth     []string
	models   []string
	mu       sync.Mutex
	modelGET int
}

func newConnectFakeVendor(t *testing.T) *connectFakeVendor {
	t.Helper()
	fv := &connectFakeVendor{models: []string{"model-a", "model-b"}}
	fv.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models"):
			fv.mu.Lock()
			fv.modelGET++
			models := fv.models
			fv.mu.Unlock()
			data := make([]map[string]string, 0, len(models))
			for _, m := range models {
				data = append(data, map[string]string{"id": m})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat/completions"):
			fv.mu.Lock()
			fv.auth = append(fv.auth, r.Header.Get("Authorization"))
			fv.mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			fl := w.(http.Flusher)
			fmt.Fprintf(w, "data: %s\n\n", `{"id":"1","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":null}]}`)
			fmt.Fprintf(w, "data: %s\n\n", `{"id":"1","object":"chat.completion.chunk","created":0,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
			fmt.Fprint(w, "data: [DONE]\n\n")
			fl.Flush()
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	t.Cleanup(fv.server.Close)
	return fv
}

func (fv *connectFakeVendor) authHeaders() []string {
	fv.mu.Lock()
	defer fv.mu.Unlock()
	return append([]string(nil), fv.auth...)
}

// newConnectTestHost builds a config in a temp HOME with the fake vendor's
// endpoint and a host whose modelsChanged counts calls.
func newConnectTestHost(t *testing.T, fv *connectFakeVendor, key string) (*tuiConnect, *config.Config, string, *int) {
	t.Helper()
	cfg, home := nativeOnboardTestConfig(t)
	if err := cfg.AddVendor("fakeco", "Fake Vendor", ""); err != nil {
		t.Fatalf("AddVendor: %v", err)
	}
	if err := cfg.AddEndpoint("fakeco", "default", "openai", fv.server.URL+"/v1", ""); err != nil {
		t.Fatalf("AddEndpoint: %v", err)
	}
	if key != "" {
		if err := cfg.SetEndpointAPIKey("fakeco", "default", key, false); err != nil {
			t.Fatalf("SetEndpointAPIKey: %v", err)
		}
	}
	if err := cfg.SaveScoped("global"); err != nil {
		t.Fatalf("SaveScoped: %v", err)
	}
	changed := 0
	c := &tuiConnect{
		cfg:           cfg,
		curSession:    func() *session.Session { return nil },
		modelsChanged: func() { changed++ },
	}
	return c, cfg, home, &changed
}

// connectStringFields flattens every string reachable in v (structs, slices,
// maps) so a test can assert a secret appears nowhere in what the page gets.
func connectStringFields(v reflect.Value) []string {
	var out []string
	switch v.Kind() {
	case reflect.String:
		out = append(out, v.String())
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			out = append(out, connectStringFields(v.Index(i))...)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			out = append(out, connectStringFields(v.Field(i))...)
		}
	}
	return out
}

func TestConnectInfosStatusAndNoSecrets(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, home, _ := newConnectTestHost(t, fv, "")
	// The vendor-level key also owns <VENDOR>_DEFAULT_API_KEY (config_keys
	// syncVendorKeyEnv), so the default endpoint inherits it; a second
	// endpoint gets its own key.
	if err := cfg.SetEndpointAPIKey("fakeco", "", "sk-vendor-sentinel-KEY", true); err != nil {
		t.Fatalf("vendor key: %v", err)
	}
	if err := cfg.AddEndpoint("fakeco", "eu", "openai", fv.server.URL+"/v1", ""); err != nil {
		t.Fatalf("AddEndpoint eu: %v", err)
	}
	if err := cfg.SetEndpointAPIKey("fakeco", "eu", "sk-endpoint-sentinel-KEY", false); err != nil {
		t.Fatalf("eu key: %v", err)
	}
	if err := cfg.AddVendor("bareco", "Bare Vendor", ""); err != nil {
		t.Fatalf("AddVendor bareco: %v", err)
	}
	if err := cfg.SetActiveSelection("fakeco", "default", "model-a"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	// keys.env holds both secrets; the YAML must not.
	keys, err := os.ReadFile(filepath.Join(home, ".ggcode", "keys.env"))
	if err != nil {
		t.Fatalf("keys.env: %v", err)
	}
	for _, secret := range []string{"sk-endpoint-sentinel-KEY", "sk-vendor-sentinel-KEY"} {
		if !strings.Contains(string(keys), secret) {
			t.Fatalf("keys.env missing %q:\n%s", secret, keys)
		}
	}
	infos := c.infos()
	var got []string
	for _, in := range infos {
		for _, s := range connectStringFields(reflect.ValueOf(in)) {
			if strings.Contains(s, "sentinel") {
				t.Fatalf("row %s/%s leaks a key value: %q", in.Vendor, in.Endpoint, s)
			}
		}
		if in.Vendor != "fakeco" && in.Vendor != "bareco" {
			// The fresh config carries every built-in preset.
			continue
		}
		got = append(got, fmt.Sprintf("%s/%s:%s:%s", in.Vendor, in.Endpoint, in.KeyStatus, in.KeyEnvVar))
	}
	want := []string{
		"bareco/::",
		"fakeco/default:vendor key:FAKECO_API_KEY",
		"fakeco/eu:key ready:FAKECO_EU_API_KEY",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	for _, in := range infos {
		if in.Vendor == "bareco" {
			if in.EndpointName != connectNoEndpoint || !in.Deletable {
				t.Fatalf("vendor without endpoints = %+v", in)
			}
		}
		if in.Vendor == "fakeco" && in.Endpoint == "default" {
			if !in.Active || !in.SupportsDiscovery || !in.Deletable || in.Protocol != "openai" || in.BaseURL != fv.server.URL+"/v1" {
				t.Fatalf("active row = %+v", in)
			}
			if strings.Join(in.Models, ",") != "model-a" {
				t.Fatalf("models = %q, want the selected model only", in.Models)
			}
		}
	}
	// A plaintext key hand-edited into the YAML is reported the same way and
	// still never shown.
	vc := cfg.Vendors["fakeco"]
	ep := vc.Endpoints["eu"]
	ep.APIKey = "sk-plaintext-sentinel-KEY"
	vc.Endpoints["eu"] = ep
	cfg.Vendors["fakeco"] = vc
	for _, in := range c.infos() {
		for _, s := range connectStringFields(reflect.ValueOf(in)) {
			if strings.Contains(s, "plaintext-sentinel") {
				t.Fatalf("plaintext key leaked: %q", s)
			}
		}
		if in.Vendor == "fakeco" && in.Endpoint == "eu" && in.KeyStatus != "key ready" {
			t.Fatalf("eu status = %q, want key ready", in.KeyStatus)
		}
	}
}

func TestConnectSaveVendorFormKeepsSecretsInKeysEnv(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, home, changed := newConnectTestHost(t, fv, "")
	err := c.save(tui2.ConnectConfigInfo{
		Mode: "vendor", Vendor: "newco", VendorName: "New Vendor", Endpoint: "default",
		Protocol: "openai", BaseURL: fv.server.URL + "/v1", APIKey: "sk-new-vendor-KEY",
	})
	if err != nil {
		t.Fatalf("save vendor: %v", err)
	}
	if *changed != 1 {
		t.Fatalf("modelsChanged called %d times, want 1", *changed)
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// config.Load expands ${VAR} references, so the file is the place to
	// check the persisted reference.
	vc, ok := reloaded.Vendors["newco"]
	if !ok {
		t.Fatalf("newco not persisted: %v", reloaded.Vendors)
	}
	ep := vc.Endpoints["default"]
	if ep.BaseURL != fv.server.URL+"/v1" || ep.Protocol != "openai" {
		t.Fatalf("endpoint = %+v", ep)
	}
	vendorsYAML, err := os.ReadFile(filepath.Join(home, ".ggcode", "vendors.yaml"))
	if err != nil {
		t.Fatalf("vendors.yaml: %v", err)
	}
	if !strings.Contains(string(vendorsYAML), "api_key: ${NEWCO_DEFAULT_API_KEY}") {
		t.Fatalf("vendors.yaml api_key is not a ${VAR} reference:\n%s", vendorsYAML)
	}
	keys, err := os.ReadFile(filepath.Join(home, ".ggcode", "keys.env"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if !strings.Contains(string(keys), "sk-new-vendor-KEY") {
		t.Fatalf("keys.env missing the key:\n%s", keys)
	}
	for _, f := range []string{"ggcode.yaml", "vendors.yaml"} {
		data, err := os.ReadFile(filepath.Join(home, ".ggcode", f))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if strings.Contains(string(data), "sk-new-vendor-KEY") {
			t.Fatalf("%s contains the key:\n%s", f, data)
		}
	}
	rows := c.infos()
	var row tui2.ConnectInfo
	for _, in := range rows {
		if in.Vendor == "newco" && in.Endpoint == "default" {
			row = in
		}
	}
	if row.KeyStatus != "key ready" || row.VendorName != "New Vendor" {
		t.Fatalf("newco row = %+v", row)
	}
}

func TestConnectSaveKeyKeepRotateClear(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, home, _ := newConnectTestHost(t, fv, "sk-first-KEY")
	keysPath := filepath.Join(home, ".ggcode", "keys.env")
	readKeys := func() string {
		data, err := os.ReadFile(keysPath)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return string(data)
	}
	// keep: blank + no clear leaves the stored key alone
	if err := c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "fakeco", Endpoint: "default"}); err != nil {
		t.Fatalf("keep: %v", err)
	}
	if keys := readKeys(); !strings.Contains(keys, "sk-first-KEY") {
		t.Fatalf("keep dropped the key:\n%s", keys)
	}
	// rotate: the new key replaces the old one, the YAML keeps the reference
	if err := c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "fakeco", Endpoint: "default", APIKey: "sk-rotated-KEY"}); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	keys := readKeys()
	if !strings.Contains(keys, "sk-rotated-KEY") || strings.Contains(keys, "sk-first-KEY") {
		t.Fatalf("rotate keys.env = %q", keys)
	}
	if cfg.Vendors["fakeco"].Endpoints["default"].APIKey != "${FAKECO_DEFAULT_API_KEY}" {
		t.Fatalf("yaml api_key = %q", cfg.Vendors["fakeco"].Endpoints["default"].APIKey)
	}
	// clear: explicit, removes the keys.env entry and the reference
	if err := c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "fakeco", Endpoint: "default", ClearKey: true}); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if keys := readKeys(); strings.Contains(keys, "sk-rotated-KEY") || strings.Contains(keys, "FAKECO_DEFAULT_API_KEY=") {
		t.Fatalf("clear left the key:\n%s", keys)
	}
	if got := cfg.Vendors["fakeco"].Endpoints["default"].APIKey; got != "" {
		t.Fatalf("clear left api_key = %q", got)
	}
	for _, in := range c.infos() {
		if in.Vendor == "fakeco" && in.Endpoint == "default" && in.KeyStatus != "key missing" {
			t.Fatalf("status after clear = %q", in.KeyStatus)
		}
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := reloaded.Vendors["fakeco"].Endpoints["default"].APIKey; got != "" {
		t.Fatalf("persisted api_key after clear = %q", got)
	}
}

func TestConnectSaveNeverReturnsTheTypedKey(t *testing.T) {
	c := &tuiConnect{cfg: &config.Config{}, modelsChanged: func() {}}
	err := c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "nope", Endpoint: "default", APIKey: "sk-typed-sentinel-KEY"})
	if err == nil {
		t.Fatal("expected an error for an unknown vendor")
	}
	if strings.Contains(err.Error(), "sk-typed-sentinel-KEY") {
		t.Fatalf("error echoes the key: %v", err)
	}
	// The belt itself: a setter that echoed the key gets redacted.
	wrapped := connectRedact(fmt.Errorf("persisting sk-leaky-KEY failed"), "sk-leaky-KEY")
	if strings.Contains(wrapped.Error(), "sk-leaky-KEY") || !strings.Contains(wrapped.Error(), "[REDACTED]") {
		t.Fatalf("connectRedact = %v", wrapped)
	}
	if connectRedact(fmt.Errorf("x"), "") == nil || connectRedact(nil, "k") != nil {
		t.Fatal("connectRedact must pass nil / secretless errors through")
	}
}

func TestConnectRotatedKeyReachesTheLiveAgentBeforeTheNextTurn(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, _, _ := newConnectTestHost(t, fv, "sk-first-KEY")
	if err := cfg.SetActiveSelection("fakeco", "default", "model-a"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	resolved, prov, err := agentruntime.ResolveCurrentSelection(cfg)
	if err != nil {
		t.Fatalf("ResolveCurrentSelection: %v", err)
	}
	ag := agent.NewAgent(prov, toolpkg.NewRegistry(), "", 1)
	c.ag = ag
	run := func() {
		if err := ag.RunStream(context.Background(), "hello", func(provider.StreamEvent) {}); err != nil {
			t.Fatalf("RunStream: %v", err)
		}
	}
	run()
	if got := fv.authHeaders(); len(got) != 1 || got[0] != "Bearer sk-first-KEY" {
		t.Fatalf("first request auth = %q", got)
	}
	if err := c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "fakeco", Endpoint: "default", APIKey: "sk-rotated-KEY"}); err != nil {
		t.Fatalf("rotate: %v", err)
	}
	run()
	got := fv.authHeaders()
	if len(got) != 2 || got[1] != "Bearer sk-rotated-KEY" {
		t.Fatalf("request after rotate auth = %q (resolved model %q)", got, resolved.Model)
	}
	// The session's own selection wins over the config's: an edit to another
	// endpoint than the one the session runs changes nothing live.
	ses := &session.Session{Vendor: "fakeco", Endpoint: "eu", Model: "model-b"}
	c.curSession = func() *session.Session { return ses }
	if err := c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "fakeco", Endpoint: "default", APIKey: "sk-third-KEY"}); err != nil {
		t.Fatalf("rotate while the session runs eu: %v", err)
	}
	run()
	if got := fv.authHeaders(); len(got) != 3 || got[2] != "Bearer sk-rotated-KEY" {
		t.Fatalf("the eu session must keep its own provider, auth = %q", got)
	}
}

func TestConnectDiscoverAppendsModelsAndPersists(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, _, changed := newConnectTestHost(t, fv, "sk-disco-KEY")
	if err := cfg.SetEndpointModels("fakeco", "default", []string{"manual-model"}); err != nil {
		t.Fatalf("SetEndpointModels: %v", err)
	}
	models, err := c.discover("fakeco", "default")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if strings.Join(models, ",") != "model-a,model-b" {
		t.Fatalf("models = %q", models)
	}
	if got := strings.Join(cfg.Vendors["fakeco"].Endpoints["default"].Models, ","); got != "manual-model,model-a,model-b" {
		t.Fatalf("configured models = %q, want manual + discovered", got)
	}
	if *changed != 1 {
		t.Fatalf("modelsChanged = %d, want 1", *changed)
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := strings.Join(reloaded.Vendors["fakeco"].Endpoints["default"].Models, ","); got != "manual-model,model-a,model-b" {
		t.Fatalf("persisted models = %q", got)
	}
	for _, in := range c.infos() {
		if in.Vendor == "fakeco" && in.Endpoint == "default" && strings.Join(in.Models, ",") != "manual-model,model-a,model-b" {
			t.Fatalf("row models = %q", in.Models)
		}
	}
	// The cache is bypassed: a second listing sees a changed endpoint.
	fv.mu.Lock()
	fv.models = []string{"model-c"}
	fv.mu.Unlock()
	models, err = c.discover("fakeco", "default")
	if err != nil || strings.Join(models, ",") != "model-c" {
		t.Fatalf("second discover = %q, %v", models, err)
	}
	// An endpoint the fake does not know is an error, not a panic.
	if _, err := c.discover("fakeco", "nope"); err == nil {
		t.Fatal("unknown endpoint must fail")
	}
}

func TestConnectRemoveRefusesActiveAndClearsKeysEnv(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, home, _ := newConnectTestHost(t, fv, "sk-default-KEY")
	if err := cfg.AddEndpoint("fakeco", "eu", "openai", fv.server.URL+"/v1", "sk-eu-KEY"); err != nil {
		t.Fatalf("AddEndpoint eu: %v", err)
	}
	if err := cfg.SetActiveSelection("fakeco", "default", "model-a"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	if err := c.remove("endpoint", "fakeco", "default"); err == nil || !strings.Contains(err.Error(), "/model") {
		t.Fatalf("removing the active endpoint = %v, want a refusal pointing at /model", err)
	}
	if err := c.remove("vendor", "fakeco", ""); err == nil {
		t.Fatal("removing the active vendor must be refused")
	}
	if err := c.remove("endpoint", "fakeco", "eu"); err != nil {
		t.Fatalf("remove eu: %v", err)
	}
	keys, err := os.ReadFile(filepath.Join(home, ".ggcode", "keys.env"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if strings.Contains(string(keys), "sk-eu-KEY") {
		t.Fatalf("keys.env kept the removed endpoint's key:\n%s", keys)
	}
	if !strings.Contains(string(keys), "sk-default-KEY") {
		t.Fatalf("keys.env lost the other endpoint's key:\n%s", keys)
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, ok := reloaded.Vendors["fakeco"].Endpoints["eu"]; ok {
		t.Fatal("eu still persisted")
	}
	if err := c.remove("endpoint", "nope", "default"); err == nil {
		t.Fatal("unknown vendor must fail")
	}
	if err := c.remove("other", "fakeco", "eu"); err == nil {
		t.Fatal("unknown kind must fail")
	}
}

func TestConnectSaveModelsLimitsAndURL(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, _, _ := newConnectTestHost(t, fv, "sk-KEY")
	if err := c.save(tui2.ConnectConfigInfo{Mode: "models", Vendor: "fakeco", Endpoint: "default", Models: []string{"m1", "m1", " m2 "}}); err != nil {
		t.Fatalf("models: %v", err)
	}
	if got := strings.Join(cfg.Vendors["fakeco"].Endpoints["default"].Models, ","); got != "m1,m2" {
		t.Fatalf("models = %q", got)
	}
	if err := c.save(tui2.ConnectConfigInfo{Mode: "limits", Vendor: "fakeco", Endpoint: "default", ContextWindow: 123456, MaxTokens: 8192}); err != nil {
		t.Fatalf("limits: %v", err)
	}
	ep := cfg.Vendors["fakeco"].Endpoints["default"]
	if ep.ContextWindow != 123456 || ep.MaxTokens != 8192 {
		t.Fatalf("limits = %+v", ep)
	}
	if err := c.save(tui2.ConnectConfigInfo{Mode: "url", Vendor: "fakeco", Endpoint: "default", Protocol: "openai", BaseURL: fv.server.URL + "/api/v1"}); err != nil {
		t.Fatalf("url: %v", err)
	}
	if got := cfg.Vendors["fakeco"].Endpoints["default"].BaseURL; got != fv.server.URL+"/api/v1" {
		t.Fatalf("base url = %q", got)
	}
	if err := c.save(tui2.ConnectConfigInfo{Mode: "bogus"}); err == nil {
		t.Fatal("unknown mode must fail")
	}
	if err := (&tuiConnect{}).save(tui2.ConnectConfigInfo{Mode: "key"}); err == nil {
		t.Fatal("nil config must fail")
	}
	if infos := (*tuiConnect)(nil).infos(); infos != nil {
		t.Fatal("nil host rows must be nil")
	}
}
