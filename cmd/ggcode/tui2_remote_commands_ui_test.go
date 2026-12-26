package main

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// The IM /model switch runs on the adapter goroutine; the switch mutates the
// config maps, the live session and the shell's widgets, all UI-thread state,
// so it must hop to the run loop when one is wired.
func TestRemoteModelSwitchHopsToTheRunLoop(t *testing.T) {
	cfg := &config.Config{
		Vendor: "acme", Endpoint: "ep1", Model: "m1",
		Vendors: map[string]config.VendorConfig{
			"acme": {Endpoints: map[string]config.EndpointConfig{
				"ep1": {BaseURL: "https://api.acme.test/v1", Models: []string{"m1", "m2"}},
			}},
		},
	}
	posted := 0
	var applied []string
	allowed := true
	h := newTUI2RemoteSlash(tui2RemoteSlashOptions{
		Config:          cfg,
		RemoteDangerous: &allowed,
		UIPost: func(fn func()) {
			posted++
			fn()
		},
		ApplyModelSwitch: func(vendor, endpoint, model string) error {
			applied = append(applied, vendor+"/"+endpoint+"/"+model)
			return nil
		},
	})
	out, ok := h.handle("/model m2", "ggcode03")
	if !ok {
		t.Fatalf("/model not handled: %q", out)
	}
	if posted != 1 {
		t.Fatalf("run-loop posts = %d, want exactly one for the switch (receipt %q)", posted, out)
	}
	if len(applied) != 1 || applied[0] != "acme/ep1/m2" {
		t.Fatalf("applied = %v, want [acme/ep1/m2] (receipt %q)", applied, out)
	}
	if !strings.Contains(out, "Switched to acme / ep1 / m2") {
		t.Fatalf("receipt = %q", out)
	}
	// /config only prints; it still runs on the run loop (it reads the same maps).
	out, ok = h.handle("/config", "ggcode03")
	if !ok || posted != 2 {
		t.Fatalf("/config handled=%v posts=%d out=%q", ok, posted, out)
	}
	// Without a run loop (hosts, tests) the switch runs inline.
	inline := newTUI2RemoteSlash(tui2RemoteSlashOptions{
		Config:           cfg,
		RemoteDangerous:  &allowed,
		ApplyModelSwitch: func(vendor, endpoint, model string) error { return nil },
	})
	if out, ok := inline.handle("/model m1", "ggcode03"); !ok || !strings.Contains(out, "Switched to") {
		t.Fatalf("inline switch handled=%v out=%q", ok, out)
	}
}
