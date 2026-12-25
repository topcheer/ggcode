package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// A DevEco endpoint carries the built-in per-model table plus a user row, as
// the loader produces it, saved under a temp config dir.
func newDevecoServer(t *testing.T) (*Server, string) {
	t.Helper()
	cfg := config.DefaultConfig()
	tmpDir := t.TempDir()
	cfg.FilePath = filepath.Join(tmpDir, "ggcode.yaml")
	cfg.Vendor, cfg.Endpoint, cfg.Model = "deveco", "cn", "GLM-5.3"
	vc := cfg.Vendors["deveco"]
	ep := vc.Endpoints["cn"]
	ep.ModelLimits = config.MergeModelLimitRows(ep.ModelLimits, map[string]config.ModelLimitConfig{"user-model": {ContextWindow: 222222}}, ep.ModelLimits)
	vc.Endpoints["cn"] = ep
	cfg.Vendors["deveco"] = vc
	if err := cfg.Save(); err != nil {
		t.Fatalf("initial save: %v", err)
	}
	return NewServer(cfg), tmpDir
}

func putModelLimits(t *testing.T, s *Server, body string) (int, map[string]config.ModelLimitConfig) {
	t.Helper()
	req := jsonBody(http.MethodPut, "/api/vendors/deveco/endpoints/cn", body)
	req.SetPathValue("vendor", "deveco")
	req.SetPathValue("endpoint", "cn")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT %s: status %d, body %s", body, w.Code, w.Body.String())
	}
	var resp struct {
		ModelLimits map[string]config.ModelLimitConfig `json:"model_limits"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return w.Code, resp.ModelLimits
}

func reloadedLimits(t *testing.T, filePath string) map[string]config.ModelLimitConfig {
	t.Helper()
	cfg, err := config.LoadWithInstance(filePath, t.TempDir())
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	return cfg.Vendors["deveco"].Endpoints["cn"].ModelLimits
}

// The web UI handler merges per-model rows like the loader (config.
// MergeModelLimitRows): a row replaces the one for that model, rows not
// mentioned stay - the built-in ones included, which a wholesale replace
// dropped until the next load - and a zero row clears that model's override
// back to the built-in one. The response, the in-memory table, the persisted
// file and a reload all agree.
func TestHandleEndpointDetail_PutModelLimitsMergesPerModel(t *testing.T) {
	s, tmpDir := newDevecoServer(t)
	filePath := filepath.Join(tmpDir, "ggcode.yaml")
	builtin := map[string]config.ModelLimitConfig{"GLM-5.3": {ContextWindow: 170000, MaxTokens: 32000}}

	_, got := putModelLimits(t, s, `{"model_limits":{"some-model":{"context_window":999999,"max_tokens":4096}}}`)
	want := map[string]config.ModelLimitConfig{
		"GLM-5.3":    builtin["GLM-5.3"],
		"user-model": {ContextWindow: 222222},
		"some-model": {ContextWindow: 999999, MaxTokens: 4096},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response: got %v, want %v", got, want)
	}
	if !reflect.DeepEqual(s.cfg.Vendors["deveco"].Endpoints["cn"].ModelLimits, want) {
		t.Errorf("in-memory table: got %v, want %v", s.cfg.Vendors["deveco"].Endpoints["cn"].ModelLimits, want)
	}
	if !reflect.DeepEqual(reloadedLimits(t, filePath), want) {
		t.Errorf("persisted + reloaded: got %v, want %v", reloadedLimits(t, filePath), want)
	}

	// A zero row clears a user row; a zero row on the built-in model goes
	// back to the built-in row; {} is a no-op.
	want2 := map[string]config.ModelLimitConfig{"GLM-5.3": builtin["GLM-5.3"], "user-model": {ContextWindow: 222222}}
	if _, got = putModelLimits(t, s, `{"model_limits":{"some-model":{"context_window":0,"max_tokens":0}}}`); !reflect.DeepEqual(got, want2) {
		t.Fatalf("zero row must clear the user row: got %v, want %v", got, want2)
	}
	if _, got = putModelLimits(t, s, `{"model_limits":{"GLM-5.3":{"context_window":0,"max_tokens":0}}}`); !reflect.DeepEqual(got, want2) {
		t.Fatalf("zero row on the built-in model must restore it: got %v, want %v", got, want2)
	}
	if !reflect.DeepEqual(reloadedLimits(t, filePath), want2) {
		t.Errorf("after the clears, reload: got %v, want %v", reloadedLimits(t, filePath), want2)
	}
	if _, got = putModelLimits(t, s, `{"model_limits":{}}`); !reflect.DeepEqual(got, want2) {
		t.Fatalf("{} must be a no-op: got %v", got)
	}
}
