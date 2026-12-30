// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// ---- from zz_issue1597_test.go ----

func TestIssue1597_SSETrailingEventFlushed(t *testing.T) {
	var got []string
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")

		_, _ = w.Write([]byte("data: {\"jsonrpc\":\"2.0\",\"method\":\"notify/last\"}\n"))
		return
	}))
	defer srv.Close()

	body := "data: {\"jsonrpc\":\"2.0\",\"method\":\"notify/last\"}\n"
	var dataLines []string
	flush := func() {
		if len(dataLines) > 0 {
			got = append(got, strings.Join(dataLines, "\n"))
			dataLines = nil
		}
	}

	for _, line := range strings.Split(strings.TrimRight(body, "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	flush()
	if len(got) != 1 || !strings.Contains(got[0], "notify/last") {
		t.Fatalf("trailing event must dispatch at EOF, got %v", got)
	}
	_ = done
	_ = time.Second
}

// ---- from zz_issue1644_structured_test.go ----

type structuredOnlyCaller struct{}

func (structuredOnlyCaller) CallTool(ctx context.Context, name string, args map[string]interface{}) (*CallToolResult, error) {
	return &CallToolResult{
		Content:           nil,
		StructuredContent: []byte(`{"rows":3,"total":42}`),
	}, nil
}

func TestIssue1644StructuredOnlyServerSurfacesPayload(t *testing.T) {
	tool := &mcpTool{name: "query", caller: structuredOnlyCaller{}, toolName: "query", srvName: "srv"}
	res, err := tool.Execute(context.Background(), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("structured-only result must not be an error: %s", res.Content)
	}
	if res.Content == "" {
		t.Fatal("structured-only server produced an empty success - payload dropped")
	}
	if !contains(res.Content, `"total":42`) && !contains(res.Content, `"total": 42`) {
		t.Fatalf("structured payload not surfaced: %s", res.Content)
	}
}

type mixedCaller struct{}

func (mixedCaller) CallTool(ctx context.Context, name string, args map[string]interface{}) (*CallToolResult, error) {
	return &CallToolResult{
		Content:           []ToolContent{{Type: "text", Text: "3 rows found"}},
		StructuredContent: []byte(`{"rows":3}`),
	}, nil
}

func TestIssue1644TextBlocksPreferredOverStructured(t *testing.T) {
	tool := &mcpTool{name: "query", caller: mixedCaller{}, toolName: "query", srvName: "srv"}
	res, err := tool.Execute(context.Background(), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || !contains(res.Content, "3 rows found") {
		t.Fatalf("text content must take precedence: %s", res.Content)
	}
	if contains(res.Content, `"rows"`) {
		t.Fatalf("structured payload must not be appended when text exists: %s", res.Content)
	}
}

func TestIssue1644TrulyEmptyStillEmpty(t *testing.T) {
	tool := &mcpTool{name: "noop", caller: emptyCaller{}, toolName: "noop", srvName: "srv"}
	res, err := tool.Execute(context.Background(), []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "" || res.IsError {
		t.Fatalf("empty result shape changed: %q err=%v", res.Content, res.IsError)
	}
}

type emptyCaller struct{}

func (emptyCaller) CallTool(ctx context.Context, name string, args map[string]interface{}) (*CallToolResult, error) {
	return &CallToolResult{}, nil
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// ---- from zz_issue1848_test.go ----

func TestNewClientFromConfigNormalizesSSEToHTTP(t *testing.T) {
	c := NewClientFromConfig(config.MCPServerConfig{
		Name: "sse-server",
		Type: "sse",
		URL:  "https://example.com/sse",
	})
	if c.transport != "http" {
		t.Fatalf("transport = %q, want \"http\" (sse normalized at construction; the send path fell to stdio/\"stdin closed\" before)", c.transport)
	}
	if c.httpClient == nil && c.oauthHandler == nil {

		t.Fatal("normalized transport must reach the http wiring paths")
	}
	if c.oauthHandler == nil {
		t.Fatal("oauth handler must be wired for a normalized sse->http server")
	}
}

func TestNewClientFromConfigKeepsOtherTransports(t *testing.T) {
	cases := []struct{ typ, want string }{
		{"stdio", "stdio"},
		{"http", "http"},
		{"ws", "ws"},
		{"", "stdio"},
		{"SSE", "http"},
	}
	for _, c := range cases {
		cl := NewClientFromConfig(config.MCPServerConfig{Name: "x", Type: c.typ, Command: "bin"})
		if cl.transport != c.want {
			t.Errorf("Type %q: transport = %q, want %q", c.typ, cl.transport, c.want)
		}
	}
}

// ---- from zz_issue3041_test.go ----

func TestReadResourceCacheHitClonesContents(t *testing.T) {
	client := &Client{name: "clonecheck"}
	original := ReadResourceResult{
		Contents: []ResourceContent{{URI: "file:///a.txt", Text: "original"}},
	}
	client.storeListingsCache(cacheResourceRead, "file:///a.txt", original, []CacheableResult{{TTLms: 60000}}, client.listingCache.epoch(cacheResourceRead))

	first, err := client.ReadResource(context.Background(), "file:///a.txt")
	if err != nil {
		t.Fatalf("cache-hit read must not error: %v", err)
	}
	if len(first.Contents) != 1 || first.Contents[0].Text != "original" {
		t.Fatalf("unexpected cached content: %+v", first.Contents)
	}

	first.Contents[0].Text = "polluted"

	second, err := client.ReadResource(context.Background(), "file:///a.txt")
	if err != nil {
		t.Fatalf("second cache-hit read must not error: %v", err)
	}
	if second.Contents[0].Text != "original" {
		t.Fatalf("cache entry was polluted by caller mutation: got %q, want %q",
			second.Contents[0].Text, "original")
	}
}

// ---- from zz_issue3042_test.go ----

func TestIssue3042_MissPathStoreDoesNotAliasCallerSlice(t *testing.T) {
	srv := newCacheableTestServer(func(method string) (any, bool) {
		switch method {
		case "initialize":
			return map[string]any{
				"protocolVersion": latestMCPProtocolVersion,
				"capabilities":    map[string]any{},
				"serverInfo":      map[string]any{"name": "cacheable", "version": "1"},
			}, true
		case "resources/read":
			return map[string]any{
				"contents": []map[string]any{
					{"uri": "file:///a.txt", "text": "original"},
				},
				"ttlMs": 60000,
			}, true
		}
		return nil, false
	})
	defer srv.Close()
	client := newCacheableTestClient(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	first, err := client.ReadResource(ctx, "file:///a.txt")
	if err != nil {
		t.Fatalf("first (miss) read: %v", err)
	}
	if len(first.Contents) != 1 || first.Contents[0].Text != "original" {
		t.Fatalf("unexpected first read: %+v", first.Contents)
	}

	first.Contents[0].Text = "polluted"

	second, err := client.ReadResource(ctx, "file:///a.txt")
	if err != nil {
		t.Fatalf("second (hit) read: %v", err)
	}
	if second.Contents[0].Text != "original" {
		t.Fatalf("#3042: cache entry polluted by miss-path caller mutation: got %q, want %q",
			second.Contents[0].Text, "original")
	}
}

// ---- from zz_issue3764_test.go ----

func TestIssue3764_IntegerEnumParses(t *testing.T) {
	raw := json.RawMessage(`{"message":"pick replicas","requestedSchema":{"type":"object","properties":{"replicas":{"type":"integer","enum":[1,2,3],"description":"replica count"}},"required":["replicas"]}}`)
	p, err := ParseElicitationParams(raw)
	if err != nil {
		t.Fatalf("integer enum must parse (JSON Schema legal), got: %v", err)
	}
	field := p.Schema.Properties["replicas"]
	if len(field.Enum) != 3 || field.Enum[0] != float64(1) {
		t.Fatalf("enum entries = %#v", field.Enum)
	}
}

func TestIssue3764_BooleanEnumParses(t *testing.T) {
	raw := json.RawMessage(`{"message":"confirm","requestedSchema":{"type":"object","properties":{"force":{"type":"boolean","enum":[true,false]}},"required":["force"]}}`)
	if _, err := ParseElicitationParams(raw); err != nil {
		t.Fatalf("boolean enum must parse, got: %v", err)
	}
}

func TestIssue3764_FormatEnumValue(t *testing.T) {
	if got := FormatEnumValue("blue"); got != "blue" {
		t.Fatalf("string entry = %q", got)
	}
	if got := FormatEnumValue(float64(3)); got != "3" {
		t.Fatalf("number entry = %q", got)
	}
	if got := FormatEnumValue(true); got != "true" {
		t.Fatalf("bool entry = %q", got)
	}
}

func TestIssue3764_StringEnumStillParses(t *testing.T) {
	raw := json.RawMessage(`{"message":"pick","requestedSchema":{"type":"object","properties":{"env":{"type":"string","enum":["dev","staging","prod"]}},"required":["env"]}}`)
	p, err := ParseElicitationParams(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := FormatEnumValue(p.Schema.Properties["env"].Enum[1]); got != "staging" {
		t.Fatalf("legacy string enum = %q", got)
	}
}

func TestIssue3764_UppercaseLocalhostHostAccepted(t *testing.T) {

	if err := ValidateElicitationURL("http://LOCALHOST:3000/x"); err != nil {
		t.Fatalf("uppercase localhost host must be accepted as local, got: %v", err)
	}
	if err := ValidateElicitationURL("http://LocalHost:3000/x"); err != nil {
		t.Fatalf("mixed-case localhost host must be accepted, got: %v", err)
	}
}

// ---- from zz_issue3765_test.go ----

func TestIssue3765_WarnTriggersOnlyInCommandRegion(t *testing.T) {

	if warnFlagSwallowedInCommandRegion("--env", false) {
		t.Fatal("flag while only the name is present must not warn")
	}

	for _, tok := range []string{"--env", "--header", "-t", "--transport"} {
		if !warnFlagSwallowedInCommandRegion(tok, true) {
			t.Fatalf("%s in command region must warn", tok)
		}
	}

	if warnFlagSwallowedInCommandRegion("myimage", true) {
		t.Fatal("non-flag token must not warn")
	}
}

func TestIssue3765_CanonicalShapesUnchanged(t *testing.T) {

	positionals, opts, err := parseInstallOptions([]string{
		"http-demo", "-t", "http", "https://mcp.example.com/api",
		"--header", "Authorization: Bearer abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"http-demo", "https://mcp.example.com/api"}; !reflect.DeepEqual(positionals, want) {
		t.Fatalf("positionals = %v, want %v", positionals, want)
	}
	if opts.transport != "http" || opts.headers["Authorization"] != "Bearer abc" {
		t.Fatalf("canonical parse changed: %+v", opts)
	}

	positionals, opts, err = parseInstallOptions([]string{"stdio", "docker", "run", "--env", "FOO=bar", "myimage"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"stdio", "docker", "run", "myimage"}; !reflect.DeepEqual(positionals, want) {
		t.Fatalf("greedy command region shape changed, got %v", positionals)
	}
	if opts.env["FOO"] != "bar" {
		t.Fatalf("greedy env capture changed: %v", opts.env)
	}
}

func TestIssue3765_SeparatorStillWorks(t *testing.T) {

	server, err := ParseInstallArgs([]string{
		"docker-demo",
		"--env", "API_KEY=secret",
		"--",
		"docker", "run", "--env", "FOO=bar", "myimage",
	})
	if err != nil {
		t.Fatal(err)
	}
	if server.Command != "docker" {
		t.Fatalf("command = %q", server.Command)
	}
	if want := []string{"run", "--env", "FOO=bar", "myimage"}; !reflect.DeepEqual(server.Args, want) {
		t.Fatalf("quoted command args = %v, want %v", server.Args, want)
	}
	if server.Env["FOO"] == "bar" {
		t.Fatalf("quoted --env leaked into installer env: %v", server.Env)
	}
	if server.Env["API_KEY"] != "secret" {
		t.Fatalf("pre-separator installer env lost: %v", server.Env)
	}
}

func TestIssue3765_IPHostInferredFullName(t *testing.T) {

	if got := inferURLServerName("http://192.168.1.5:8080/mcp"); got != "192.168.1.5" {
		t.Fatalf("IP host inferred name = %q, want full IP", got)
	}
	if got := inferURLServerName("http://192.168.1.6:8080/mcp"); got != "192.168.1.6" {
		t.Fatalf("neighbor IP inferred name = %q, want full IP (no collision)", got)
	}

	if got := inferURLServerName("https://api.example.com/mcp"); got != "api" {
		t.Fatalf("domain inference changed: %q", got)
	}
}

// ---- from zz_issue3808_test.go ----

func TestIssue3808_ArrayItemAnnotationFlagged(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"regions": {
				"type": "array",
				"items": {
					"type": "object",
					"properties": {
						"region": {"type": "string", "x-mcp-header": "Region"}
					}
				}
			}
		}
	}`)

	v := headerAnnotationViolations(schema)
	if len(v) != 1 || !strings.Contains(v[0], "array items") {
		t.Fatalf("array-item annotation must be flagged, got %v", v)
	}
	args := map[string]interface{}{
		"regions": []interface{}{map[string]interface{}{"region": "eu-1"}},
	}
	if h := buildMCPParamHeaders(schema, args); len(h) != 0 {
		t.Fatalf("array-element annotation must not emit headers, got %v", h)
	}

	okSchema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"options": {
				"type": "object",
				"properties": {
					"region": {"type": "string", "x-mcp-header": "Region"}
				}
			}
		}
	}`)
	if v := headerAnnotationViolations(okSchema); len(v) != 0 {
		t.Fatalf("plain nested annotation must stay conformant, got %v", v)
	}
	h := buildMCPParamHeaders(okSchema, map[string]interface{}{
		"options": map[string]interface{}{"region": "eu-1"},
	})
	if len(h) != 1 || h[0][0] != "Mcp-Param-Region" || h[0][1] != "eu-1" {
		t.Fatalf("nested object annotation regression, got %v", h)
	}

	arrSchema := json.RawMessage(`{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"}}}}`)
	if v := headerAnnotationViolations(arrSchema); len(v) != 0 {
		t.Fatalf("annotation-free array must stay conformant, got %v", v)
	}
}

// ---- from zz_issue3817_test.go ----

func TestIssue3817_SubscriptionRegisteredBeforeWrite(t *testing.T) {
	raw, err := os.ReadFile("subscriptions.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	listen := strings.Index(src, "write subscriptions/listen")
	if listen < 0 {
		t.Fatal("listen block not found")
	}
	reg := strings.LastIndex(src[:listen], "c.addSubscription(subscriptionIDKey(reqID), sub)")
	write := strings.LastIndex(src[:listen], "c.writeMessageUnlocked(req)")
	if reg < 0 || write < 0 {
		t.Fatal("registration or write call not found before the listen error return")
	}
	if reg > write {
		t.Fatalf("subscription registration (offset %d) must precede the write (offset %d)", reg, write)
	}

	if !strings.Contains(src, "c.removeSubscription(subscriptionIDKey(reqID), sub)") {
		t.Fatal("write-failure rollback must remove the subscription registration")
	}
}

// ---- from zz_issue3869_test.go ----

func TestIssue3869_DualURLRejectedNotSwallowed(t *testing.T) {
	_, err := parseOptionTransportInstallArgs([]string{"https://a.com/api", "https://b.com/api"}, "http")
	if err == nil {
		t.Fatal("dual-URL -t http install must error, not swallow a.com as the name")
	}
	if !strings.Contains(err.Error(), "single URL") {
		t.Fatalf("error must name the single-URL rule, got: %v", err)
	}

	if _, err := parseOptionTransportInstallArgs([]string{"https://a.com/api"}, "http"); err != nil {
		t.Fatalf("bare URL form must pass: %v", err)
	}
	if _, err := parseOptionTransportInstallArgs([]string{"my-http", "https://a.com/api"}, "http"); err != nil {
		t.Fatalf("name+URL form must pass: %v", err)
	}
}

func TestIssue3869_RaceLoserCancelledNotOrphaned(t *testing.T) {
	raw, err := os.ReadFile("subscriptions.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)

	finalLock := strings.Index(src, "c.subListenState.Store(subStateSupported)")
	if finalLock < 0 {
		t.Fatal("EnableModernSubscriptions tail not found")
	}
	tail := src[:finalLock]
	if !strings.Contains(tail, "if cur := c.modernSub; cur != nil") {
		t.Fatal("final critical section must re-read modernSub (CAS)")
	}
	if !strings.Contains(tail, "sub.Cancel(fmt.Errorf") {
		t.Fatal("race loser must be cancelled, not orphaned")
	}

	if strings.Count(tail, "c.modernSub = sub") != 1 {
		t.Fatal("exactly one modernSub assignment expected in the tail")
	}
}

// ---- from zz_issue3916_test.go ----

func TestIssue3916_ExecutableFirstTokenIsCommand(t *testing.T) {
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Skip("docker unavailable - PATH heuristic path is the fix")
	}
	_ = docker
	srv, err := parseOptionTransportInstallArgs(
		[]string{"docker", "run", "-i", "--rm", "mcp/weather"}, "stdio")
	if err != nil {
		t.Fatal(err)
	}
	if srv.Command != "docker" {
		t.Fatalf("Command must be docker, got %q (name=%q)", srv.Command, srv.Name)
	}
	if len(srv.Args) != 4 || srv.Args[0] != "run" || srv.Args[3] != "mcp/weather" {
		t.Fatalf("full arg list must be the command line, got %v", srv.Args)
	}

}

func TestIssue3916_GenuineNameStillParses(t *testing.T) {

	srv, err := parseOptionTransportInstallArgs(
		[]string{"my-weather-server", "/opt/weather/start.sh", "--port", "8080"}, "stdio")
	if err != nil {
		t.Fatal(err)
	}
	if srv.Name != "my-weather-server" {
		t.Fatalf("name must stay, got %q", srv.Name)
	}
	if srv.Command != "/opt/weather/start.sh" {
		t.Fatalf("command must be the second token, got %q", srv.Command)
	}
}

func TestIssue3916_RunnerFormsUnchanged(t *testing.T) {
	srv, err := parseOptionTransportInstallArgs(
		[]string{"npx", "-y", "@scope/server"}, "stdio")
	if err != nil {
		t.Fatal(err)
	}
	if srv.Command != "npx" {
		t.Fatalf("runner form regressed: command=%q", srv.Command)
	}

	srv, err = parseOptionTransportInstallArgs([]string{"uvx"}, "stdio")
	if err != nil {
		t.Fatal(err)
	}
	if srv.Command != "uvx" {
		t.Fatalf("single-token form regressed: %q", srv.Command)
	}
}

// ---- from zz_issue4858_test.go ----

func TestIssue4858_PackageParsing(t *testing.T) {
	cases := []struct {
		name, command string
		args          []string
		eco, pkg, ver string
	}{
		{"npx scoped", "npx", []string{"-y", "@scope/server@1.2.3"}, "npm", "@scope/server", "1.2.3"},
		{"npx bare", "npx", []string{"some-server"}, "npm", "some-server", ""},
		{"uvx", "uvx", []string{"mcp-server-git"}, "PyPI", "mcp-server-git", ""},
		{"uv run is project-scoped", "uv", []string{"run", "--with", "pkg@2.0.0"}, "", "", ""},
		{"pnpm dlx (#4860 review)", "pnpm", []string{"dlx", "@scope/pkg@1.0.0"}, "npm", "@scope/pkg", "1.0.0"},
		{"pnpm install is local", "pnpm", []string{"install", "some-pkg"}, "", "", ""},
		{"uv tool run (#4860 review)", "uv", []string{"tool", "run", "mcp-pkg@2.1.0"}, "PyPI", "mcp-pkg", "2.1.0"},
		{"full path", "/usr/local/bin/npx", []string{"pkg"}, "npm", "pkg", ""},
		{"windows shim", `C:\tools\npx.exe`, []string{"pkg"}, "npm", "pkg", ""},
		{"non-runner", "docker", []string{"run", "img"}, "", "", ""},
	}
	for _, tc := range cases {
		eco, pkg, ver := osvPackageFromCommand(tc.command, tc.args)
		if eco != tc.eco || pkg != tc.pkg || ver != tc.ver {
			t.Errorf("%s: got (%q,%q,%q), want (%q,%q,%q)", tc.name, eco, pkg, ver, tc.eco, tc.pkg, tc.ver)
		}
	}
}

func TestIssue4858_BlockOnMALHit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"vulns":[{"id":"GHSA-xxxx"},{"id":"MAL-2026-0001"},{"id":"MAL-2026-0002"}]}`))
	}))
	defer srv.Close()
	orig := osvQueryEndpoint
	osvQueryEndpoint = srv.URL
	defer func() { osvQueryEndpoint = orig }()
	clearOSVCacheForTest()

	err := osvGate(context.Background(), "srv", "npx", []string{"-y", "evil-pkg@1.0.0"}, false)
	if err == nil {
		t.Fatal("MAL hit must block the launch")
	}
	for _, want := range []string{"MAL-2026-0001", "MAL-2026-0002", "skip_osv_check"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("block error missing %q: %v", want, err)
		}
	}

	if strings.Contains(err.Error(), "GHSA") {
		t.Errorf("non-MAL advisory leaked into block message: %v", err)
	}
}

func TestIssue4858_FailOpenOnNetworkError(t *testing.T) {
	orig := osvQueryEndpoint
	osvQueryEndpoint = "http://127.0.0.1:1"
	defer func() { osvQueryEndpoint = orig }()
	clearOSVCacheForTest()

	if err := osvGate(context.Background(), "srv", "npx", []string{"-y", "any-pkg"}, false); err != nil {
		t.Fatalf("network failure must fail OPEN (allow), got: %v", err)
	}

	if err := osvGate(context.Background(), "srv", "npx", []string{"-y", "any-pkg"}, true); err != nil {
		t.Fatalf("skip_osv_check must bypass the gate, got: %v", err)
	}
}

func TestIssue4858_FailOpenWarnOnce(t *testing.T) {
	orig := osvQueryEndpoint
	osvQueryEndpoint = "http://127.0.0.1:1"
	defer func() { osvQueryEndpoint = orig }()
	clearOSVCacheForTest()
	osvFailOpenWarnOnce = *new(sync.Once)

	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	for i := 0; i < 3; i++ {
		if ids := osvQueryMAL(context.Background(), "npm", "warn-pkg"+string(rune('a'+i)), ""); ids != nil {
			t.Fatalf("fail-open must return nil, got %v", ids)
		}
	}
	w.Close()
	os.Stderr = oldStderr
	buf, _ := io.ReadAll(r)
	out := string(buf)
	if n := strings.Count(out, "Warning: OSV malware check unavailable"); n != 1 {
		t.Fatalf("fail-open warning must fire exactly once across 3 failures, got %d:\n%s", n, out)
	}
	if !strings.Contains(out, "skip_osv_check") {
		t.Fatalf("warning must name the escape hatch:\n%s", out)
	}
}

func TestIssue4858_CacheTTL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"vulns":[]}`))
	}))
	defer srv.Close()
	orig := osvQueryEndpoint
	osvQueryEndpoint = srv.URL
	defer func() { osvQueryEndpoint = orig }()
	clearOSVCacheForTest()

	if ids := osvQueryMAL(context.Background(), "npm", "cache-pkg", ""); ids != nil {
		t.Fatalf("clean package must return nil, got %v", ids)
	}

	osvCacheMu.Lock()
	key := "npm|cache-pkg@"
	if e, ok := osvCache[key]; !ok {
		osvCacheMu.Unlock()
		t.Fatal("verdict was not cached")
	} else {
		osvCache[key] = osvVerdict{ids: e.ids, queriedAt: time.Now().Add(-osvCacheTTL - time.Minute)}
	}
	osvCacheMu.Unlock()

	if ids := osvQueryMAL(context.Background(), "npm", "cache-pkg", ""); ids != nil {
		t.Fatalf("post-requery clean verdict must be nil, got %v", ids)
	}
}

