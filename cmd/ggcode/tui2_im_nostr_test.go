package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nbd-wtf/go-nostr/nip19"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/tui2"
)

func nostrConfigInfo(name, key, relays string) tui2.IMAdapterConfigInfo {
	return tui2.IMAdapterConfigInfo{
		Name: name, Platform: "nostr", Enabled: true, Workspace: "/tmp/ws",
		Extra: map[string]string{"private_key": key, "relays": relays},
	}
}

// A nostr adapter saved with a blank key gets a generated one, like the legacy
// panel's name-only create: the hex key and the default relays are persisted,
// the adapter is started, and the result carries the npub QR with the one-time
// nsec notice (tui2-retirement S4#9).
func TestSaveOpenTUIIMAdapterNostrBlankKeyGenerates(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	rt := newFakeIMSaveRuntime()
	d := imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws"}
	in := nostrConfigInfo("nostr-bot", "", "")

	result, err := saveOpenTUIIMAdapter(d, "", in)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "nostr-bot")
	key, _ := saved.Extra["private_key"].(string)
	if len(key) != 64 {
		t.Fatalf("persisted private_key = %q, want 64 hex chars", key)
	}
	if got := in.Extra["private_key"]; got != key {
		t.Fatalf("the form input carries %q, want the generated key %q", got, key)
	}
	if relays, _ := saved.Extra["relays"].(string); relays != strings.Join(im.NostrDefaultRelays, ",") {
		t.Fatalf("persisted relays = %q, want the default trio", relays)
	}
	if !saved.Enabled || saved.Platform != "nostr" {
		t.Fatalf("persisted adapter = %+v", saved)
	}
	if result.QR == nil || !strings.HasPrefix(result.QR.URI, "npub1") || strings.TrimSpace(result.QR.QR) == "" {
		t.Fatalf("result QR = %+v, want the rendered npub", result.QR)
	}
	if result.Notice != nostrKeygenNotice || len(result.NoticeArgs) != 2 || result.NoticeArgs[0] != "nostr-bot" {
		t.Fatalf("notice = %q %v", result.Notice, result.NoticeArgs)
	}
	nsec, _ := result.NoticeArgs[1].(string)
	if _, decoded, err := nip19.Decode(nsec); err != nil || decoded != key {
		t.Fatalf("nsec %q decodes to %v, %v; want the persisted key", nsec, decoded, err)
	}
	if rt.events[len(rt.events)-2] != "start:nostr-bot" && rt.events[len(rt.events)-1] != "start:nostr-bot" {
		t.Fatalf("events = %v, want the adapter started", rt.events)
	}
}

// A pasted key is validated and kept as typed (with the relays the user
// wrote); an invalid one is rejected before anything is persisted.
func TestSaveOpenTUIIMAdapterNostrPastedKey(t *testing.T) {
	valid, _, _, err := im.GenerateNostrKey()
	if err != nil {
		t.Fatal(err)
	}
	cfg, cfgPath := loadIMSaveTestConfig(t)
	in := nostrConfigInfo("nostr-bot", valid, "wss://relay.example.com")
	result, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg}, "", in)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if result.QR != nil || result.Notice != "" {
		t.Fatalf("a pasted key shows no QR/notice: %+v", result)
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "nostr-bot")
	if saved.Extra["private_key"] != valid || saved.Extra["relays"] != "wss://relay.example.com" {
		t.Fatalf("persisted = extra %v, want the pasted key and relays", saved.Extra)
	}

	bad := nostrConfigInfo("nostr-bad", "not-a-key", "")
	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg}, "", bad); err == nil || !strings.Contains(err.Error(), "private_key") {
		t.Fatalf("invalid key: err = %v, want a private_key error", err)
	}
	if _, ok := cfg.GetIMAdapter("nostr-bad"); ok {
		t.Fatal("an invalid key must be rejected before the adapter is persisted")
	}
	if _, ok := reloadIMSaveAdapter(t, cfgPath, "slack-team").Extra["private_key"]; ok {
		t.Fatal("the rejection must not touch other adapters")
	}
}

