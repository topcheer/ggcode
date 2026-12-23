package tui2

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/qrcode"
)

// IMQRKind says what the QR dialog for an adapter is for. Each platform hands
// out its QR differently, and the legacy per-platform panels each knew their
// own: QQ renders a bot share link, WhatsApp/Signal show a login QR, the
// chat platforms show the bot's contact link (#6168).
type IMQRKind string

const (
	// IMQRLogin is a login QR: scan it with the platform's phone app to log
	// the adapter in (WhatsApp link-device, Signal qrcodelink).
	IMQRLogin IMQRKind = "login"
	// IMQRShare is a bot share link (QQ): scan to open the bot chat, then
	// send a message to start pairing.
	IMQRShare IMQRKind = "share"
	// IMQRContact is the bot's contact link: scan to open the chat.
	IMQRContact IMQRKind = "contact"
)

// IMQRSource is what the IM panel's QR dialog shows for one adapter.
type IMQRSource struct {
	Kind     IMQRKind
	Platform string
	// QR is the rendered terminal QR code.
	QR string
	// URI is the encoded link, shown under the code so it can be copied.
	URI string
	// Hint tells the user what to do after scanning.
	Hint string
}

// Title is the dialog title for this source.
func (src IMQRSource) Title() string {
	switch src.Kind {
	case IMQRShare:
		return src.Platform + " - add the bot"
	case IMQRLogin:
		return src.Platform + " - login QR"
	default:
		return src.Platform + " - contact QR"
	}
}

// IMQRDeps is what ResolveIMQR needs from the host. Functions instead of the
// IM manager so the resolution is testable without an adapter runtime.
type IMQRDeps struct {
	// State returns the running adapter's published QR code (WhatsApp's
	// link-device QR) and contact link; both empty when not running.
	State func(name string) (qrCode, contactURI string)
	// Platform returns the adapter's configured platform, "" when unknown.
	Platform func(name string) string
	// Extra returns an adapter config value (Signal's base_url).
	Extra func(name, key string) string
	// ShareLink asks a running QQ adapter for a bot share link carrying the
	// pairing callback data.
	ShareLink func(ctx context.Context, name, callbackData string) (string, error)
	// SignalQR fetches the signal-cli REST API's device-link QR as a PNG.
	SignalQR func(baseURL string) ([]byte, error)
	// Workspace is the directory the QQ share link binds on first message.
	Workspace string
}

// qqShareCallbackMax is QQ's limit on the callback data a share link carries;
// it is the workspace directory name the bot reads back on the first message.
const qqShareCallbackMax = 32

// qqShareCallbackData is the per-workspace token embedded in a QQ share link:
// the bot's first inbound message carries it, which is how the runtime knows
// which workspace the new chat belongs to.
func qqShareCallbackData(workspace string) string {
	callbackData := QQDefaultTargetID(workspace)
	if len(callbackData) > qqShareCallbackMax {
		return ""
	}
	return callbackData
}

// QQDefaultTargetID mirrors internal/tui's defaultQQTargetID: the QQ channel
// target is the workspace directory name (the bot is shared per workspace).
func QQDefaultTargetID(workspace string) string {
	base := filepath.Base(strings.TrimSpace(workspace))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "current-cli"
	}
	return base
}

// ResolveIMQR picks the QR the platform actually uses, in the order the
// legacy panels did: a login QR the running adapter published, then the
// platform-specific link (QQ share link, Signal device-link QR), then the
// contact link. The error names what is missing instead of the generic
// "no pairing contact" the panel used to print for every platform.
func ResolveIMQR(ctx context.Context, deps IMQRDeps, name string) (IMQRSource, error) {
	platform := "im"
	if deps.Platform != nil {
		if p := strings.ToLower(strings.TrimSpace(deps.Platform(name))); p != "" {
			platform = p
		}
	}
	title := imPlatformTitle(platform)
	qrCode, contactURI := "", ""
	if deps.State != nil {
		qrCode, contactURI = deps.State(name)
	}
	if qrCode = strings.TrimSpace(qrCode); qrCode != "" {
		return IMQRSource{Kind: IMQRLogin, Platform: title, QR: qrCode,
			Hint: "Scan with the " + title + " phone app to log this adapter in."}, nil
	}
	switch platform {
	case "qq":
		if deps.ShareLink != nil {
			return resolveQQShareQR(ctx, deps, name, title)
		}
	case "signal":
		if deps.SignalQR != nil {
			return resolveSignalQR(deps, name, title)
		}
	}
	if contact := strings.TrimSpace(contactURI); contact != "" {
		qr, err := qrcode.RenderCompact(contact)
		if err != nil {
			return IMQRSource{}, fmt.Errorf("%s contact QR: %w", name, err)
		}
		return IMQRSource{Kind: IMQRContact, Platform: title, QR: qr, URI: contact,
			Hint: "Scan to open the chat with the bot, then send \"bind\" in it to pair this workspace."}, nil
	}
	return IMQRSource{}, imQRNotYetError(platform, name)
}

