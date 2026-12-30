// endpoint regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_f7_model_limits_test.go ----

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

// ---- from zz_issue5293_94_test.go ----

// #5293: endpoint PUT was a full-struct replace - fields absent from the
// client's JSON (api_key + ~20 others not in the GET projection) were
// zeroed on every save. #5294: vendor PUT decoded api_key as a plain
// string, so an absent field ("" != "__unchanged__") destroyed the
// stored key. Both fixed: vendor PUT uses pointer semantics (nil =
// keep), endpoint PUT merges by key presence.

func TestIssue5294_VendorPUTAbsentAPIKeyKeepsStoredKey(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	// set a real key first; SetVendorAPIKey stores an env-reference form,
	// so capture whatever it persisted via the stored field itself
	if err := s.cfg.SetVendorAPIKey("testvendor", "sk-secret"); err != nil {
		t.Fatal(err)
	}
	stored := s.cfg.Vendors["testvendor"].APIKey
	if stored == "" {
		t.Fatal("SetVendorAPIKey produced empty stored field")
	}

	// PUT with api_key ABSENT (display_name only) - must NOT clear the key
	w := httptest.NewRecorder()
	req := jsonBody(http.MethodPut, "/api/vendors/testvendor", `{"display_name":"Renamed"}`)
	req.SetPathValue("vendor", "testvendor")
	s.handleVendorDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("rename PUT failed: %d %s", w.Code, w.Body.String())
	}
	if got := s.cfg.Vendors["testvendor"].APIKey; got != stored {
		t.Errorf("absent api_key destroyed stored key: got %q", got)
	}
	if s.cfg.Vendors["testvendor"].DisplayName != "Renamed" {
		t.Errorf("display_name not applied: %q", s.cfg.Vendors["testvendor"].DisplayName)
	}
}

func TestIssue5294_VendorPUTExplicitEmptyClearsKey(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	if err := s.cfg.SetVendorAPIKey("testvendor", "sk-secret"); err != nil {
		t.Fatal(err)
	}
	req := jsonBody(http.MethodPut, "/api/vendors/testvendor", `{"api_key":""}`)
	req.SetPathValue("vendor", "testvendor")
	w := httptest.NewRecorder()
	s.handleVendorDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("explicit clear failed: %d %s", w.Code, w.Body.String())
	}
	if got := s.cfg.Vendors["testvendor"].APIKey; got != "" {
		t.Errorf("explicit empty string should clear key, got %q", got)
	}
}

func TestIssue5293_EndpointPUTPreservesUnprojectedFields(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	// seed the stored endpoint with fields a partial GET projection may omit
	s.mu.Lock()
	ep := s.cfg.Vendors["testvendor"].Endpoints["prod"]
	ep.APIKey = "sk-endpoint-secret"
	ep.MaxTokens = 8192
	ep.Models = []string{"gpt-x", "gpt-y"}
	ep.DefaultModel = "gpt-x"
	s.cfg.Vendors["testvendor"].Endpoints["prod"] = ep
	s.mu.Unlock()

	// client saves only base_url (partial projection)
	req := jsonBody(http.MethodPut, "/api/vendors/testvendor/endpoints/prod", `{"base_url":"https://new.test.com"}`)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("endpoint PUT failed: %d %s", w.Code, w.Body.String())
	}

	got := s.cfg.Vendors["testvendor"].Endpoints["prod"]
	if got.BaseURL != "https://new.test.com" {
		t.Errorf("base_url not updated: %q", got.BaseURL)
	}
	if got.APIKey != "sk-endpoint-secret" {
		t.Errorf("unprojected api_key destroyed: %q", got.APIKey)
	}
	if got.MaxTokens != 8192 {
		t.Errorf("unprojected max_tokens destroyed: %d", got.MaxTokens)
	}
	if len(got.Models) != 2 || got.DefaultModel != "gpt-x" {
		t.Errorf("unprojected models/default_model destroyed: %v %q", got.Models, got.DefaultModel)
	}
}

