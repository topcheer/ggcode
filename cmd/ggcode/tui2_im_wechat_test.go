package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// A confirmed WeChat QR login with no adapter selected creates "wechat" (the
// next free wechat-N when taken) with the bot token, enabled, and starts it;
// a selected adapter gets the new token and is restarted (stop -> start)
// like the IM form save (tui2-retirement S4#12).
func TestConfirmOpenTUIWechatLoginCreatesOrUpdatesAdapter(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime()
	d := imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws"}

	name, err := confirmOpenTUIWechatLogin(d, "", "bot-token-1")
	if err != nil || name != "wechat" {
		t.Fatalf("first confirm = %q, %v; want wechat, nil", name, err)
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "wechat")
	if !saved.Enabled || saved.Platform != "wechat" || saved.Extra["bot_token"] != "bot-token-1" {
		t.Fatalf("persisted wechat = %+v", saved)
	}
	if !cfg.IM.Enabled {
		t.Fatal("a QR login must switch im.enabled on like the legacy create did")
	}
	if rt.events[len(rt.events)-1] != "start:wechat" {
		t.Fatalf("events = %v, want the new adapter started", rt.events)
	}
	for _, ev := range rt.events {
		if ev == "stop:wechat" {
			t.Fatalf("an adapter that was not running must not be stopped: %v", rt.events)
		}
	}

	// "wechat" is taken: the next login lands in "wechat-2".
	name, err = confirmOpenTUIWechatLogin(d, "  ", "bot-token-2")
	if err != nil || name != "wechat-2" {
		t.Fatalf("second confirm = %q, %v; want wechat-2, nil", name, err)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "wechat-2"); saved.Extra["bot_token"] != "bot-token-2" {
		t.Fatalf("persisted wechat-2 = %+v", saved)
	}

	// Re-login of the running wechat-2: the token is replaced, the adapter is
	// stopped before it is started again.
	rt.events = nil
	rt.running["wechat-2"] = true
	name, err = confirmOpenTUIWechatLogin(d, "wechat-2", "bot-token-3")
	if err != nil || name != "wechat-2" {
		t.Fatalf("re-login = %q, %v", name, err)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "wechat-2"); saved.Extra["bot_token"] != "bot-token-3" {
		t.Fatalf("persisted wechat-2 after re-login = %+v", saved)
	}
	if strings.Join(rt.events, ",") != "stop:wechat-2,start:wechat-2" {
		t.Fatalf("events = %v, want stop:wechat-2,start:wechat-2", rt.events)
	}
}

// Without an IM runtime the token is still persisted (config only); a start
// failure reports "saved, but ..." with the adapter name, and an unknown
// adapter name is rejected rather than silently creating another one.
func TestConfirmOpenTUIWechatLoginErrors(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	name, err := confirmOpenTUIWechatLogin(imSaveDeps{cfg: cfg}, "", "bot-token-1")
	if err != nil || name != "wechat" {
		t.Fatalf("config-only confirm = %q, %v", name, err)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "wechat"); saved.Extra["bot_token"] != "bot-token-1" {
		t.Fatalf("persisted wechat = %+v", saved)
	}

	if _, err := confirmOpenTUIWechatLogin(imSaveDeps{cfg: nil}, "", "tok"); err == nil {
		t.Fatal("no config must fail")
	}
	if _, err := confirmOpenTUIWechatLogin(imSaveDeps{cfg: cfg}, "ghost", "tok"); err == nil {
		t.Fatal("an unknown adapter name must fail instead of creating one")
	}
	failing := imSaveDeps{cfg: cfg, mgr: newFakeIMSaveRuntime(), startNamed: func(string) error { return errors.New("dial: refused") }}
	name, err = confirmOpenTUIWechatLogin(failing, "wechat", "bot-token-2")
	if err == nil || !strings.Contains(err.Error(), "saved, but adapter failed to start") || !strings.Contains(err.Error(), "dial: refused") {
		t.Fatalf("start failure = %v, want saved, but adapter failed to start: dial: refused", err)
	}
	if name != "wechat" {
		t.Fatalf("name = %q, want the adapter the token was saved to", name)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "wechat"); saved.Extra["bot_token"] != "bot-token-2" {
		t.Fatalf("the token is persisted before the start: %+v", saved)
	}
}