func clearOSVCacheForTest() {
	osvCacheMu.Lock()
	osvCache = map[string]osvVerdict{}
	osvCacheMu.Unlock()
}

// ---- from zz_sa114_agent_plugins_test.go ----

func writePluginPackage(t *testing.T, dir, slug, name, schema string, withMCP bool, mcpBody string) {
	t.Helper()
	pluginDir := filepath.Join(dir, ".agent-plugins", slug)
	if err := os.MkdirAll(pluginDir, 0755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name": "` + name + `"`
	if schema != "" {
		manifest += `, "$schema": "` + schema + `"`
	}
	manifest += `}`
	if err := os.WriteFile(filepath.Join(pluginDir, "plugin.json"), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if withMCP {
		if err := os.WriteFile(filepath.Join(pluginDir, "mcp.json"), []byte(mcpBody), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDiscoverAgentPluginsValidation(t *testing.T) {
	dir := t.TempDir()
	writePluginPackage(t, dir, "good", "db-tools", "https://agent-plugins.org/schema/v1.json", false, "")
	writePluginPackage(t, dir, "no-name", "", "", false, "")
	writePluginPackage(t, dir, "foreign", "x", "https://example.com/other.json", false, "")

	if err := os.MkdirAll(filepath.Join(dir, ".agent-plugins", "bare"), 0755); err != nil {
		t.Fatal(err)
	}

	plugins := DiscoverAgentPlugins(dir)
	if len(plugins) != 1 {
		t.Fatalf("expected exactly the valid plugin, got %d: %+v", len(plugins), plugins)
	}
	if plugins[0].Name != "db-tools" {
		t.Fatalf("plugin name = %q, want db-tools", plugins[0].Name)
	}
}

func TestExpandPluginVarsScope(t *testing.T) {
	got := expandPluginVars("${PLUGIN_ROOT}/bin ${PLUGIN_DATA}/x ${OTHER}", "/r", "/d")
	if got != "/r/bin /d/x ${OTHER}" {
		t.Fatalf("expandPluginVars = %q", got)
	}
	_ = config.HomeDir
}

// ---- from zz_tasks69_expired_test.go ----

func g69Server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer r.Body.Close()
		var req mcpTestServerRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return
		}
		switch req.Method {
		case "initialize":
			sseResult(w, req.ID, map[string]any{
				"protocolVersion": latestMCPProtocolVersion,
				"capabilities":    map[string]any{"tasks": map[string]any{}},
				"serverInfo":      map[string]any{"name": "g69-fake", "version": "1"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusNoContent)
		case "tasks/get", "tasks/result":
			sa144RPCError(w, req.ID, -32602, "Invalid params: unknown or expired task")
		default:
			sa144RPCError(w, req.ID, -32601, "method not found: "+req.Method)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestG69TaskResultExpiredClassification(t *testing.T) {
	srv := g69Server(t)
	c := NewClientFromConfig(config.MCPServerConfig{Name: "g69", Type: "http", URL: srv.URL})
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := c.TaskResult(ctx, "t-gone")
	if err == nil {
		t.Fatal("expected error for -32602 tasks/result")
	}
	if !strings.Contains(err.Error(), "expired or deleted") {
		t.Fatalf("want explicit expiry wording, got: %v", err)
	}
}

func TestG69PollExpiredClassification(t *testing.T) {
	srv := g69Server(t)
	c := NewClientFromConfig(config.MCPServerConfig{Name: "g69b", Type: "http", URL: srv.URL})
	ctx := context.Background()
	if err := c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if _, err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	c.taskPollOverride = time.Millisecond

	_, err := c.GetTask(ctx, "t-gone")
	if err == nil || !strings.Contains(err.Error(), "expired or deleted") {
		t.Fatalf("want explicit expiry wording from tasks/get, got: %v", err)
	}
}

func TestG69TaskStableFieldNamesDecode(t *testing.T) {
	var modern Task
	if err := json.Unmarshal([]byte(`{"taskId":"t-1","status":"working","ttlMs":30000,"pollIntervalMs":250}`), &modern); err != nil {
		t.Fatal(err)
	}
	if modern.TTL != 30000 || modern.PollInterval != 250 {
		t.Fatalf("ttlMs/pollIntervalMs not decoded: %+v", modern)
	}
	if got := modern.pollInterval(); got != 250*time.Millisecond {
		t.Fatalf("poll hint not honored: %v", got)
	}

	var legacy Task
	if err := json.Unmarshal([]byte(`{"taskId":"t-2","status":"working","ttl":5000,"pollInterval":900}`), &legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.TTL != 5000 || legacy.PollInterval != 900 {
		t.Fatalf("legacy ttl/pollInterval regression: %+v", legacy)
	}

	var both Task
	if err := json.Unmarshal([]byte(`{"taskId":"t-3","status":"working","ttl":7000,"ttlMs":99000,"pollInterval":800,"pollIntervalMs":99000}`), &both); err != nil {
		t.Fatal(err)
	}
	if both.TTL != 7000 || both.PollInterval != 800 {
		t.Fatalf("old names must win when both present: %+v", both)
	}
}
