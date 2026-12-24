package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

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
	// modelsPark, when set, parks every /models request for that long after a
	// signal on modelsEntered - the discovery window. The park ends on a timer,
	// never by the test goroutine's hand: a release from the goroutine that
	// plays the UI would order the discovery goroutine's later writes after the
	// UI's (net/http's pooled buffers are race-annotated), hiding the race the
	// window exists to expose.
	modelsEntered chan struct{}
	modelsPark    time.Duration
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
			gate, entered := fv.modelsPark, fv.modelsEntered
			fv.mu.Unlock()
			if gate > 0 {
				entered <- struct{}{}
				time.Sleep(gate)
			}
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

// parkModels makes the /models requests park for d after signalling
// waitModelsEntered: the discovery window a test acts in. d must stay under
// the discovery client's 8 s timeout.
func (fv *connectFakeVendor) parkModels(d time.Duration) {
	fv.mu.Lock()
	defer fv.mu.Unlock()
	fv.modelsPark = d
	fv.modelsEntered = make(chan struct{}, 4)
}

func (fv *connectFakeVendor) waitModelsEntered(t *testing.T) {
	t.Helper()
	fv.mu.Lock()
	entered := fv.modelsEntered
	fv.mu.Unlock()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the discovery request never reached the fake vendor")
	}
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
	// The panel's sequencing: resolve on the UI goroutine, list off it, persist
	// back on it.
	list, err := c.discover("fakeco", "default")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	models, err := list()
	if err != nil {
		t.Fatalf("listing: %v", err)
	}
	if strings.Join(models, ",") != "model-a,model-b" {
		t.Fatalf("models = %q", models)
	}
	if err := c.discovered("fakeco", "default", models); err != nil {
		t.Fatalf("discovered: %v", err)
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
	list, err = c.discover("fakeco", "default")
	if err != nil {
		t.Fatalf("second discover: %v", err)
	}
	if models, err = list(); err != nil || strings.Join(models, ",") != "model-c" {
		t.Fatalf("second listing = %q, %v", models, err)
	}
	// An endpoint the fake does not know is an error from the resolve, not a
	// panic and not a listing.
	if list, err := c.discover("fakeco", "nope"); err == nil || list != nil {
		t.Fatalf("unknown endpoint discover = %v, want an error and no listing", err)
	}
	if _, err := (&tuiConnect{}).discover("fakeco", "default"); err == nil {
		t.Fatal("nil config discover must fail")
	}
	if err := (&tuiConnect{}).discovered("fakeco", "default", nil); err == nil {
		t.Fatal("nil config discovered must fail")
	}
}