// nextWechatAdapterName is the legacy naming: wechat, then wechat-2, wechat-3...
func TestNextWechatAdapterName(t *testing.T) {
	cfg := &config.Config{}
	cfg.IM.Adapters = map[string]config.IMAdapterConfig{}
	if got := nextWechatAdapterName(cfg); got != "wechat" {
		t.Fatalf("empty config -> %q", got)
	}
	cfg.IM.Adapters["wechat"] = config.IMAdapterConfig{Platform: "wechat"}
	if got := nextWechatAdapterName(cfg); got != "wechat-2" {
		t.Fatalf("wechat taken -> %q", got)
	}
	cfg.IM.Adapters["wechat-2"] = config.IMAdapterConfig{Platform: "wechat"}
	if got := nextWechatAdapterName(cfg); got != "wechat-3" {
		t.Fatalf("wechat and wechat-2 taken -> %q", got)
	}
}

// The shell's OnIMWechatQR contract is (qr image content, poll token) - the
// reverse of im.WechatRequestQRCode's (token, imgContent). The wiring goes
// through wechatQRRequestOpenTUI so the two never get swapped (a positional
// return rendered the token as the QR and polled with the image URL).
func TestWechatQRRequestOpenTUIReturnsImageThenToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ilink/bot/get_bot_qrcode" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"ret":0,"qrcode":"TOKEN-1","qrcode_img_content":"https://weixin.qq.com/x/IMG"}`))
	}))
	defer srv.Close()
	cfg, _ := loadIMSaveTestConfig(t)
	if err := cfg.AddIMAdapter("wx-main", config.IMAdapterConfig{Enabled: true, Platform: "wechat", Extra: map[string]interface{}{"base_url": srv.URL}}); err != nil {
		t.Fatalf("AddIMAdapter: %v", err)
	}
	qr, token, err := wechatQRRequestOpenTUI(cfg, "wx-main")
	if err != nil || qr != "https://weixin.qq.com/x/IMG" || token != "TOKEN-1" {
		t.Fatalf("wechatQRRequestOpenTUI = qr %q, token %q, %v; want the image content first, the token second", qr, token, err)
	}
}

// The QR login's two host callbacks against one iLink: the request issues a
// token and the FIRST poll carries exactly that token - not the QR image, not
// a stale token, and escaped when it holds reserved characters - before the
// confirm persists the bot token the poll answers with (the #6221 review's
// "the first poll carries the issued token").
func TestWechatQRLoginOpenTUIFirstPollCarriesTheIssuedToken(t *testing.T) {
	const token = "tok-en-1?x&y=z"
	var mu sync.Mutex
	var polls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			_, _ = w.Write([]byte(`{"ret":0,"qrcode":"` + token + `","qrcode_img_content":"https://weixin.qq.com/x/IMG"}`))
		case "/ilink/bot/get_qrcode_status":
			mu.Lock()
			polls = append(polls, r.URL.Query().Get("qrcode"))
			mu.Unlock()
			_, _ = w.Write([]byte(`{"status":"confirmed","bot_token":"bot-token-9"}`))
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cfg, cfgPath := loadIMSaveTestConfig(t)
	if err := cfg.AddIMAdapter("wx-main", config.IMAdapterConfig{Enabled: true, Platform: "wechat", Extra: map[string]interface{}{"base_url": srv.URL}}); err != nil {
		t.Fatalf("AddIMAdapter: %v", err)
	}
	qr, issued, err := wechatQRRequestOpenTUI(cfg, "wx-main")
	if err != nil || qr != "https://weixin.qq.com/x/IMG" || issued != token {
		t.Fatalf("request = qr %q, token %q, %v; want the image content and the issued token", qr, issued, err)
	}
	status, botToken, err := wechatPollOpenTUI(cfg, "wx-main", issued)
	if err != nil || status != "confirmed" || botToken != "bot-token-9" {
		t.Fatalf("first poll = %q, %q, %v; want confirmed with the bot token", status, botToken, err)
	}
	mu.Lock()
	got := append([]string(nil), polls...)
	mu.Unlock()
	if len(got) != 1 || got[0] != token {
		t.Fatalf("polls = %q, want exactly one poll carrying the issued token %q", got, token)
	}
	// The confirm lands the polled bot token in the selected adapter.
	name, err := confirmOpenTUIWechatLogin(imSaveDeps{cfg: cfg}, "wx-main", botToken)
	if err != nil || name != "wx-main" {
		t.Fatalf("confirm = %q, %v", name, err)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "wx-main"); saved.Extra["bot_token"] != "bot-token-9" || saved.Extra["base_url"] != srv.URL {
		t.Fatalf("persisted wx-main = %+v, want the bot token next to the base_url", saved)
	}
}