// A second save of the same adapter does not regenerate the key: an edit
// through the form carries the stored key for the secret it does not echo,
// so the persisted key stays the one the first save generated and no QR / nsec
// notice is produced a second time (#6221 follow-up).
func TestSaveOpenTUIIMAdapterNostrEditKeepsTheGeneratedKey(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	in := nostrConfigInfo("nostr-bot", "", "")
	if _, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg}, "", in); err != nil {
		t.Fatalf("create: %v", err)
	}
	key := in.Extra["private_key"]
	if len(key) != 64 {
		t.Fatalf("precondition: the create must have generated a key, got %q", key)
	}
	edit := nostrConfigInfo("nostr-bot", key, "wss://relay.example.com")
	result, err := saveOpenTUIIMAdapter(imSaveDeps{cfg: cfg}, "nostr-bot", edit)
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if result.QR != nil || result.Notice != "" || result.NoticeArgs != nil {
		t.Fatalf("an edit of a keyed adapter must not regenerate: %+v", result)
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "nostr-bot")
	if saved.Extra["private_key"] != key {
		t.Fatalf("the edit changed the key: %q, want the generated %q", saved.Extra["private_key"], key)
	}
	if saved.Extra["relays"] != "wss://relay.example.com" {
		t.Fatalf("the edit's relays were not saved: %+v", saved.Extra)
	}
}

// The per-adapter "Generate Nostr keys" action fills in a key for a key-less
// nostr adapter, restarts it like a saved edit and reports the result; a
// second call, a non-nostr adapter and an unknown name are refused.
func TestNostrKeygenOpenTUIIMAdapter(t *testing.T) {
	cfg, cfgPath := loadIMSaveTestConfig(t)
	if err := cfg.AddIMAdapter("nostr-bot", config.IMAdapterConfig{Enabled: true, Platform: "nostr"}); err != nil {
		t.Fatal(err)
	}
	rt := newFakeIMSaveRuntime("nostr-bot")
	d := imSaveDeps{cfg: cfg, mgr: rt, startNamed: rt.startRecorder(), workingDir: "/tmp/ws"}

	result, err := nostrKeygenOpenTUIIMAdapter(d, "nostr-bot")
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	if result.QR == nil || result.Notice != nostrKeygenNotice {
		t.Fatalf("result = %+v, want the npub QR and the notice", result)
	}
	saved := reloadIMSaveAdapter(t, cfgPath, "nostr-bot")
	key, _ := saved.Extra["private_key"].(string)
	if len(key) != 64 {
		t.Fatalf("persisted private_key = %q", key)
	}
	if relays, _ := saved.Extra["relays"].(string); relays != strings.Join(im.NostrDefaultRelays, ",") {
		t.Fatalf("persisted relays = %q, want the default trio for a blank value", relays)
	}
	if !reflect.DeepEqual([]string{"stop:nostr-bot", "start:nostr-bot", "start-unstarted"}, eventsFrom(rt, "stop:nostr-bot")) {
		t.Fatalf("events = %v, want stop -> start -> revive", rt.events)
	}

	if _, err := nostrKeygenOpenTUIIMAdapter(d, "nostr-bot"); err == nil || !strings.Contains(err.Error(), "already has a private key") {
		t.Fatalf("second keygen: err = %v, want already has a private key", err)
	}
	if _, err := nostrKeygenOpenTUIIMAdapter(d, "slack-team"); err == nil || !strings.Contains(err.Error(), "not a Nostr adapter") {
		t.Fatalf("non-nostr: err = %v", err)
	}
	if _, err := nostrKeygenOpenTUIIMAdapter(d, "ghost"); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("unknown adapter: err = %v", err)
	}
	if saved := reloadIMSaveAdapter(t, cfgPath, "nostr-bot"); saved.Extra["private_key"] != key {
		t.Fatal("the refused calls must not change the key")
	}
}

// eventsFrom returns the recorded events from the first occurrence of first on.
func eventsFrom(rt *fakeIMSaveRuntime, first string) []string {
	for i, ev := range rt.events {
		if ev == first {
			return append([]string(nil), rt.events[i:]...)
		}
	}
	return nil
}
