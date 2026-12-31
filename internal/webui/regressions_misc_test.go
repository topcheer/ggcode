// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package webui

import (
	"bytes"
	"encoding/base64"
	"errors"
	goimage "image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	etunnel "github.com/topcheer/etunnel/sdk"
)

// ---- from zz_icon_route_test.go ----

// #5568 后续:web/index.html 以 /icon.png 引用品牌标识(favicon+移动端
// 同款),但 dist 根级文件不在 /assets/ 子树内,无显式路由时被 "/" catch-all
// 的 serveSPA 以 text/html 兜底--隧道域名上 /icon.png 返回空 HTML,浏览器
// Strict MIME 拒绝。本钉测锁定:显式路由直答嵌入 FS 内的 icon.png。
func TestIconRouteServesPNG(t *testing.T) {
	s, _ := newTestServerWithSave(t)

	req := httptest.NewRequest(http.MethodGet, "/icon.png", nil)
	rec := httptest.NewRecorder()
	s.mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("/icon.png status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc == "" {
		t.Fatal("Cache-Control header missing")
	}
	body := rec.Body.Bytes()
	if len(body) < 10_000 {
		t.Fatalf("icon body too small (%d bytes) — stale/missing embed?", len(body))
	}
	if !bytes.HasPrefix(body, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatal("body lacks PNG magic bytes — not serving the icon asset")
	}
}

// ---- from zz_issue5299_test.go ----

// #5299 mention 回归钉:拾取必须以触发 @ 的位置为锚做替换插入(splice),
// 消费掉触发 @ 与残留 query,不得末尾 append(曾必产 @@file: 畸形 token,
// 自 P1.5 合入即 100% 不可用)。onPick 契约与 MentionPopover 的 @ 前缀 token
// 互相咬合:弹层给 token 带前导 @,则 Composer 必须吃掉触发性 @。

func TestIssue5299MentionSpliceContract(t *testing.T) {
	data, err := os.ReadFile("../../web/src/chat/Composer.tsx")
	if err != nil {
		t.Fatalf("Composer.tsx not readable: %v", err)
	}
	src := string(data)
	if !strings.Contains(src, "at: number") {
		t.Error("#5299: mention state must record the trigger @ offset (at: number) — splice anchor")
	}
	if !strings.Contains(src, "setMention({ query: upto.slice(at + 1), at,") {
		t.Error("#5299: onChange must store the trigger offset alongside the query")
	}
	splice := "v.slice(0, m.at) + text + v.slice(m.at + 1 + m.query.length)"
	if !strings.Contains(src, splice) {
		t.Errorf("#5299: onPick must splice at the trigger offset (want %q) instead of appending — appending produced @@file: malformed tokens", splice)
	}
	if strings.Contains(src, "setValue((v) => v + text)") {
		t.Error("#5299: the old end-append onPick must be gone (it consumed neither the trigger @ nor the query)")
	}
	if !strings.Contains(src, "setSelectionRange(pos, pos)") {
		t.Error("#5299: cursor must be restored into the spliced token (setSelectionRange after pick)")
	}
}

func TestIssue5299MentionSpliceSemantics(t *testing.T) {
	// 与 Composer.tsx onPick 逐字对齐的语义钉:证明 splice 在 filed 场景下
	// 产出良构 token,而旧 append 逻辑产出 issue 正文所录的畸形串。
	pick := func(v, text string, at int, query string) string {
		return v[:at] + text + v[at+1+len(query):]
	}
	appendOnly := func(v, text string) string { return v + text }
	cases := []struct{ name, v, text, want string }{
		{"suggestion-click 看一下@", "看一下@", "@file:", "看一下@file:"},
		{"enter-confirm check @", "check @", "@file:main.go ", "check @file:main.go "},
		{"query-residue a@fi", "a@fi", "@file:", "a@file:"},
		{"mid-text hello @wo world", "hello @wo world", "@skill:", "hello @skill: world"},
	}
	for _, c := range cases {
		// at 与组件内 upto.lastIndexOf("@") 同构(各语言索引语义自洽:
		// JS UTF-16 码元 / Go UTF-8 字节),不采用手写索引以免 CJK 多字节踩坑。
		at := strings.LastIndex(c.v, "@")
		if at < 0 {
			t.Fatalf("%s: no trigger @ in %q — fixture invalid", c.name, c.v)
		}
		query := c.v[at+1:]
		if i := strings.IndexAny(query, " \t"); i >= 0 {
			query = query[:i]
		}
		if got := pick(c.v, c.text, at, query); got != c.want {
			t.Errorf("%s: splice = %q, want %q", c.name, got, c.want)
		}
		if got := appendOnly(c.v, c.text); got == c.want {
			t.Errorf("%s: old append unexpectedly produced well-formed %q — pin is stale", c.name, got)
		}
	}
}

func TestIssue5299DistCarriesSplice(t *testing.T) {
	// dist 是嵌入 webui 的真实交付物:提交的 bundle 必须携带 splice 修复。
	entries, err := os.ReadDir("../../internal/webui/dist/assets")
	if err != nil {
		t.Fatalf("dist/assets not readable: %v", err)
	}
	var bundle string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".js") && strings.Contains(e.Name(), "index-") {
			bundle = e.Name()
			break
		}
	}
	if bundle == "" {
		t.Fatal("no committed index-*.js bundle found in dist/assets")
	}
	raw, err := os.ReadFile("../../internal/webui/dist/assets/" + bundle)
	if err != nil {
		t.Fatalf("bundle %s not readable: %v", bundle, err)
	}
	js := string(raw)
	if !strings.Contains(js, ".slice(0,") || !strings.Contains(js, "setSelectionRange") {
		t.Errorf("committed dist bundle %s must carry the #5299 splice + cursor restore", bundle)
	}
}