func TestIssue5293_EndpointPUTExplicitClearStillWorks(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	s.mu.Lock()
	ep := s.cfg.Vendors["testvendor"].Endpoints["prod"]
	ep.APIKey = "sk-endpoint-secret"
	s.cfg.Vendors["testvendor"].Endpoints["prod"] = ep
	s.mu.Unlock()

	// explicit api_key:"" must clear (client intends removal)
	req := jsonBody(http.MethodPut, "/api/vendors/testvendor/endpoints/prod", `{"api_key":""}`)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "prod")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("explicit clear failed: %d %s", w.Code, w.Body.String())
	}
	if got := s.cfg.Vendors["testvendor"].Endpoints["prod"].APIKey; got != "" {
		t.Errorf("explicit empty should clear endpoint api_key, got %q", got)
	}
}

func TestIssue5293_EndpointPUTNewEndpointPartialBody(t *testing.T) {
	s, _ := newTestServerWithSave(t)
	// creating a new endpoint with a partial body must not require all fields
	req := jsonBody(http.MethodPut, "/api/vendors/testvendor/endpoints/newep", `{"protocol":"openai","base_url":"https://n.test.com"}`)
	req.SetPathValue("vendor", "testvendor")
	req.SetPathValue("endpoint", "newep")
	w := httptest.NewRecorder()
	s.handleEndpointDetail(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("new endpoint PUT failed: %d %s", w.Code, w.Body.String())
	}
	got := s.cfg.Vendors["testvendor"].Endpoints["newep"]
	if got.Protocol != "openai" || got.BaseURL != "https://n.test.com" {
		t.Errorf("new endpoint fields wrong: %+v", got)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
}

// ---- from zz_issue5714_test.go ----

// #5714 增量收口(禁用总闸期间的地基修复):用户裁定两项缺陷——
// (1) /model 面板罗列全部 vendor×endpoint 模型(与 TUI 选型面语义不符);
// (2) 多数面板 DataURL 无真实数据源(形状无 adapter,渲染占位空态)。
// 本文件钉:/model 活动端点语义、adapter 消费的端点形状、注册表全量覆盖。

func issue5714TestConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := &config.Config{
		Vendors: map[string]config.VendorConfig{
			"alpha": {DisplayName: "Alpha", Endpoints: map[string]config.EndpointConfig{
				"e1": {DisplayName: "E1", Protocol: "openai", BaseURL: "https://a.example.com", Models: []string{"m1", "m2"}, DefaultModel: "m1"},
			}},
			"beta": {DisplayName: "Beta", Endpoints: map[string]config.EndpointConfig{
				"e2": {DisplayName: "E2", Protocol: "openai", BaseURL: "https://b.example.com", Models: []string{"m3"}, DefaultModel: "m3"},
			}},
		},
	}
	if err := cfg.SetActiveSelection("alpha", "e1", "m2"); err != nil {
		t.Fatalf("SetActiveSelection: %v", err)
	}
	return cfg
}

