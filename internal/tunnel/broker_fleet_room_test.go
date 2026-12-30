package tunnel

import (
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
)

// roomMetaOf decodes the first room_meta frame of msgs into a fresh value
// (json.Unmarshal keeps fields a frame leaves out, so a reused struct would
// carry the previous event's name / mode into the next one).
func roomMetaOf(t *testing.T, msgs []GatewayMessage) RoomMetaData {
	t.Helper()
	var meta RoomMetaData
	decodeFrame(t, mustFind(t, msgs, EventRoomMeta), &meta)
	return meta
}

// room_meta comes before the closing notice: the first frame of the kind
// must precede the first room_post.
func roomMetaLeads(msgs []GatewayMessage) bool {
	seenPost := false
	for _, m := range msgs {
		switch m.Type {
		case EventRoomPost:
			seenPost = true
		case EventRoomMeta:
			return !seenPost
		}
	}
	return false
}

// settle drains until two consecutive drains come back empty: the ack
// and the frames an action raises travel separate paths, so a wait on the
// ack can return while a room_meta is still in flight.
func settle(d *drainHelper) {
	for quiet := 0; quiet < 2; {
		if len(d.drain()) == 0 {
			quiet++
		} else {
			quiet = 0
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// postCursor reads a room_post frame's cursor.
func postCursor(t *testing.T, m GatewayMessage) int64 {
	t.Helper()
	var p struct {
		Cursor int64 `json:"cursor"`
	}
	decodeFrame(t, m, &p)
	return p.Cursor
}

// describe renders frames with their data (a failure message).
func describe(msgs []GatewayMessage) string {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		parts = append(parts, m.Type+" "+string(m.Data))
	}
	return strings.Join(parts, " | ")
}

// assertInvalid waits for the action's error frame, whatever else is in
// flight, and checks its message.
func assertInvalid(t *testing.T, d *drainHelper, want string) {
	t.Helper()
	var got []GatewayMessage
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		got = append(got, d.drain()...)
		for _, m := range got {
			if m.Type != EventError {
				continue
			}
			e := fleetErrorOf(t, []GatewayMessage{m})
			if e.Code != ErrCodeInvalidAction || !strings.Contains(e.Message, want) {
				t.Errorf("error = %+v, want %q", e, want)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no error frame within 3s (want %q), got %s", want, describe(got))
}

// room_mode from the phone (the Room mode switch and the rename box): on
// brings the Room host up beside home (the ack says so, room_meta on
// follows through the frames), name renames the Room, off closes it (the
// reset meta leads the frames, before the closing notice); neither field is
// an invalid action.
func TestFleetRoomModeAction(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t)
	fl.Build = func(peers.AgentSpec) (peers.Runner, error) { return &fleetTestRunner{}, nil }
	on, off := true, false

	b.sendAction(t, CmdRoomMode, RoomModeActionData{On: &on})
	msgs := waitFleetFrame(t, d, EventFleetAck)
	var ack FleetAckData
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdRoomMode || ack.Note != "room mode on" {
		t.Errorf("on ack = %+v", ack)
	}
	if !fl.RoomOn() || !fl.RoomActive() {
		t.Error("room mode is not on after the action")
	}
	if meta := roomMetaOf(t, msgs); meta != (peers.RoomMetaData{On: true}) {
		t.Errorf("room_meta after on = %+v", meta)
	}

	b.sendAction(t, CmdRoomMode, RoomModeActionData{Name: "  nova  "})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	ack = FleetAckData{}
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdRoomMode || ack.Note != "named nova" || fl.RoomName() != "nova" {
		t.Errorf("rename ack = %+v, name %q", ack, fl.RoomName())
	}
	if meta := roomMetaOf(t, msgs); meta != (peers.RoomMetaData{Name: "nova", On: true}) {
		t.Errorf("room_meta after the rename = %+v", meta)
	}

	b.sendAction(t, CmdRoomMode, RoomModeActionData{On: &off})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	ack = FleetAckData{}
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdRoomMode || ack.Note != "room closed" || fl.RoomOn() || fl.RoomActive() {
		t.Errorf("off ack = %+v (on %v, active %v)", ack, fl.RoomOn(), fl.RoomActive())
	}
	if meta := roomMetaOf(t, msgs); !meta.Reset || meta.Gen != 1 || meta.On || meta.Name != "" || meta.Floor < 1 {
		t.Errorf("room_meta after the close = %+v", meta)
	} else if notice := mustFind(t, msgs, EventRoomPost); postCursor(t, notice) <= meta.Floor {
		t.Errorf("the closing notice %s is not above the reset floor %d", notice.Data, meta.Floor)
	}
	// The reset meta comes before the closing notice, which is the first
	// message of the new log.
	if !roomMetaLeads(msgs) {
		t.Errorf("a room_post went before the reset meta: %s", typesOf(msgs))
	}
	notice := mustFind(t, msgs, EventRoomPost)
	if !strings.Contains(string(notice.Data), "Room mode is off") {
		t.Errorf("the closing notice did not reach the phone: %s", notice.Data)
	}

	// off again: nothing to close, the ack says so.
	settle(d)
	b.sendAction(t, CmdRoomMode, RoomModeActionData{On: &off})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	ack = FleetAckData{}
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Note != "room mode is off" {
		t.Errorf("off-again ack = %+v", ack)
	}
	settle(d)

	// Neither field: invalid. A name with a control character is refused.
	b.sendAction(t, CmdRoomMode, RoomModeActionData{})
	assertInvalid(t, d, "needs on or name")
	b.sendAction(t, CmdRoomMode, RoomModeActionData{Name: "a\x01b"})
	assertInvalid(t, d, "control characters")
}

// A host that cannot build agents refuses room_mode on with the fleet's
// words; the rename still works (it needs no runtime).
func TestFleetRoomModeWithoutBuilder(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t)
	on := true
	b.sendAction(t, CmdRoomMode, RoomModeActionData{On: &on})
	if e := fleetErrorOf(t, waitFleetFrame(t, d, EventError)); e.Code != ErrCodeInvalidAction || !strings.Contains(e.Message, "cannot build agents") {
		t.Errorf("no-builder error = %+v", e)
	}
	if fl.RoomOn() {
		t.Error("the switch must roll back when the host cannot be built")
	}
	d.drain()
	b.sendAction(t, CmdRoomMode, RoomModeActionData{Name: "nova"})
	var ack FleetAckData
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventFleetAck), EventFleetAck), &ack)
	if ack.Note != "named nova" || fl.RoomName() != "nova" {
		t.Errorf("rename without a builder: ack %+v, name %q", ack, fl.RoomName())
	}
}
