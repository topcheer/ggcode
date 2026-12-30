package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func newTestServerWithSave(t *testing.T) (*Server, string) {
	t.Helper()
	cfg := config.DefaultConfig()
	tmpDir := t.TempDir()
	cfg.FilePath = filepath.Join(tmpDir, "ggcode.yaml")
	cfg.Vendors = map[string]config.VendorConfig{
		"testvendor": {
			DisplayName: "Test Vendor",
			Endpoints: map[string]config.EndpointConfig{
				"prod": {Protocol: "openai", BaseURL: "https://api.test.com"},
			},
		},
	}

	cfg.Vendor = "testvendor"
	cfg.Endpoint = "prod"
	if err := cfg.Save(); err != nil {
		t.Fatalf("initial save: %v", err)
	}
	s := NewServer(cfg)
	return s, tmpDir
}

func jsonBody(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestHandleEndpoints_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/testvendor/endpoints", nil)
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleEndpoints(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleEndpoints_Get_VendorNotFound(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/nonexistent/endpoints", nil)
	req.SetPathValue("vendor", "nonexistent")
	w := httptest.NewRecorder()
	s.handleEndpoints(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleEndpoints_Post(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := jsonBody(http.MethodPost, "/api/vendors/testvendor/endpoints",
		`{"name":"staging","protocol":"openai","base_url":"https://staging.test.com"}`)
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleEndpoints(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleEndpoints_Post_BadJSON(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := jsonBody(http.MethodPost, "/api/vendors/testvendor/endpoints", "not json")
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleEndpoints(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func TestHandleEndpoints_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodPatch, "/api/vendors/testvendor/endpoints", nil)
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleEndpoints(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestHandleEndpointDetail_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/testvendor/endpoints/prod", nil)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleEndpointDetail_Get_VendorNotFound(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/nope/endpoints/prod", nil)
	req.SetPathValue("vendor", "nope")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleEndpointDetail_Get_EndpointNotFound(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/testvendor/endpoints/nope", nil)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "nope")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleEndpointDetail_Delete(t *testing.T) {
	s, _ := newTestServerWithSave(t)

	addReq := jsonBody(http.MethodPost, "/api/vendors/testvendor/endpoints",
		`{"name":"staging","protocol":"openai","base_url":"https://staging.test.com"}`)
	addReq.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleEndpoints(w, addReq)
	if w.Code != http.StatusOK {
		t.Fatalf("add: expected 200, got %d", w.Code)
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/vendors/testvendor/endpoints/staging", nil)
	delReq.SetPathValue("vendor", "testvendor")
	delReq.SetPathValue("endpoint", "staging")
	w2 := httptest.NewRecorder()
	s.handleEndpointDetail(w2, delReq)

	if w2.Code != http.StatusOK {
		t.Fatalf("delete: expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestHandleEndpointDetail_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodPatch, "/api/vendors/testvendor/endpoints/prod", nil)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

// The apikey route is PUT-only; a GET must be refused with 405.
func TestHandleAPIKey_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/testvendor/endpoints/prod/apikey", nil)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleAPIKey(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET apikey: status = %d, want 405 (route is PUT-only): %s", w.Code, w.Body.String())
	}
}

func TestHandleAPIKey_Put(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := jsonBody(http.MethodPut, "/api/vendors/testvendor/endpoints/prod/apikey",
		`{"api_key":"sk-test-123"}`)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleAPIKey(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT apikey: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if got := s.cfg.Vendors["testvendor"].Endpoints["prod"].APIKey; got == "" {
		t.Fatal("PUT apikey: endpoint APIKey still empty after a 200 response")
	}
}

func TestHandleGeneral_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/general", nil)
	w := httptest.NewRecorder()
	s.handleGeneral(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
}

func TestHandleGeneral_Put(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := jsonBody(http.MethodPut, "/api/general",
		`{"language":"en","default_mode":"supervised","sidebar_visible":true}`)
	w := httptest.NewRecorder()
	s.handleGeneral(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT general: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if s.cfg.Language != "en" || s.cfg.DefaultMode != "supervised" {
		t.Fatalf("PUT general: language = %q default_mode = %q, want en/supervised", s.cfg.Language, s.cfg.DefaultMode)
	}
}

func TestHandleGeneral_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodPost, "/api/general", nil)
	w := httptest.NewRecorder()
	s.handleGeneral(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestHandleVendorDetail_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/testvendor", nil)
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleVendorDetail(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleVendorDetail_Get_NotFound(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/vendors/nonexistent", nil)
	req.SetPathValue("vendor", "nonexistent")
	w := httptest.NewRecorder()
	s.handleVendorDetail(w, req)

	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", w.Code)
	}
}

func TestHandleVendorDetail_Delete(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	// Save() validates that an active vendor remains, so keep a second vendor
	// for the active selection to fall back to.
	s.cfg.Vendors["othervendor"] = config.VendorConfig{
		Endpoints: map[string]config.EndpointConfig{
			"default": {Protocol: "openai", BaseURL: "https://other.test.com"},
		},
	}
	req := httptest.NewRequest(http.MethodDelete, "/api/vendors/testvendor", nil)
	w := httptest.NewRecorder()
	s.handleVendorDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE vendor: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if _, ok := s.cfg.Vendors["testvendor"]; ok {
		t.Fatal("DELETE vendor: testvendor still present after a 200 response")
	}
	if s.cfg.Vendor == "testvendor" {
		t.Fatal("DELETE vendor: active selection still points at the deleted vendor")
	}
}

func TestHandleVendorDetail_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodPatch, "/api/vendors/testvendor", nil)
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleVendorDetail(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestHandleVendors_Post(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := jsonBody(http.MethodPost, "/api/vendors",
		`{"name":"newvendor","endpoints":{"default":{"protocol":"openai","base_url":"https://new.test.com"}}}`)
	w := httptest.NewRecorder()
	s.handleVendors(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST vendors: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if _, ok := s.cfg.Vendors["newvendor"]; !ok {
		t.Fatal("POST vendors: newvendor not added after a 200 response")
	}
}

func TestHandleVendors_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodPatch, "/api/vendors", nil)
	w := httptest.NewRecorder()
	s.handleVendors(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestServeSPA_Index(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	s.serveSPA(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("SPA /: status = %d content-type = %q, want 200 text/html", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestServeSPA_SubPath(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/some/path", nil)
	w := httptest.NewRecorder()
	s.serveSPA(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("SPA /some/path: status = %d content-type = %q, want 200 text/html (SPA fallback)", w.Code, w.Header().Get("Content-Type"))
	}
}

func TestHandleActiveSelection_Put(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := jsonBody(http.MethodPut, "/api/config/active",
		`{"vendor":"testvendor","endpoint":"prod","model":"glm-test"}`)
	w := httptest.NewRecorder()
	s.handleActiveSelection(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT active selection: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if s.cfg.Vendor != "testvendor" || s.cfg.Endpoint != "prod" || s.cfg.Model != "glm-test" {
		t.Fatalf("active selection = %s/%s/%s, want testvendor/prod/glm-test", s.cfg.Vendor, s.cfg.Endpoint, s.cfg.Model)
	}
}

func TestHandleActiveSelection_MethodNotAllowed(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodPost, "/api/config/active", nil)
	w := httptest.NewRecorder()
	s.handleActiveSelection(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}

func TestHandleMCP_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	s.SetMCPStatusFn(func() map[string]MCPRuntimeStatus { return nil })
	req := httptest.NewRequest(http.MethodGet, "/api/mcp", nil)
	w := httptest.NewRecorder()
	s.handleMCP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleMCPStatus_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	s.SetMCPStatusFn(func() map[string]MCPRuntimeStatus {
		return map[string]MCPRuntimeStatus{"test": {Connected: true}}
	})
	req := httptest.NewRequest(http.MethodGet, "/api/mcp/status", nil)
	w := httptest.NewRecorder()
	s.handleMCPStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestHandleIM_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/im", nil)
	w := httptest.NewRecorder()
	s.handleIM(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET im: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET im: invalid JSON: %v", err)
	}
}

func TestHandleIMStatus_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	s.SetIMStatusFn(func() []IMRuntimeStatus { return nil })
	req := httptest.NewRequest(http.MethodGet, "/api/im/status", nil)
	w := httptest.NewRecorder()
	s.handleIMStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestHandleA2A_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/a2a", nil)
	w := httptest.NewRecorder()
	s.handleA2A(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET a2a: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET a2a: invalid JSON: %v", err)
	}
}

// Discover is GET-only and must answer with a JSON array (never null) even when
// the discovery callback has nothing.
func TestHandleA2ADiscover_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	s.SetA2ADiscoverFn(func() []A2ADiscoveredInstance { return nil })
	req := httptest.NewRequest(http.MethodGet, "/api/a2a/discover", nil)
	w := httptest.NewRecorder()
	s.handleA2ADiscover(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET a2a/discover: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if got := strings.TrimSpace(w.Body.String()); got != "[]" {
		t.Fatalf("GET a2a/discover: body = %s, want []", got)
	}
}

func TestHandleConfig_Get(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	w := httptest.NewRecorder()
	s.handleConfig(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleRestart_Post(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	restarted := make(chan struct{})
	s.SetRestartFn(func() { close(restarted) })
	req := httptest.NewRequest(http.MethodPost, "/api/restart", nil)
	w := httptest.NewRecorder()
	s.handleRestart(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST restart: status = %d, want 200: %s", w.Code, w.Body.String())
	}
	// restartFn fires from a goroutine after a fixed production delay.
	select {
	case <-restarted:
	case <-time.After(5 * time.Second):
		t.Fatal("POST restart: restartFn was never invoked")
	}
}

func TestWriteJSON(t *testing.T) {
	w := httptest.NewRecorder()
	writeJSON(w, map[string]string{"hello": "world"})
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
}

func TestWriteError(t *testing.T) {
	w := httptest.NewRecorder()
	writeError(w, http.StatusBadRequest, "bad request")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", w.Code)
	}
}

func init() {

	_ = os.DevNull
}