// TestIssue5714PanelModelActiveEndpointOnly /model 面板必须与 TUI
// openModelPanel 同语义:仅列 active vendor/endpoint 的模型,当前值置顶;
// 其它 vendor/endpoint 的模型(m3)不得出现(用户裁定缺陷的反向钉)。
func TestIssue5714PanelModelActiveEndpointOnly(t *testing.T) {
	s := &Server{cfg: issue5714TestConfig(t)}
	rec := httptest.NewRecorder()
	s.handlePanelData(rec, httptest.NewRequest(http.MethodGet, "/api/panel/model", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var m map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode: %v (body: %s)", err, rec.Body.String())
	}
	if grouped, _ := m["grouped"].(bool); grouped {
		t.Errorf("grouped = true, want false (活动端点平铺语义)")
	}
	opts, _ := m["options"].([]any)
	if len(opts) != 2 {
		t.Fatalf("options = %d, want 2 (仅 active endpoint 的 m2+m1), body: %s", len(opts), rec.Body.String())
	}
	first, _ := opts[0].(map[string]any)
	if first["label"] != "m2" || first["current"] != true {
		t.Errorf("options[0] = %v, want 当前模型 m2 置顶且 current=true", first)
	}
	for _, o := range opts {
		om, _ := o.(map[string]any)
		if om["label"] == "m3" {
			t.Errorf("非活动端点模型 m3 出现在 /model 面板(用户裁定缺陷): %v", om)
		}
		if _, has := om["badge"]; has {
			t.Errorf("选项不应再携带 vendor/endpoint badge(平铺语义): %v", om)
		}
	}
	if m["current"] != "m2" {
		t.Errorf("current = %v, want m2", m["current"])
	}
	ctx, _ := m["context"].(map[string]any)
	if ctx["vendor"] != "Alpha" || ctx["endpoint"] != "E1" {
		t.Errorf("context = %v, want vendor=Alpha endpoint=E1 (TUI 面板上下文,显示名)", ctx)
	}
	sub, _ := m["submit"].(map[string]any)
	if sub["command"] != "/model" || sub["argFrom"] != "label" {
		t.Errorf("submit = %v, want /model + argFrom=label", sub)
	}
}

// TestIssue5714PanelModelNoActiveEndpointExplicitEmpty 无可用 active 端点时
// 返回显式 error 空态,不再回退到全 vendor 列表(伪造数据)。
func TestIssue5714PanelModelNoActiveEndpointExplicitEmpty(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	rec := httptest.NewRecorder()
	s.handlePanelData(rec, httptest.NewRequest(http.MethodGet, "/api/panel/model", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("decode: %v", err)
	}
	opts, _ := m["options"].([]any)
	if len(opts) != 0 {
		t.Errorf("options = %d, want 0 (无 active 端点不得伪造列表)", len(opts))
	}
	if errStr, _ := m["error"].(string); errStr == "" {
		t.Errorf("缺显式 error 字段: %v", m)
	}
}

// TestIssue5714SelectEndpointShapes 钉 adaptSelect 消费的三个异形端点形状
// (前端契约源:web/src/panels/adapters.ts adaptSelect)。
func TestIssue5714SelectEndpointShapes(t *testing.T) {
	s := &Server{cfg: issue5714TestConfig(t)}
	s.chatControlsFn = func() map[string]string {
		return map[string]string{"mode": "supervised", "reasoning_effort": "high", "model": "m2"}
	}

	t.Run("vendors_top_level_array", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.handleVendors(rec, httptest.NewRequest(http.MethodGet, "/api/vendors", nil))
		var arr []map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &arr); err != nil {
			t.Fatalf("/api/vendors 必须是顶层数组: %v (body=%s)", err, rec.Body.String())
		}
		if len(arr) == 0 {
			t.Fatalf("vendors 空(测试配置含 alpha/beta)")
		}
		for _, v := range arr {
			for _, key := range []string{"id", "display_name", "has_api_key", "endpoint_ids"} {
				if _, ok := v[key]; !ok {
					t.Errorf("vendors 条目缺 %q 键: %v", key, v)
				}
			}
		}
	})

	t.Run("impersonate_current_and_presets", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.handleImpersonate(rec, httptest.NewRequest(http.MethodGet, "/api/impersonate", nil))
		var m map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("/api/impersonate 必须是对象: %v (body=%s)", err, rec.Body.String())
		}
		cur, ok := m["current"].(map[string]any)
		if !ok {
			t.Fatalf("缺 current 对象: %v", m)
		}
		if _, ok := cur["preset"]; !ok {
			t.Errorf("current 缺 preset 键: %v", cur)
		}
		presets, _ := m["presets"].([]any)
		if len(presets) == 0 {
			t.Errorf("presets 空(DefaultImpersonationPresets 应非空)")
		}
		for _, p := range presets {
			pm, _ := p.(map[string]any)
			if _, ok := pm["id"]; !ok {
				t.Errorf("preset 缺 id 键: %v", pm)
			}
		}
	})

	t.Run("chat_controls_flat_map", func(t *testing.T) {
		rec := httptest.NewRecorder()
		s.handleChatControls(rec, httptest.NewRequest(http.MethodGet, "/api/chat/controls", nil))
		var m map[string]interface{}
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatalf("/api/chat/controls 必须是平面 map: %v (body=%s)", err, rec.Body.String())
		}
		if m["mode"] != "supervised" {
			t.Errorf("mode = %v, want supervised", m["mode"])
		}
		if m["reasoning_effort"] != "high" {
			t.Errorf("reasoning_effort = %v, want high", m["reasoning_effort"])
		}
	})
}