// resolveQQShareQR mints the bot share link the legacy QQ panel's "share"
// action rendered: scanning it in QQ opens the bot chat, and the callback
// data tells the runtime which workspace the chat belongs to.
func resolveQQShareQR(ctx context.Context, deps IMQRDeps, name, title string) (IMQRSource, error) {
	callbackData := qqShareCallbackData(deps.Workspace)
	if callbackData == "" {
		return IMQRSource{}, fmt.Errorf("%s share link: workspace directory name is longer than %d bytes", name, qqShareCallbackMax)
	}
	link, err := deps.ShareLink(ctx, name, callbackData)
	if err != nil {
		return IMQRSource{}, fmt.Errorf("%s share link: %w", name, err)
	}
	qr, err := qrcode.RenderCompact(link)
	if err != nil {
		return IMQRSource{}, fmt.Errorf("%s share link: %w", name, err)
	}
	return IMQRSource{Kind: IMQRShare, Platform: title, QR: qr, URI: link,
		Hint: "Scan in QQ to add the bot, then send it any message to pair this workspace."}, nil
}

// resolveSignalQR fetches signal-cli-rest-api's device-link QR (a PNG) and
// re-renders it for the terminal, like the legacy Signal panel.
func resolveSignalQR(deps IMQRDeps, name, title string) (IMQRSource, error) {
	baseURL := ""
	if deps.Extra != nil {
		baseURL = deps.Extra(name, "base_url")
	}
	png, err := deps.SignalQR(baseURL)
	if err != nil {
		return IMQRSource{}, fmt.Errorf("%s login QR: %w", name, err)
	}
	qr, err := qrcode.RenderFromPNG(png)
	if err != nil {
		return IMQRSource{}, fmt.Errorf("%s login QR: %w", name, err)
	}
	return IMQRSource{Kind: IMQRLogin, Platform: title, QR: qr,
		Hint: "Signal -> Settings -> Linked devices -> Link new device, then scan."}, nil
}

// imQRNotYet says what the platform still needs before it has a QR. It is a
// type so a caller can tell "not yet" from a real failure (the post-create
// auto-open retries it) and the shell can translate the template.
type imQRNotYet struct {
	platform, name string
}

func (e imQRNotYet) Error() string { return fmt.Sprintf(e.template(), e.name) }

// template is the English text with the adapter name as its only verb; the
// zh catalog keys on it.
func (e imQRNotYet) template() string {
	switch e.platform {
	case "qq":
		return "%s has no share link yet: start the adapter first (configured App ID + App Secret is all it needs)"
	case "signal":
		return "%s has no login QR yet: start the adapter (it needs the signal-cli REST API) first"
	case "whatsapp":
		// The adapter emits the link-device QR once whatsmeow is connected.
		return "%s is waiting for WhatsApp to emit the login QR - press q again in a moment"
	case "wechat":
		// A token-less wechat adapter never publishes a QR: the login is the
		// iLink QR `a` requests (S4#12).
		return "%s has no login QR: press a to scan one with WeChat"
	default:
		return "%s has no QR code yet: start the adapter and wait for it to log in"
	}
}

// imQRNotYetError says what the platform still needs before it has a QR.
func imQRNotYetError(platform, name string) error {
	return imQRNotYet{platform: platform, name: name}
}

// IsIMQRNotYet reports whether err is the resolver's "not yet" answer (also
// through wrapping): the post-create auto-open retries it, and a host that
// passes OnIMQR through can check it did so unwrapped.
func IsIMQRNotYet(err error) bool {
	var notYet imQRNotYet
	return errors.As(err, &notYet)
}

// imPlatformDisplayNames covers platforms without a setup recipe in
// imPlatformSpecs (added from the config file), so the QR title does not
// read "Whatsapp".
var imPlatformDisplayNames = map[string]string{
	"whatsapp": "WhatsApp",
}

// imPlatformTitle is the display name of a platform id, from the setup
// recipes (so "qq" is "QQ", "dingtalk" is "DingTalk"); unknown ids keep
// their spelling with a leading capital.
func imPlatformTitle(platform string) string {
	if title, ok := imPlatformDisplayNames[platform]; ok {
		return title
	}
	for _, spec := range imPlatformSpecs {
		if spec.ID == platform {
			return spec.Title
		}
	}
	if platform == "" {
		return "IM"
	}
	return strings.ToUpper(platform[:1]) + platform[1:]
}
