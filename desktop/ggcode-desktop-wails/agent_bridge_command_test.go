package main

// Room composer commands (room view audit 2026-12-28): a slash typed in the
// desktop's Room composer never reaches the Room as a human post - /room and
// its forms run on the fleet, every other slash on the home runtime (the
// command fn), and the `command` action reports whether the UI must open the
// home chat where the answer appears. The room_mode action (the Room view's
// toggle) used to be unknown to the bridge.

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFleetComposerSlashRunsOnHostNotTheRoom(t *testing.T) {
	rig := newRig(t, t.TempDir())
	rig.addHome(t.TempDir())
	rig.attach()
	var ran []string
	rig.app.fleet.SetCommandFn(func(text string) (bool, error) {
		ran = append(ran, text)
		return true, nil
	})

	// A process command runs on the home runtime and asks for its chat.
	reply, err := rig.app.FleetAction("command", `{"text":"/model"}`)
	if err != nil {
		t.Fatalf("command /model: %v", err)
	}
	var ack struct {
		Result struct {
			OpenHome bool `json:"open_home"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(reply), &ack); err != nil {
		t.Fatalf("ack %q: %v", reply, err)
	}
	if !ack.Result.OpenHome || len(ran) != 1 || ran[0] != "/model" {
		t.Fatalf("/model: ran=%v open_home=%v", ran, ack.Result.OpenHome)
	}

	// /room turns the mode on, /room close off; neither posts to the Room.
	if err := rig.app.FleetPost("/room", ""); err != nil {
		t.Fatalf("/room: %v", err)
	}
	if !rig.fleet.RoomActive() {
		t.Fatal("/room must turn Room mode on")
	}
	if err := rig.app.FleetPost("/room close", ""); err != nil {
		t.Fatalf("/room close: %v", err)
	}
	if rig.fleet.RoomActive() {
		t.Fatal("/room close must turn Room mode off")
	}
	if _, err := rig.app.FleetAction("room_mode", `{"on":true}`); err != nil {
		t.Fatalf("room_mode action: %v", err)
	}
	if !rig.fleet.RoomActive() {
		t.Fatal("the room_mode action must turn Room mode on")
	}
	for _, m := range rig.fleet.Room().Messages() {
		if strings.HasPrefix(m.Text, "/") {
			t.Fatalf("a slash reached the Room as a post: %+v", m)
		}
	}

	// The fleet's agent commands are terminal-only here: refused, with a hint.
	if _, err := rig.app.FleetAction("command", `{"text":"/agent spawn x"}`); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatalf("/agent spawn must be refused with a hint, got %v", err)
	}
	// Without a runtime to run on, a slash fails instead of being posted.
	rig.app.fleet.SetCommandFn(nil)
	if err := rig.app.FleetPost("/effort", ""); err == nil {
		t.Fatal("/effort without the home runtime must fail")
	}
	for _, m := range rig.fleet.Room().Messages() {
		if m.Text == "/effort" {
			t.Fatalf("/effort was posted to the Room")
		}
	}
}