// TestIssue5714PanelRegistryAdapterCoverage 注册表全量数据源覆盖钉:
// 每个注册表 DataURL 要么是后端原生 /api/panel/*(server_panels_data/
// 注入面),要么被前端归一层(adapters.ts + FormPanel.tsx)按字面引用。
// 新增注册表条目而漏接 adapter/端点会在此失败,不再静默渲染占位空态。
func TestIssue5714PanelRegistryAdapterCoverage(t *testing.T) {
	srcB, err := os.ReadFile("../../web/src/panels/adapters.ts")
	if err != nil {
		t.Fatalf("read adapters.ts: %v", err)
	}
	formB, err := os.ReadFile("../../web/src/panels/FormPanel.tsx")
	if err != nil {
		t.Fatalf("read FormPanel.tsx: %v", err)
	}
	src := string(srcB) + string(formB)
	for cmd, spec := range panelRegistry {
		u := spec.DataURL
		if u == "" {
			t.Errorf("注册表 %q 缺 DataURL", cmd)
			continue
		}
		if strings.HasPrefix(u, "/api/panel/") {
			continue // 后端原生数据面(handlePanelData/注入闭包)
		}
		if strings.Contains(src, `"`+u+`"`) {
			continue
		}
		// IM 适配器系列经 FormPanel startsWith("/api/im/adapters/") 前缀消费
		if strings.HasPrefix(u, "/api/im/adapters/") && strings.Contains(src, `"/api/im/adapters/"`) {
			continue
		}
		t.Errorf("注册表 %q 的 DataURL %s 未被前端归一层引用(占位面板回归)", cmd, u)
	}
	// /im 总览必须是 list-detail(map 形状端点,form 面板无法渲染)
	if im, ok := panelRegistry["im"]; ok && im.Kind != "list-detail" {
		t.Errorf("im 注册条目 kind = %q, want list-detail(总览端点是 map 形状)", im.Kind)
	}
}

// ---- from zz_tunnel_status_test.go ----

// 钉测契约(侧栏双隧道入口):GET /api/tunnel/status
// ① nil fn(独立 webui 模式)回落默认形态(share/et 双键,active=false)
// ② fn 注入后透传活快照(share QR/connected + et URL)
func TestTunnelStatusEndpoint(t *testing.T) {
	// ① nil fn 回落
	s := NewServer(config.DefaultConfig())
	s.SetSessionStore(nil, t.TempDir())
	rec := httptest.NewRecorder()
	s.handleTunnelStatus(rec, httptest.NewRequest("GET", "/api/tunnel/status", nil))
	if rec.Code != 200 {
		t.Fatalf("nil-fn status = %d", rec.Code)
	}
	var d map[string]map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatalf("body not JSON: %s", rec.Body.String())
	}
	if d["share"] == nil || d["et"] == nil {
		t.Fatalf("missing share/et keys: %v", d)
	}
	if d["share"]["active"] != false || d["et"]["active"] != false {
		t.Fatalf("default shape should be inactive: %v", d)
	}

	// ② fn 注入透传
	s2 := NewServer(config.DefaultConfig())
	s2.SetTunnelStatusFn(func() map[string]any {
		return map[string]any{
			"share": map[string]any{"active": true, "connected": true, "qrcode_png_b64": "AAAA"},
			"et":    map[string]any{"active": true, "url": "https://x.t.etun.uk#token=abc"},
		}
	})
	rec2 := httptest.NewRecorder()
	s2.handleTunnelStatus(rec2, httptest.NewRequest("GET", "/api/tunnel/status", nil))
	var d2 map[string]map[string]interface{}
	if err := json.Unmarshal(rec2.Body.Bytes(), &d2); err != nil {
		t.Fatalf("fn body not JSON: %s", rec2.Body.String())
	}
	if d2["share"]["connected"] != true || d2["et"]["active"] != true {
		t.Fatalf("fn passthrough broken: %v", d2)
	}

	// ③ method guard
	rec3 := httptest.NewRecorder()
	s.handleTunnelStatus(rec3, httptest.NewRequest("POST", "/api/tunnel/status", nil))
	if rec3.Code != 405 {
		t.Fatalf("POST should 405, got %d", rec3.Code)
	}
}