func TestConnectRemoveRefusesActiveAndClearsKeysEnv(t *testing.T) {
	// D7 (#6232 A8b-1): every refusal carries its catalog key and args so
	// the /connect panel renders it in the interface language; Error() keeps
	// the English sentence for every other caller.
	assertRefusalKey := func(err error) {
		t.Helper()
		var r *tui2.ConnectRefusal
		if !errors.As(err, &r) || r == nil {
			t.Fatalf("refusal = %T (%v), want *tui2.ConnectRefusal", err, err)
		}
		if r.Key == "" || len(r.Args) == 0 || !strings.HasSuffix(r.Key, "switch with /model first") {
			t.Fatalf("refusal key/args = %q / %v, want the catalog sentence with its placeholders", r.Key, r.Args)
		}
		if got := fmt.Sprintf(r.Key, r.Args...); got != r.Reason {
			t.Fatalf("fmt.Sprintf(key, args...) = %q, want Reason %q", got, r.Reason)
		}
	}
	fv := newConnectFakeVendor(t)
	c, cfg, home, _ := newConnectTestHost(t, fv, "sk-default-KEY")
	if err := cfg.AddEndpoint("fakeco", "eu", "openai", fv.server.URL+"/v1", "sk-eu-KEY"); err != nil {
		t.Fatalf("AddEndpoint eu: %v", err)
	}
	if err := cfg.SetActiveSelection("fakeco", "default", "model-a"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	err := c.remove("endpoint", "fakeco", "default")
	if err == nil || !strings.Contains(err.Error(), "/model") {
		t.Fatalf("removing the active endpoint = %v, want a refusal pointing at /model", err)
	}
	var refusal *tui2.ConnectRefusal
	if !errors.As(err, &refusal) || refusal == nil {
		t.Fatalf("the active-endpoint refusal = %T (%v), want *tui2.ConnectRefusal so the panel shows the reason", err, err)
	}
	assertRefusalKey(err)
	if err := c.remove("vendor", "fakeco", ""); err == nil {
		t.Fatal("removing the active vendor must be refused")
	} else {
		assertRefusalKey(err)
	}
	// A session-scoped run keeps its own endpoint even when it is not the
	// config's active one (applySessionProvider): deleting it - or its vendor -
	// is refused with the reason and the /model hint, and nothing is removed
	// (#6222 review: this used to succeed silently).
	c.curSession = func() *session.Session { return &session.Session{Vendor: "fakeco", Endpoint: "eu"} }
	err = c.remove("endpoint", "fakeco", "eu")
	if err == nil || !strings.Contains(err.Error(), "/model") || !strings.Contains(err.Error(), "session") {
		t.Fatalf("removing the session's endpoint = %v, want a refusal naming the session and pointing at /model", err)
	}
	refusal = nil
	if !errors.As(err, &refusal) || refusal == nil {
		t.Fatalf("the session refusal = %T (%v), want *tui2.ConnectRefusal so the panel shows the reason", err, err)
	}
	assertRefusalKey(err)
	if err := c.remove("vendor", "fakeco", ""); err == nil || !strings.Contains(err.Error(), "/model") {
		t.Fatalf("removing the session's (also active) vendor = %v, want a refusal pointing at /model", err)
	} else {
		assertRefusalKey(err)
	}
	if _, ok := cfg.Vendors["fakeco"].Endpoints["eu"]; !ok {
		t.Fatal("the refused delete removed eu anyway")
	}
	// Another session's endpoint is not protected: the refusal is specific.
	c.curSession = func() *session.Session { return &session.Session{Vendor: "fakeco", Endpoint: "default"} }
	if err := c.remove("endpoint", "fakeco", "eu"); err != nil {
		t.Fatalf("remove eu while the session runs default: %v", err)
	}
	// The session's vendor without an endpoint still protects the vendor (a
	// non-active one, or the active-vendor refusal would fire first).
	if err := cfg.AddVendor("otherco", "Other", ""); err != nil {
		t.Fatalf("AddVendor otherco: %v", err)
	}
	c.curSession = func() *session.Session { return &session.Session{Vendor: "otherco"} }
	if err := c.remove("vendor", "otherco", ""); err == nil || !strings.Contains(err.Error(), "/model") || !strings.Contains(err.Error(), "session") {
		t.Fatalf("removing the session's vendor (no session endpoint) = %v, want a refusal pointing at /model", err)
	}
	if _, ok := cfg.Vendors["otherco"]; !ok {
		t.Fatal("the refused delete removed otherco anyway")
	}
	// Without a live session the config's active selection is the only guard.
	c.curSession = func() *session.Session { return nil }
	if err := c.remove("vendor", "otherco", ""); err != nil {
		t.Fatalf("remove otherco without a session: %v", err)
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

// #6222 review (D5-3): an OAuth row carries no key variable (the login is the
// credential), and a vendor-key row names the vendor's variable - the one in
// use - not the endpoint reference that failed to resolve.
func TestConnectKeyStatusEnvHints(t *testing.T) {
	status, envVar, usable := connectKeyStatus("copilot", config.VendorConfig{APIKey: "${COPILOT_API_KEY}"}, "default",
		config.EndpointConfig{AuthType: "oauth", APIKey: "${COPILOT_DEFAULT_API_KEY}"})
	if status != connectOAuth || usable || envVar != "" {
		t.Fatalf("oauth row = (%q, %q, %v), want (oauth, no env hint, not key-usable)", status, envVar, usable)
	}
	t.Setenv("RELAY_API_KEY", "sk-relay-KEY")
	t.Setenv("RELAY_EU_API_KEY", "sk-eu-KEY")
	vc := config.VendorConfig{APIKey: "${RELAY_API_KEY}"}
	// The endpoint's own reference does not expand: the vendor key is in use.
	status, envVar, usable = connectKeyStatus("relay", vc, "eu", config.EndpointConfig{APIKey: "${UNSET_ENDPOINT_VAR}"})
	if status != connectVendorKey || !usable || envVar != "RELAY_API_KEY" {
		t.Fatalf("vendor-key row = (%q, %q, %v), want (vendor key, RELAY_API_KEY, usable)", status, envVar, usable)
	}
	// An endpoint without a reference inherits the vendor key and its name.
	status, envVar, usable = connectKeyStatus("relay", vc, "eu", config.EndpointConfig{})
	if status != connectVendorKey || !usable || envVar != "RELAY_API_KEY" {
		t.Fatalf("inherited vendor-key row = (%q, %q, %v), want (vendor key, RELAY_API_KEY, usable)", status, envVar, usable)
	}
	// A resolving endpoint key names its own variable.
	status, envVar, usable = connectKeyStatus("relay", vc, "eu", config.EndpointConfig{APIKey: "${RELAY_EU_API_KEY}"})
	if status != connectKeyReady || !usable || envVar != "RELAY_EU_API_KEY" {
		t.Fatalf("ready row = (%q, %q, %v), want (key ready, RELAY_EU_API_KEY, usable)", status, envVar, usable)
	}
	// A missing key names the variable to set: the endpoint's reference when
	// it has one, else the vendor's.
	status, envVar, usable = connectKeyStatus("relay", config.VendorConfig{}, "eu", config.EndpointConfig{APIKey: "${UNSET_ENDPOINT_VAR}"})
	if status != connectKeyMissing || usable || envVar != "UNSET_ENDPOINT_VAR" {
		t.Fatalf("missing row = (%q, %q, %v), want (key missing, UNSET_ENDPOINT_VAR, not usable)", status, envVar, usable)
	}
	status, envVar, usable = connectKeyStatus("relay", config.VendorConfig{APIKey: "${UNSET_VENDOR_VAR}"}, "eu", config.EndpointConfig{})
	if status != connectKeyMissing || usable || envVar != "UNSET_VENDOR_VAR" {
		t.Fatalf("missing vendor row = (%q, %q, %v), want (key missing, UNSET_VENDOR_VAR, not usable)", status, envVar, usable)
	}
}

// #6222 review (D5-1): Config has no lock, so a discovery may touch it on the
// UI goroutine only - the resolve before the listing and the persist after
// it; just the listing runs on another goroutine, exactly as the panel
// sequences it (connectDiscover). Run under -race: a /model switch on the
// goroutine playing the UI during the listing window must not race - the
// pre-fix host persisted on the discovery goroutine and this scenario
// reported DATA RACEs (connectMergeModels vs SetActiveSelection) - and the
// listing must still be persisted after the switch.
func TestConnectDiscoveryKeepsConfigAccessOnTheUIGoroutine(t *testing.T) {
	fv := newConnectFakeVendor(t)
	// The vendor parks on a timer: a release by the UI goroutine would order
	// the discovery goroutine's later work after the UI's write and hide a
	// race (net/http's pooled buffers are race-annotated).
	fv.parkModels(1500 * time.Millisecond)
	c, cfg, _, changed := newConnectTestHost(t, fv, "sk-disco-KEY")
	// UI goroutine: the resolve.
	list, err := c.discover("fakeco", "default")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	type listing struct {
		models []string
		err    error
	}
	done := make(chan listing, 1)
	go func() {
		models, err := list()
		done <- listing{models, err}
	}()
	fv.waitModelsEntered(t)
	// UI goroutine during the window: a /model switch (SetActiveSelection
	// writes the plain vendor/endpoint/model fields). Nothing pooled (fmt,
	// debug.Log) may run on this goroutine after the write until the listing
	// returns: sync.Pool's race annotations would order the discovery
	// goroutine's later work after it and hide a race.
	if err := cfg.SetActiveSelection("fakeco", "default", "model-b"); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil {
		t.Fatalf("listing: %v", got.err)
	}
	if strings.Join(got.models, ",") != "model-a,model-b" {
		t.Fatalf("listing = %q", got.models)
	}
	// UI goroutine: the persist, after the switch.
	if err := c.discovered("fakeco", "default", got.models); err != nil {
		t.Fatalf("discovered: %v", err)
	}
	if got := strings.Join(cfg.Vendors["fakeco"].Endpoints["default"].Models, ","); got != "model-b,model-a" {
		t.Fatalf("configured models = %q, want the switched model first, then the listing", got)
	}
	if *changed != 1 {
		t.Fatalf("modelsChanged = %d, want 1", *changed)
	}
	reloaded, err := config.Load(cfg.FilePath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got := strings.Join(reloaded.Vendors["fakeco"].Endpoints["default"].Models, ","); got != "model-b,model-a" || reloaded.Model != "model-b" {
		t.Fatalf("persisted models = %q selection %q, want the listing and the switch on disk", got, reloaded.Model)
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

// connectSentenceKey is the catalog key of a host error when the host handed
// the page a sentence (a *tui2.ConnectRefusal), "" for a plain error.
func connectSentenceKey(err error) string {
	var refusal *tui2.ConnectRefusal
	if errors.As(err, &refusal) && refusal != nil {
		return refusal.Key
	}
	return ""
}

// L2b e1 (#6252): the host's seven user-facing sentences that are not refusals
// - a config that could not be written, a live provider that could not be
// refreshed, a vendor / endpoint that is not configured, names left blank -
// reach the page as *tui2.ConnectRefusal carrying the catalog key, so the
// panel renders them in the interface language (tui2.connectSafeError)
// instead of "<op> failed: <English>". Reason stays the full English sentence
// for Error(). Mutation: any site back to fmt.Errorf -> its row fails.
func TestConnectHostSentencesCarryCatalogKeys(t *testing.T) {
	fv := newConnectFakeVendor(t)
	c, cfg, _, _ := newConnectTestHost(t, fv, "")
	// config unavailable: four sites, one key.
	for name, err := range map[string]error{
		"save":       (&tuiConnect{}).save(tui2.ConnectConfigInfo{Mode: "key"}),
		"remove":     (&tuiConnect{}).remove("endpoint", "fakeco", "default"),
		"discover":   func() error { _, err := (*tuiConnect)(nil).discover("fakeco", "default"); return err }(),
		"discovered": (*tuiConnect)(nil).discovered("fakeco", "default", nil),
	} {
		if got := connectSentenceKey(err); got != "config unavailable" {
			t.Errorf("%s without a config: key = %q, err = %v, want config unavailable", name, got, err)
		}
	}
	// Blank names on the vendor form (the form validates first; the host
	// still answers with a sentence).
	err := c.save(tui2.ConnectConfigInfo{Mode: "vendor", Vendor: "  ", Endpoint: ""})
	if got := connectSentenceKey(err); got != "vendor and endpoint names are required" {
		t.Fatalf("blank names: key = %q, err = %v", got, err)
	}
	// The vendor was added in memory but the YAML write failed.
	cfg.FilePath = "" // Save() refuses: the write cannot reach a file
	err = c.save(tui2.ConnectConfigInfo{Mode: "vendor", Vendor: "newco", VendorName: "New Vendor", Endpoint: "default",
		Protocol: "openai", BaseURL: fv.server.URL + "/v1"})
	if got := connectSentenceKey(err); got != "vendor %s added, but writing the config failed: %s" {
		t.Fatalf("failed config write: key = %q, err = %v", got, err)
	}
	var refusal *tui2.ConnectRefusal
	if !errors.As(err, &refusal) || len(refusal.Args) != 2 || refusal.Args[0] != "newco" {
		t.Fatalf("failed config write: refusal = %+v", refusal)
	}
	if want := "vendor newco added, but writing the config failed: "; !strings.HasPrefix(refusal.Reason, want) {
		t.Fatalf("Reason = %q, want prefix %q", refusal.Reason, want)
	}
	// The key was saved but the live provider could not be refreshed: with
	// the active selection on the endpoint and an agent to resync, clearing
	// the key leaves the selection without one.
	c, cfg, _, _ = newConnectTestHost(t, fv, "sk-KEY")
	if err := cfg.SetActiveSelection("fakeco", "default", "model-a"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	c.ag = &agent.Agent{} // nonzero, so resyncProvider resolves the selection
	err = c.save(tui2.ConnectConfigInfo{Mode: "key", Vendor: "fakeco", Endpoint: "default", ClearKey: true})
	if got := connectSentenceKey(err); got != "key saved, but the live provider could not be refreshed: %s" {
		t.Fatalf("cleared key: key = %q, err = %v", got, err)
	}
	if errors.As(err, &refusal) && !strings.Contains(refusal.Reason, "no api key configured") {
		t.Fatalf("Reason = %q, want the resolver's error in the sentence", refusal.Reason)
	}
	// Model discovery for an endpoint that is not configured (the discovery
	// trio; the page shows them as "Discovery failed: ...").
	if err := cfg.AddEndpoint("fakeco", "bare", "openai", "", ""); err != nil {
		t.Fatalf("AddEndpoint bare: %v", err)
	}
	for _, tc := range []struct {
		vendor, endpoint, key string
	}{
		{"ghost", "default", "vendor %s is not configured"},
		{"fakeco", "nope", "endpoint %s is not configured for vendor %s"},
		{"fakeco", "bare", "endpoint %s has no base_url configured"},
	} {
		_, err := c.resolveForDiscovery(tc.vendor, tc.endpoint)
		if got := connectSentenceKey(err); got != tc.key {
			t.Errorf("resolveForDiscovery(%s/%s): key = %q, err = %v, want %q", tc.vendor, tc.endpoint, got, err, tc.key)
		}
	}
	// discover() hands the page the same sentence (the form-less path).
	_, err = c.discover("ghost", "default")
	if got := connectSentenceKey(err); got != "vendor %s is not configured" {
		t.Fatalf("discover for an unknown vendor: key = %q, err = %v", got, err)
	}
	// A programming error stays a plain error.
	if got := connectSentenceKey(c.remove("bogus", "fakeco", "default")); got != "" {
		t.Fatalf("unknown delete kind = key %q, want a plain error", got)
	}
}
