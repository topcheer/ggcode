package main

import (
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/qrcode"
	"github.com/topcheer/ggcode/internal/tui2"
)

// nostrKeygenNotice is the legacy nostr panel's one-time message for a
// generated key (internal/tui/i18n_nostr.go); the zh catalog keys on it.
const nostrKeygenNotice = "Generated key for %s — save this nsec: %s"

// prepareOpenTUINostrKey applies the legacy nostr panel's create rules to the
// form input before anything is persisted (tui2-retirement S4#9): a blank
// private_key generates one (persisted as hex; the nsec is shown once
// afterwards), a pasted key is validated, and blank relays get the default
// trio. Non-nostr input passes through unchanged.
func prepareOpenTUINostrKey(in *tui2.IMAdapterConfigInfo) (tui2.IMSaveResult, error) {
	if in == nil || !strings.EqualFold(strings.TrimSpace(in.Platform), string(im.PlatformNostr)) {
		return tui2.IMSaveResult{}, nil
	}
	if in.Extra == nil {
		in.Extra = map[string]string{}
	}
	var result tui2.IMSaveResult
	if strings.TrimSpace(in.Extra["private_key"]) == "" {
		hexKey, nsec, npub, err := im.GenerateNostrKey()
		if err != nil {
			return tui2.IMSaveResult{}, err
		}
		in.Extra["private_key"] = hexKey
		qr, err := qrcode.RenderCompact("nostr:" + npub)
		if err != nil {
			return tui2.IMSaveResult{}, fmt.Errorf("render Nostr public key QR: %w", err)
		}
		// The QR encodes the npub link (what other clients scan), the dialog
		// shows the bare npub under it and the nsec in its notice, like the
		// legacy panel did.
		result = tui2.IMSaveResult{
			Notice: nostrKeygenNotice, NoticeArgs: []any{in.Name, nsec},
			QR: &tui2.IMQRSource{Kind: tui2.IMQRContact, Platform: "Nostr", QR: qr, URI: npub},
		}
	} else if err := im.ValidateNostrPrivateKey(in.Extra["private_key"]); err != nil {
		return tui2.IMSaveResult{}, fmt.Errorf("private_key: %w", err)
	}
	if strings.TrimSpace(in.Extra["relays"]) == "" {
		in.Extra["relays"] = strings.Join(im.NostrDefaultRelays, ",")
	}
	return result, nil
}

// nostrKeygenOpenTUIIMAdapter is the per-adapter "Generate Nostr keys" action:
// a configured nostr adapter without a key gets a generated one (and the
// default relays when blank), is restarted like a saved edit, and the result
// shows the npub QR with the one-time nsec (S4#9).
func nostrKeygenOpenTUIIMAdapter(d imSaveDeps, name string) (tui2.IMSaveResult, error) {
	if d.cfg == nil {
		return tui2.IMSaveResult{}, fmt.Errorf("config unavailable")
	}
	old, ok := d.cfg.GetIMAdapter(name)
	if !ok {
		return tui2.IMSaveResult{}, fmt.Errorf("adapter %q is not configured", name)
	}
	if !strings.EqualFold(strings.TrimSpace(old.Platform), string(im.PlatformNostr)) {
		return tui2.IMSaveResult{}, fmt.Errorf("adapter %q is not a Nostr adapter", name)
	}
	if imAdapterExtraString(d.cfg, name, "private_key") != "" {
		return tui2.IMSaveResult{}, fmt.Errorf("adapter %q already has a private key", name)
	}
	relays := imAdapterExtraString(d.cfg, name, "relays")
	in := tui2.IMAdapterConfigInfo{Name: name, Platform: string(im.PlatformNostr), Extra: map[string]string{"relays": relays}}
	result, err := prepareOpenTUINostrKey(&in)
	if err != nil {
		return tui2.IMSaveResult{}, err
	}
	if err := d.cfg.SetIMAdapterExtra(name, "private_key", in.Extra["private_key"]); err != nil {
		return tui2.IMSaveResult{}, err
	}
	if strings.TrimSpace(relays) == "" {
		if err := d.cfg.SetIMAdapterExtra(name, "relays", in.Extra["relays"]); err != nil {
			return tui2.IMSaveResult{}, err
		}
	}
	if d.mgr == nil {
		return result, nil
	}
	if imAdapterRunning(d.mgr, name) {
		d.mgr.StopAdapter(name)
	}
	var startErr error
	if old.Enabled && d.startNamed != nil {
		startErr = d.startNamed(name)
	}
	d.mgr.StartUnstartedOwnedAdapters()
	if startErr != nil {
		return result, fmt.Errorf("saved, but adapter failed to start: %w", startErr)
	}
	return result, nil
}
