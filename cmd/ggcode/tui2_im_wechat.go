package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
)

// wechatQRRequestOpenTUI is the shell's OnIMWechatQR: the QR image content
// iLink wants rendered first, the poll token second - the reverse of
// im.WechatRequestQRCode's (token, imgContent) order, which is why the wiring
// goes through a named function instead of returning positionally (a direct
// `return im.WechatRequestQRCode(...)` renders the token as the QR and polls
// with the image URL). The base URL is the selected adapter's extra, or the
// public host when there is none yet.
func wechatQRRequestOpenTUI(cfg *config.Config, name string) (qr string, token string, err error) {
	token, imgContent, err := im.WechatRequestQRCode(context.Background(), imAdapterExtraString(cfg, name, "base_url"))
	return imgContent, token, err
}

// wechatPollOpenTUI is the shell's OnIMWechatPoll: one status poll of the QR
// login, with the token the request issued, against the selected adapter's
// iLink base URL (the public host when there is none yet).
func wechatPollOpenTUI(cfg *config.Config, name, token string) (string, string, error) {
	return im.WechatPollQRCode(context.Background(), imAdapterExtraString(cfg, name, "base_url"), token)
}

// confirmOpenTUIWechatLogin persists the bot token a confirmed WeChat QR login
// returned (the legacy panel's saveWechatBotToken, S4#12). With no adapter
// selected it creates "wechat", else "wechat-2", "wechat-3", ...; a selected
// adapter gets the new token. Either way the adapter is started, a running one
// is stopped first so it reconnects with the new token (the IM form save's
// stop -> start pattern). Returns the adapter name used.
func confirmOpenTUIWechatLogin(d imSaveDeps, name, botToken string) (string, error) {
	if d.cfg == nil {
		return "", fmt.Errorf("config unavailable")
	}
	if name = strings.TrimSpace(name); name == "" {
		name = nextWechatAdapterName(d.cfg)
		if err := d.cfg.AddIMAdapter(name, config.IMAdapterConfig{
			Enabled:  true,
			Platform: string(im.PlatformWechat),
			Extra:    map[string]interface{}{"bot_token": botToken},
		}); err != nil {
			return "", err
		}
	} else if err := d.cfg.SetIMAdapterExtra(name, "bot_token", botToken); err != nil {
		return "", err
	}
	if d.mgr == nil {
		return name, nil
	}
	if imAdapterRunning(d.mgr, name) {
		d.mgr.StopAdapter(name)
	}
	if d.startNamed != nil {
		if err := d.startNamed(name); err != nil {
			return name, fmt.Errorf("saved, but adapter failed to start: %w", err)
		}
	}
	return name, nil
}

// imAdapterExtraString is a string Extra value of a configured adapter ("" when
// there is no such adapter or key); the WeChat QR login reads its base_url
// override through it.
func imAdapterExtraString(cfg *config.Config, name, key string) string {
	adapterCfg, ok := cfg.GetIMAdapter(strings.TrimSpace(name))
	if !ok {
		return ""
	}
	v, _ := adapterCfg.Extra[key].(string)
	return strings.TrimSpace(v)
}

// nextWechatAdapterName is the first free "wechat" / "wechat-N" key, the
// legacy panel's naming for a bot created from a QR login.
func nextWechatAdapterName(cfg *config.Config) string {
	if _, taken := cfg.GetIMAdapter(string(im.PlatformWechat)); !taken {
		return string(im.PlatformWechat)
	}
	for i := 2; ; i++ {
		name := fmt.Sprintf("wechat-%d", i)
		if _, taken := cfg.GetIMAdapter(name); !taken {
			return name
		}
	}
}
