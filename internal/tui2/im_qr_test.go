package tui2

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/qrcode"
)

// qrPNG rasterizes content into a PNG the way a login service hands out its
// QR image (black modules on white), so the Signal path can be exercised.
func qrPNG(t *testing.T, content string) []byte {
	t.Helper()
	bitmap, err := qrcode.Bitmap(content)
	if err != nil {
		t.Fatalf("Bitmap: %v", err)
	}
	const scale, quiet = 8, 4
	side := (len(bitmap) + quiet*2) * scale
	img := image.NewPaletted(image.Rect(0, 0, side, side), color.Palette{color.White, color.Black})
	black := image.NewUniform(color.Black)
	for r, row := range bitmap {
		for c, on := range row {
			if on {
				draw.Draw(img, image.Rect((c+quiet)*scale, (r+quiet)*scale, (c+quiet+1)*scale, (r+quiet+1)*scale), black, image.Point{}, draw.Src)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestResolveIMQRPerPlatform(t *testing.T) {
	const signalContent = "sgapi:/v1/qrcodelink?uri=tsdevice-uuid%3D%3Dgh2%2Babcd&device_name=ggcode"
	shareCalls := [][2]string{}
	deps := IMQRDeps{
		Workspace: "/Volumes/new/ggai/ggid",
		State: func(name string) (string, string) {
			switch name {
			case "wa":
				return "██ ▀▄ ██", ""
			case "tg":
				return "", "https://t.me/ggcode_bot"
			}
			return "", ""
		},
		Platform: func(name string) string {
			return map[string]string{"ggid": "qq", "wa": "whatsapp", "sig": "signal", "tg": "telegram", "matrix": "matrix"}[name]
		},
		Extra: func(name, key string) string {
			if name == "sig" && key == "base_url" {
				return "http://127.0.0.1:8080"
			}
			return ""
		},
		ShareLink: func(ctx context.Context, name, callbackData string) (string, error) {
			shareCalls = append(shareCalls, [2]string{name, callbackData})
			if name == "broken" {
				return "", errors.New("IM adapter \"broken\" is not running")
			}
			return "https://qun.qq.com/qunpro/robot/qunshare?robot_uin=3889&cmd=share&callback=" + callbackData, nil
		},
		SignalQR: func(baseURL string) ([]byte, error) {
			if baseURL != "http://127.0.0.1:8080" {
				return nil, errors.New("unexpected base URL " + baseURL)
			}
			return qrPNG(t, signalContent), nil
		},
	}
	cases := []struct {
		name       string
		adapter    string
		kind       IMQRKind
		title      string
		uri        string
		hintHas    string
		qrNonEmpty bool
	}{
		{name: "qq adapter gets a share link carrying the workspace", adapter: "ggid", kind: IMQRShare, title: "QQ - add the bot", uri: "https://qun.qq.com/qunpro/robot/qunshare?robot_uin=3889&cmd=share&callback=ggid", hintHas: "Scan in QQ", qrNonEmpty: true},
		{name: "whatsapp published login QR wins over everything", adapter: "wa", kind: IMQRLogin, title: "WhatsApp - login QR", qrNonEmpty: true},
		{name: "signal device-link QR is decoded from the service PNG", adapter: "sig", kind: IMQRLogin, title: "Signal - login QR", hintHas: "Linked devices", qrNonEmpty: true},
		{name: "telegram contact link", adapter: "tg", kind: IMQRContact, title: "Telegram - contact QR", uri: "https://t.me/ggcode_bot", hintHas: "bind", qrNonEmpty: true},
	}
	for _, tc := range cases {
		src, err := ResolveIMQR(context.Background(), deps, tc.adapter)
		if err != nil {
			t.Fatalf("%s: ResolveIMQR(%q): %v", tc.name, tc.adapter, err)
		}
		if src.Kind != tc.kind {
			t.Fatalf("%s: kind = %q, want %q", tc.name, src.Kind, tc.kind)
		}
		if src.Title() != tc.title {
			t.Fatalf("%s: title = %q, want %q", tc.name, src.Title(), tc.title)
		}
		if src.URI != tc.uri {
			t.Fatalf("%s: uri = %q, want %q", tc.name, src.URI, tc.uri)
		}
		if !strings.Contains(src.Hint, tc.hintHas) {
			t.Fatalf("%s: hint %q lacks %q", tc.name, src.Hint, tc.hintHas)
		}
		if tc.qrNonEmpty && !strings.ContainsAny(src.QR, "█▀▄") {
			t.Fatalf("%s: QR %q is not a rendered code", tc.name, src.QR)
		}
	}
	if len(shareCalls) != 1 || shareCalls[0] != [2]string{"ggid", "ggid"} {
		t.Fatalf("share link calls = %v, want one call for ggid with the workspace name as callback data", shareCalls)
	}
	// The WhatsApp login QR is passed through untouched (the adapter already
	// rendered it for the terminal).
	if src, _ := ResolveIMQR(context.Background(), deps, "wa"); src.QR != "██ ▀▄ ██" {
		t.Fatalf("whatsapp QR = %q, want the adapter's own rendering", src.QR)
	}
	// Signal: the re-rendered code is byte-identical to a direct render.
	wantSig, _ := qrcode.RenderCompact(signalContent)
	if src, _ := ResolveIMQR(context.Background(), deps, "sig"); src.QR != wantSig {
		t.Fatalf("signal QR differs from a direct render:\n%s\nwant:\n%s", src.QR, wantSig)
	}
}

func TestResolveIMQRErrorsNameWhatIsMissing(t *testing.T) {
	shareErr := errors.New("IM adapter \"ggid\" is not running")
	cases := []struct {
		name     string
		deps     IMQRDeps
		adapter  string
		platform string
		wantErr  string
	}{
		{name: "qq adapter not running", deps: IMQRDeps{Workspace: "/w", ShareLink: func(context.Context, string, string) (string, error) { return "", shareErr }}, adapter: "ggid", platform: "qq", wantErr: "ggid share link: IM adapter \"ggid\" is not running"},
		{name: "qq workspace name too long for the callback", deps: IMQRDeps{Workspace: "/very/long/" + strings.Repeat("d", 40), ShareLink: func(context.Context, string, string) (string, error) {
			return "", errors.New("share link must not be requested with an oversized callback")
		}}, adapter: "ggid", platform: "qq", wantErr: "longer than 32 bytes"},
		{name: "qq without a share-link hook", deps: IMQRDeps{Workspace: "/w"}, adapter: "ggid", platform: "qq", wantErr: "no share link yet"},
		{name: "signal service down", deps: IMQRDeps{SignalQR: func(string) ([]byte, error) { return nil, errors.New("connection refused") }}, adapter: "sig", platform: "signal", wantErr: "sig login QR: connection refused"},
		{name: "signal service returned a non-QR image", deps: IMQRDeps{SignalQR: func(string) ([]byte, error) { return qrPNG(t, "https://example.com")[:20], nil }}, adapter: "sig", platform: "signal", wantErr: "sig login QR: QR PNG decode"},
		{name: "whatsapp waiting for the login QR", deps: IMQRDeps{}, adapter: "wa", platform: "whatsapp", wantErr: "wa is waiting for WhatsApp to emit the login QR - press q again in a moment"},
		{name: "wechat has no QR of its own: press a", deps: IMQRDeps{}, adapter: "wx", platform: "wechat", wantErr: "wx has no login QR: press a to scan one with WeChat"},
		{name: "platform without a QR yet", deps: IMQRDeps{}, adapter: "mx", platform: "matrix", wantErr: "mx has no QR code yet"},
	}
	for _, tc := range cases {
		platform := tc.platform
		tc.deps.Platform = func(string) string { return platform }
		_, err := ResolveIMQR(context.Background(), tc.deps, tc.adapter)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%s: err = %v, want it to contain %q", tc.name, err, tc.wantErr)
		}
	}
}

func TestQQShareCallbackData(t *testing.T) {
	cases := []struct {
		workspace string
		want      string
	}{
		{workspace: "/Volumes/new/ggai/ggid", want: "ggid"},
		{workspace: "/Volumes/new/ggai/ggid/", want: "ggid"},
		{workspace: "", want: "current-cli"},
		{workspace: "/", want: "current-cli"},
		{workspace: "  ", want: "current-cli"},
		{workspace: "/" + strings.Repeat("x", 33), want: ""},
	}
	for _, tc := range cases {
		if got := qqShareCallbackData(tc.workspace); got != tc.want {
			t.Fatalf("qqShareCallbackData(%q) = %q, want %q", tc.workspace, got, tc.want)
		}
	}
}

func TestIMQRSourceTitle(t *testing.T) {
	cases := []struct {
		src  IMQRSource
		want string
	}{
		{src: IMQRSource{Kind: IMQRShare, Platform: "QQ"}, want: "QQ - add the bot"},
		{src: IMQRSource{Kind: IMQRLogin, Platform: "Signal"}, want: "Signal - login QR"},
		{src: IMQRSource{Kind: IMQRContact, Platform: "Telegram"}, want: "Telegram - contact QR"},
	}
	for _, tc := range cases {
		if got := tc.src.Title(); got != tc.want {
			t.Fatalf("Title() = %q, want %q", got, tc.want)
		}
	}
}
