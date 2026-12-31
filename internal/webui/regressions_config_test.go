// config regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue2188_test.go ----

func TestMaskIMConfigNestedAndKeyFamily(t *testing.T) {
	in := config.IMConfig{Adapters: map[string]config.IMAdapterConfig{
		"nostr": {Extra: map[string]interface{}{
			"private_key": "nsec1secret",
			"display":     "my relay",
			"stt": map[string]interface{}{
				"api_key": "sk-stt",
				"model":   "whisper",
			},
		}},
	}}
	out := maskIMConfig(in)
	a := out.Adapters["nostr"]
	if s, _ := a.Extra["private_key"].(string); s != "__unchanged__" {
		t.Fatalf("nostr private_key must be masked, got %v", a.Extra["private_key"])
	}
	if a.Extra["display"] != "my relay" {
		t.Fatalf("benign top-level value must pass, got %v", a.Extra["display"])
	}
	stt, ok := a.Extra["stt"].(map[string]interface{})
	if !ok {
		t.Fatalf("nested map must stay a map, got %T", a.Extra["stt"])
	}
	if stt["api_key"] != "__unchanged__" {
		t.Fatalf("nested stt.api_key must be masked, got %v", stt["api_key"])
	}
	if stt["model"] != "whisper" {
		t.Fatalf("nested benign value must pass, got %v", stt["model"])
	}

	blob, _ := json.Marshal(out)
	if zz2188contains(string(blob), "nsec1secret") || zz2188contains(string(blob), "sk-stt") {
		t.Fatalf("masked JSON still carries secrets: %s", blob)
	}

	prev := in
	restored := restoreMaskedIMCredentials(prev, out)
	ra := restored.Adapters["nostr"]
	if ra.Extra["private_key"] != "nsec1secret" {
		t.Fatalf("top-level sentinel must deep-restore, got %v", ra.Extra["private_key"])
	}
	rstt, ok := ra.Extra["stt"].(map[string]interface{})
	if !ok || rstt["api_key"] != "sk-stt" {
		t.Fatalf("nested sentinel must deep-restore, got %v", ra.Extra["stt"])
	}
	var _ = blob
}

func zz2188contains(h, n string) bool {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return true
		}
	}
	return false
}

// ---- from zz_issue5298_test.go ----

// #5298: PUT /api/config 白名单合并契约。此前 handleConfig 对非 GET 恒 405,
// 设置页「配置/常规」保存按钮自 #5277 起从未工作过。

func putConfigBody(t *testing.T, s *Server, body string) (int, map[string]interface{}) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/config", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+s.Token())
	w := httptest.NewRecorder()
	s.handleConfig(w, req)
	var out map[string]interface{}
	_ = json.NewDecoder(w.Body).Decode(&out)
	return w.Code, out
}

func Test5298_ConfigPUTWhitelistApplies(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.FilePath = filepath.Join(t.TempDir(), "ggcode.yaml")
	s := NewServer(cfg)

	code, out := putConfigBody(t, s, `{"language":"en","max_iterations":42,"allowed_dirs":["/a","/b"],"bogus_key":1,"vendors":{}}`)
	if code != http.StatusOK {
		t.Fatalf("want 200, got %d: %v", code, out)
	}
	if s.cfg.Language != "en" || s.cfg.MaxIterations != 42 {
		t.Fatalf("scalars not applied: language=%q max=%d", s.cfg.Language, s.cfg.MaxIterations)
	}
	if len(s.cfg.AllowedDirs) != 2 || s.cfg.AllowedDirs[0] != "/a" {
		t.Fatalf("allowed_dirs not applied: %v", s.cfg.AllowedDirs)
	}
	applied, _ := out["applied"].([]interface{})
	if len(applied) != 3 {
		t.Fatalf("want 3 applied, got %v", out["applied"])
	}
	ignored, _ := out["ignored"].([]interface{})
	if len(ignored) != 2 {
		t.Fatalf("want bogus_key+vendors ignored, got %v", out["ignored"])
	}
}

func Test5298_ConfigPUTWrongTypeRejected(t *testing.T) {
	cfg := config.DefaultConfig()
	orig := cfg.Language
	s := NewServer(cfg)

	code, out := putConfigBody(t, s, `{"language":123}`)
	if code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d: %v", code, out)
	}
	if s.cfg.Language != orig {
		t.Fatalf("config mutated on rejected PUT: %q -> %q", orig, s.cfg.Language)
	}
}

func Test5298_ConfigPUTBadJSONRejected(t *testing.T) {
	s := NewServer(config.DefaultConfig())

	code, _ := putConfigBody(t, s, `{not json`)
	if code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", code)
	}
}

func Test5298_ConfigPUTVendorCoherenceValidated(t *testing.T) {
	cfg := config.DefaultConfig()
	if len(cfg.Vendors) == 0 {
		t.Skip("default config has no vendors")
	}
	s := NewServer(cfg)

	// 不存在的 vendor 应被 SetActiveSelection 拒绝而非静默写入(#5297 同族教训)
	code, _ := putConfigBody(t, s, `{"vendor":"no-such-vendor"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("want 400 for unknown vendor, got %d", code)
	}
	if s.cfg.Vendor == "no-such-vendor" {
		t.Fatal("unknown vendor silently applied")
	}
}