// ---- from zz_model_image_fit_test.go ----

// An uploaded image reaches the model fitted: long edge capped, JPEG.
func TestBuildUserContentImageIsFittedForModel(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 1600, 400))
	for x := 0; x < 1600; x++ {
		for y := 0; y < 400; y++ {
			img.Set(x, y, color.RGBA{60, uint8(x % 256), 200, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	msg := &wsUserMessage{Text: "describe"}
	msg.Images = append(msg.Images, struct {
		MIME string `json:"mime"`
		Data string `json:"data"`
	}{MIME: "image/png", Data: base64.StdEncoding.EncodeToString(buf.Bytes())})

	content := buildUserContent(msg, func(interface{}) {})
	if len(content) != 2 || content[1].Type != "image" || content[1].ImageMIME != "image/jpeg" {
		t.Fatalf("expected text+jpeg image blocks, got %+v", content)
	}
	data, err := base64.StdEncoding.DecodeString(content[1].ImageData)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "jpeg" || cfg.Width != 800 || cfg.Height != 200 {
		t.Fatalf("encoded body = %v %s %dx%d, want jpeg 800x200", err, format, cfg.Width, cfg.Height)
	}
}

// ---- from zz_sa82_stream_test.go ----

// SA-82 流式渲染守卫的新家:旧内联 JS(chatStreamBlocks/splitMarkdownBlocks)已退役,
// 等价语义现由 React 组件承担(见 web/src/chat/)。本文件守卫等价契约:
// ①流式增量渲染不整帧重刷;②思考块流式展开/完成收合;③composer 活跃呼吸不外泄。

func TestSPA_ComposerActiveGlow(t *testing.T) {
	data, err := os.ReadFile("../../web/src/styles/tokens.css")
	if err != nil {
		t.Fatalf("tokens.css not readable: %v", err)
	}
	css := string(data)
	if !strings.Contains(css, "composer-breathe") {
		t.Error("tokens.css must define composer-breathe (active glow breathing)")
	}
	if !strings.Contains(css, "shadow-composer-idle") {
		t.Error("tokens.css must define composer idle shadow (glow must not leak into idle inputs)")
	}
	if !strings.Contains(css, "data-document-hidden") {
		t.Error("tokens.css must disable animations when document hidden (memory hygiene)")
	}
}

func TestSPA_ComposerWiring(t *testing.T) {
	data, err := os.ReadFile("../../web/src/chat/Composer.tsx")
	if err != nil {
		t.Fatalf("Composer.tsx not readable: %v", err)
	}
	src := string(data)
	if !strings.Contains(src, "composer-breathe") {
		t.Error("Composer must activate breathing only while focused (not idle)")
	}
	if !strings.Contains(src, "metaKey || e.ctrlKey") {
		t.Error("Composer must support Cmd/Ctrl+Enter to send")
	}
	if strings.Contains(src, "disabled={conn !== \"open\"}") {
		t.Error("#5300: Composer must NOT disable input while WS offline — sendUser enqueues when not OPEN (client.ts), disabling made enqueue unreachable and the offline copy (将补发) a lie")
	}
	if !strings.Contains(src, "#5300") {
		t.Error("#5300: offline submit must pass through to sendUser queue (documented in code)")
	}
}

func TestSPA_WSReconnectGuards(t *testing.T) {
	data, err := os.ReadFile("../../web/src/ws/client.ts")
	if err != nil {
		t.Fatalf("ws/client.ts not readable: %v", err)
	}
	src := string(data)
	if !strings.Contains(src, "queue") {
		t.Error("WS client must queue messages while offline (resend on reconnect)")
	}
	if !strings.Contains(src, "2 ** this.retry") {
		t.Error("WS client must use exponential backoff reconnect")
	}
}

// ---- from zz_tunnel_outdated_test.go ----

// The server's client_outdated message (verbatim, with the etunnel upgrade
// URL) must reach the user, followed by the ggcode-specific remedy; the
// wrapped error must still unwrap to *etunnel.APIError.
func TestDescribeTunnelError_OutdatedKeepsServerTextAndAddsHint(t *testing.T) {
	server := &etunnel.APIError{Code: "client_outdated", Message: "etunnel client did not report a valid version; this server runs 1.7.50 and requires SDK >= 1.7.45. Upgrade: https://github.com/topcheer/etunnel"}
	got := describeTunnelError(server)
	msg := got.Error()
	if !strings.Contains(msg, server.Message) {
		t.Fatalf("server text must stay verbatim, got: %s", msg)
	}
	if !strings.Contains(msg, "upgrade ggcode") || !strings.Contains(msg, etunnel.Version) {
		t.Fatalf("ggcode hint with the embedded SDK version missing, got: %s", msg)
	}
	var apiErr *etunnel.APIError
	if !errors.As(got, &apiErr) || apiErr.Code != "client_outdated" {
		t.Fatalf("wrapped error must still unwrap to *etunnel.APIError, got %v", got)
	}
}

func TestDescribeTunnelError_OtherErrorsUntouched(t *testing.T) {
	other := &etunnel.APIError{Code: "subdomain_taken", Message: "taken"}
	if got := describeTunnelError(other); got != error(other) {
		t.Fatalf("non-outdated APIError must be returned as-is, got %v", got)
	}
	plain := errors.New("dial failed")
	if got := describeTunnelError(plain); got != plain {
		t.Fatalf("plain error must be returned as-is, got %v", got)
	}
}
