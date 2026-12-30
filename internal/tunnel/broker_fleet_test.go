//go:build !integration

package tunnel

// Broker-side tests of the Room on the phone (peer-agents tasks.md #19, US8):
// Room post from a paired client, panel open / reply / back, a per-agent
// approval card, the session picker's search, the push filtering and the
// cursor replay - against a real *peers.Fleet behind the broker's FleetSource.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
)

// fleetTestRunner is a peers.Runner that records what it was asked; busy is
// what the fleet reads to decide a close needs force.
type fleetTestRunner struct {
	mu        sync.Mutex
	submitted []string
	busy      bool
}

func (r *fleetTestRunner) Submit(text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.submitted = append(r.submitted, text)
	return nil
}

func (r *fleetTestRunner) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.busy
}

func (r *fleetTestRunner) Cancel() error { return nil }
func (r *fleetTestRunner) Close() error  { return nil }

func (r *fleetTestRunner) setBusy(v bool) {
	r.mu.Lock()
	r.busy = v
	r.mu.Unlock()
}

func (r *fleetTestRunner) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.submitted...)
}

// fleetWithApprovals is the real fleet plus the host's per-agent approval seam
// (a recording one), the way the host will inject it.
type fleetWithApprovals struct {
	*peers.Fleet
	mu        sync.Mutex
	resolved  []string
	refuseAll bool
}

func (f *fleetWithApprovals) ResolveApproval(agent, id string, decision string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuseAll {
		return false
	}
	f.resolved = append(f.resolved, agent+":"+id+":"+decision)
	return true
}

func (f *fleetWithApprovals) resolutions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.resolved...)
}

// newFleetBroker is a broker over a real fleet with the given agents, the
// fleet's sink feeding the broker (as the host does), the fleet as the
// broker's source and an approval resolver. The phone has opted in to the
// Room (a fleet_resume, its replay drained): the fleet's frames flow.
func newFleetBroker(t *testing.T, agents ...string) (*Broker, *drainHelper, *fleetWithApprovals, map[string]*fleetTestRunner) {
	t.Helper()
	b, d := newBrokerForTest()
	t.Cleanup(b.Stop)
	fl, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir(), TalkGuard: 6})
	if err != nil {
		t.Fatal(err)
	}
	src := &fleetWithApprovals{Fleet: fl}
	runners := map[string]*fleetTestRunner{}
	for _, name := range agents {
		r := &fleetTestRunner{}
		if err := fl.Add(&peers.Agent{Name: name, Role: "dev", Workspace: "/ws/" + name, Status: peers.StatusIdle}, r); err != nil {
			t.Fatal(err)
		}
		runners[name] = r
	}
	fl.SetEventSink(func(ev peers.FleetEvent) { b.PushFleetFrame(ev) })
	b.SetFleetSource(src)
	b.SetFleetApprovalResolver(src)
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{})
	d.drain()
	return b, d, src, runners
}

// sendAction injects one client action the way the relay read loop would.
func (b *Broker) sendAction(t *testing.T, typ string, data any) {
	t.Helper()
	b.dispatchInbound(GatewayMessage{Type: typ, Data: mustMarshalJSON(data)})
}

func mustFind(t *testing.T, msgs []GatewayMessage, typ string) GatewayMessage {
	t.Helper()
	for _, m := range msgs {
		if m.Type == typ {
			return m
		}
	}
	t.Fatalf("no %s frame in %s", typ, typesOf(msgs))
	return GatewayMessage{}
}

func findAll(msgs []GatewayMessage, typ string) []GatewayMessage {
	var out []GatewayMessage
	for _, m := range msgs {
		if m.Type == typ {
			out = append(out, m)
		}
	}
	return out
}

func countType(msgs []GatewayMessage, typ string) int { return len(findAll(msgs, typ)) }

func typesOf(msgs []GatewayMessage) string {
	parts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		parts = append(parts, m.Type)
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func decodeFrame(t *testing.T, m GatewayMessage, v any) {
	t.Helper()
	if err := json.Unmarshal(m.Data, v); err != nil {
		t.Fatalf("%s data: %v (%s)", m.Type, err, m.Data)
	}
}

// frameCursor reads the cursor the broker spliced into a frame's data.
func frameCursor(t *testing.T, m GatewayMessage) int64 {
	t.Helper()
	var data map[string]json.RawMessage
	decodeFrame(t, m, &data)
	raw, ok := data["cursor"]
	if !ok {
		t.Fatalf("%s frame carries no cursor: %s", m.Type, m.Data)
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func frameHasAt(t *testing.T, m GatewayMessage) {
	t.Helper()
	var data map[string]json.RawMessage
	decodeFrame(t, m, &data)
	raw, ok := data["at"]
	if !ok {
		t.Fatalf("%s frame carries no time: %s", m.Type, m.Data)
	}
	var at string
	if json.Unmarshal(raw, &at) != nil || at == "" {
		t.Fatalf("%s frame time = %s", m.Type, raw)
	}
}

// waitFor drains until a frame of the type arrived (the async actions).
func waitFleetFrame(t *testing.T, d *drainHelper, typ string) []GatewayMessage {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var got []GatewayMessage
	for time.Now().Before(deadline) {
		got = append(got, d.drain()...)
		if countType(got, typ) > 0 {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no %s frame within 3s, got %s", typ, typesOf(got))
	return nil
}

func fleetErrorOf(t *testing.T, msgs []GatewayMessage) ErrorData {
	t.Helper()
	var e ErrorData
	decodeFrame(t, mustFind(t, msgs, EventError), &e)
	return e
}

// 钉测(room view audit 2026-12-28): a slash typed in the phone's Room composer
// is a command for the host, never a prompt for the Room host LLM - with the
// host's runner installed the action runs it and only acks.
func TestFleetRoomPostSlashRunsTheHostCommand(t *testing.T) {
	b, d, fl, runners := newFleetBroker(t, "alice")
	var mu sync.Mutex
	var ran []string
	b.SetFleetCommandFn(func(text string) error {
		mu.Lock()
		ran = append(ran, text)
		mu.Unlock()
		return nil
	})
	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: "/webui"})
	msgs := waitFleetFrame(t, d, EventFleetAck)
	var ad FleetAckData
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ad)
	if ad.Action != CmdRoomPost {
		t.Errorf("ack = %+v", ad)
	}
	for _, m := range msgs {
		if m.Type == EventRoomPost {
			t.Fatalf("a slash must not be posted to the Room, got %s", m.Type)
		}
	}
	if got := fl.Room().Messages(); len(got) != 0 {
		t.Fatalf("the Room log must stay empty of the command, got %+v", got)
	}
	mu.Lock()
	got := append([]string(nil), ran...)
	mu.Unlock()
	if len(got) != 1 || got[0] != "/webui" {
		t.Errorf("the host runner got %v, want [/webui]", got)
	}
	if got := runners["alice"].texts(); len(got) != 0 {
		t.Errorf("no agent may be woken by a slash: %q", got)
	}
	// Without a runner the slash is posted as text, as before.
	b.SetFleetCommandFn(nil)
	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: "/legacy"})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	mustFind(t, msgs, EventRoomPost) // fails the test when the slash was not posted
}

// 钉测(#19):a Room post from a paired phone reaches the Room as the human -
// addressed through the Room's own routing so the @mention wakes that agent
// only - and the ack names the cursor the message got.
func TestFleetRoomPostReachesRoomAsHuman(t *testing.T) {
	b, d, fl, runners := newFleetBroker(t, "alice", "bob")

	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: "  please review the login flow ", Agent: "alice"})
	msgs := d.drain()
	post := mustFind(t, msgs, EventRoomPost)
	if post.StreamID != "room" {
		t.Errorf("room_post stream id = %q, want room", post.StreamID)
	}
	var pd RoomPostData
	decodeFrame(t, post, &pd)
	if pd.From != peers.Human || pd.Kind != peers.KindPost {
		t.Errorf("room_post from %q kind %q, want a human post", pd.From, pd.Kind)
	}
	if pd.Text != "@alice please review the login flow" || len(pd.Mentions) != 1 || pd.Mentions[0] != "alice" {
		t.Errorf("room_post text %q mentions %v, want an @alice mention", pd.Text, pd.Mentions)
	}
	if got := frameCursor(t, post); got != 1 {
		t.Errorf("room_post cursor = %d, want 1", got)
	}
	frameHasAt(t, post)
	ack := mustFind(t, msgs, EventFleetAck)
	var ad FleetAckData
	decodeFrame(t, ack, &ad)
	if ad.Action != CmdRoomPost || ad.Agent != "alice" || ad.Cursor != 1 {
		t.Errorf("room_post ack = %+v", ad)
	}
	// The mention woke alice (with the Room digest), nobody else.
	alice := runners["alice"].texts()
	if len(alice) != 1 || !strings.Contains(alice[0], "please review the login flow") {
		t.Errorf("alice was not woken with the post: %q", alice)
	}
	if got := runners["bob"].texts(); len(got) != 0 {
		t.Errorf("bob was woken by a post that does not mention him: %q", got)
	}
	if msgs := fl.Room().Messages(); len(msgs) != 1 || msgs[0].From != peers.Human {
		t.Errorf("Room log = %+v, want one human message", msgs)
	}

	// A bare post is the human talking to the Room (the first agent routes it
	// while there is no Room agent); the text stays as typed.
	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: "hi all"})
	msgs = d.drain()
	decodeFrame(t, mustFind(t, msgs, EventRoomPost), &pd)
	if pd.Text != "hi all" || pd.From != peers.Human {
		t.Errorf("bare room_post = %+v", pd)
	}
	if frameCursor(t, mustFind(t, msgs, EventRoomPost)) != 2 {
		t.Errorf("second post cursor = %d", frameCursor(t, mustFind(t, msgs, EventRoomPost)))
	}

	// Refusals never reach the Room.
	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: "hey", Agent: "carol"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeUnknownAgent || e.Agent != "carol" {
		t.Errorf("unknown agent error = %+v", e)
	}
	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: "   "})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeInvalidAction {
		t.Errorf("empty text error = %+v", e)
	}
	b.sendAction(t, CmdRoomPost, RoomPostActionData{Text: strings.Repeat("x", maxRoomPostRunes+1)})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeInvalidAction || !strings.Contains(e.Message, "too long") {
		t.Errorf("oversized text error = %+v", e)
	}
	if got := len(fl.Room().Messages()); got != 2 {
		t.Errorf("Room log has %d messages after the refusals, want 2", got)
	}
}

// 钉测(#19):panel open / reply / back. fleet_focus(agent) switches the panel
// to that agent: the focus event, then that agent's transcript page, then its
// live text; a prompt goes to that agent only; fleet_focus("") (or "room") is
// the back button.
func TestFleetPanelOpenReplyBack(t *testing.T) {
	b, d, fl, runners := newFleetBroker(t, "alice", "bob")
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "alice line one"})
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "alice line two"})
	fl.RecordStream("bob", provider.StreamEvent{Type: provider.StreamEventText, Text: "bob line one"})
	d.drain() // the live agent_text frames

	b.sendAction(t, CmdFleetFocus, FleetFocusActionData{Agent: "alice"})
	msgs := d.drain()
	focus := mustFind(t, msgs, EventFleetFocus)
	if focus.StreamID != "focus" {
		t.Errorf("fleet_focus stream id = %q", focus.StreamID)
	}
	var fd FleetFocusData
	decodeFrame(t, focus, &fd)
	if fd.Agent != "alice" {
		t.Errorf("fleet_focus agent = %q", fd.Agent)
	}
	if got := fl.Focus(); got != "alice" {
		t.Errorf("fleet focus = %q, want alice", got)
	}
	texts := findAll(msgs, EventAgentText)
	if len(texts) != 2 {
		t.Fatalf("panel page = %d agent_text frames, want alice's two: %s", len(texts), typesOf(msgs))
	}
	var last string
	for _, m := range texts {
		if m.StreamID != "alice" {
			t.Errorf("panel page frame for %q, want alice only", m.StreamID)
		}
		var td AgentTextData
		decodeFrame(t, m, &td)
		last = td.Text
		frameCursor(t, m)
	}
	if last != "alice line two" {
		t.Errorf("panel page order: last item %q, want alice line two", last)
	}
	ack := mustFind(t, msgs, EventFleetAck)
	var ad FleetAckData
	decodeFrame(t, ack, &ad)
	if ad.Action != CmdFleetFocus || ad.Agent != "alice" {
		t.Errorf("fleet_focus ack = %+v", ad)
	}

	// The Reply box is bound to the agent: bob gets the text verbatim, alice
	// does not, and the phone's optimistic id is acknowledged.
	b.sendAction(t, CmdPrompt, PromptActionData{Agent: "bob", Text: "fix the login bug", MessageID: "user-123"})
	msgs = d.drain()
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ad)
	if ad.Action != CmdPrompt || ad.Agent != "bob" {
		t.Errorf("prompt ack = %+v", ad)
	}
	var sd AckData
	decodeFrame(t, mustFind(t, msgs, EventServerAck), &sd)
	if sd.MessageID != "user-123" {
		t.Errorf("server ack = %+v", sd)
	}
	if got := runners["bob"].texts(); len(got) != 1 || got[0] != "fix the login bug" {
		t.Errorf("bob got %q, want the prompt verbatim", got)
	}
	if got := runners["alice"].texts(); len(got) != 0 {
		t.Errorf("alice got %q from a prompt bound to bob", got)
	}
	if got := len(fl.Room().Messages()); got != 0 {
		t.Errorf("a panel prompt went through the Room (%d messages); it must be direct", got)
	}

	// Back to the Room: no panel page follows.
	b.sendAction(t, CmdFleetFocus, FleetFocusActionData{Agent: ""})
	msgs = d.drain()
	decodeFrame(t, mustFind(t, msgs, EventFleetFocus), &fd)
	if fd.Agent != "" {
		t.Errorf("fleet_focus back = %q, want the Room", fd.Agent)
	}
	if got := fl.Focus(); got != "" {
		t.Errorf("fleet focus after back = %q", got)
	}
	if countType(msgs, EventAgentText) != 0 {
		t.Errorf("back to the Room sent a panel page: %s", typesOf(msgs))
	}
	b.sendAction(t, CmdFleetFocus, FleetFocusActionData{Agent: "room"})
	msgs = d.drain()
	// "room" is the Room view: the ack says so, and the focus event is not
	// repeated because the focus did not change.
	ad = FleetAckData{}
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ad)
	if ad.Action != CmdFleetFocus || ad.Agent != "" || countType(msgs, EventFleetFocus) != 0 {
		t.Errorf(`fleet_focus "room" = %s ack %+v, want the Room view without a new frame`, typesOf(msgs), ad)
	}

	// Unknown agents are refused and nothing is sent to anyone.
	b.sendAction(t, CmdFleetFocus, FleetFocusActionData{Agent: "carol"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeUnknownAgent || e.Agent != "carol" {
		t.Errorf("focus unknown agent error = %+v", e)
	}
	b.sendAction(t, CmdPrompt, PromptActionData{Agent: "carol", Text: "hi"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeUnknownAgent {
		t.Errorf("prompt unknown agent error = %+v", e)
	}
	b.sendAction(t, CmdPrompt, PromptActionData{Agent: "alice", Text: "  "})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeInvalidAction {
		t.Errorf("empty prompt error = %+v", e)
	}
	for name, r := range runners {
		if name == "bob" {
			continue
		}
		if got := r.texts(); len(got) != 0 {
			t.Errorf("%s got %q from a refused prompt", name, got)
		}
	}
}

// 钉测(#19):an approval card. A pending approval of agent X is delivered as
// agent_approval with agent X (and takes the push path); the phone's decision
// is applied to X's approval only - an id that belongs to another agent is
// refused before the host is asked - and the resolved card is dismissed.
func TestFleetApprovalCardIsPerAgent(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t, "alice", "bob")

	b.PushAgentApproval("alice", "ap-1", "bash", "rm -rf   tmp\nnext line")
	msgs := d.drain()
	card := mustFind(t, msgs, EventAgentApproval)
	if card.StreamID != "alice" || card.EventID == "" {
		t.Errorf("agent_approval stream id = %q event id %q, want alice and a replayable id", card.StreamID, card.EventID)
	}
	var ad AgentApprovalData
	decodeFrame(t, card, &ad)
	if ad.Agent != "alice" || ad.ID != "ap-1" || ad.ToolName != "bash" || ad.Input != "rm -rf   tmp\nnext line" || ad.Resolved {
		t.Errorf("agent_approval card = %+v", ad)
	}
	n := mustFind(t, msgs, EventNotification)
	var nd NotificationData
	decodeFrame(t, n, &nd)
	if nd.Kind != NotifyApproval || nd.Agent != "alice" || nd.ID != "ap-1" || nd.Text != "bash rm -rf tmp next line" {
		t.Errorf("approval notification = %+v", nd)
	}

	// bob's phone decides alice's card: refused, the host is not asked.
	b.sendAction(t, CmdApprove, ApprovalActionData{Agent: "bob", ID: "ap-1"})
	msgs = d.drain()
	if e := fleetErrorOf(t, msgs); e.Code != ErrCodeNotPending || e.Agent != "bob" || !strings.Contains(e.Message, "alice") {
		t.Errorf("mismatched approval error = %+v", e)
	}
	if countType(msgs, EventFleetAck) != 0 || len(fl.resolutions()) != 0 {
		t.Errorf("a mismatched decision reached the host: acks %d, resolutions %q", countType(msgs, EventFleetAck), fl.resolutions())
	}

	// alice's own decision: applied to alice's approval.
	b.sendAction(t, CmdReject, ApprovalActionData{Agent: "alice", ID: "ap-1"})
	msgs = d.drain()
	var ack FleetAckData
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdReject || ack.Agent != "alice" || ack.ID != "ap-1" {
		t.Errorf("reject ack = %+v", ack)
	}
	if got := fl.resolutions(); len(got) != 1 || got[0] != "alice:ap-1:deny" {
		t.Errorf("resolver got %q, want alice:ap-1:deny", got)
	}
	// approve is allow.
	b.sendAction(t, CmdApprove, ApprovalActionData{Agent: "alice", ID: "ap-1"})
	if got := fl.resolutions(); len(got) != 2 || got[1] != "alice:ap-1:allow" {
		t.Errorf("resolver got %q, want the allow decision second", got)
	}

	// The resolution frame dismisses the card without a notification.
	b.PushAgentApprovalResolved("alice", "ap-1", DecisionDeny)
	msgs = d.drain()
	decodeFrame(t, mustFind(t, msgs, EventAgentApproval), &ad)
	if !ad.Resolved || ad.Decision != DecisionDeny || ad.Agent != "alice" {
		t.Errorf("resolved card = %+v", ad)
	}
	if countType(msgs, EventNotification) != 0 {
		t.Errorf("a resolution is not a push: %s", typesOf(msgs))
	}

	// The host's resolver says there is no such pending approval.
	fl.mu.Lock()
	fl.refuseAll = true
	fl.mu.Unlock()
	b.sendAction(t, CmdApprove, ApprovalActionData{Agent: "bob", ID: "ap-404"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeNotPending || e.Agent != "bob" {
		t.Errorf("unknown approval error = %+v", e)
	}
	b.sendAction(t, CmdApprove, ApprovalActionData{Agent: "bob", ID: ""})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeInvalidAction {
		t.Errorf("missing id error = %+v", e)
	}
	b.sendAction(t, CmdApprove, ApprovalActionData{Agent: "carol", ID: "ap-1"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeUnknownAgent {
		t.Errorf("unknown agent error = %+v", e)
	}
}

// 钉测(#19):without the host's resolver only the home agent is reachable - its
// dialog is the host's legacy approval_request / approval_response path, and
// the legacy request takes the push path named after the home agent.
func TestFleetApprovalLegacyHomePath(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t, "alice")
	home := &fleetTestRunner{}
	if err := fl.Add(&peers.Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: peers.StatusIdle}, home); err != nil {
		t.Fatal(err)
	}
	d.drain() // the spawn / status frames of the roster change (the broker learns the home agent)
	b.SetFleetApprovalResolver(nil)

	var hostMu sync.Mutex
	var host []GatewayMessage
	b.OnCommand(func(cmd GatewayMessage) {
		hostMu.Lock()
		host = append(host, cmd)
		hostMu.Unlock()
	})

	b.PushApprovalRequest("ap-9", "bash", "ls -la\n")
	msgs := d.drain()
	mustFind(t, msgs, EventApprovalRequest)
	var nd NotificationData
	decodeFrame(t, mustFind(t, msgs, EventNotification), &nd)
	if nd.Kind != NotifyApproval || nd.Agent != "home" || nd.ID != "ap-9" || nd.Text != "bash ls -la" {
		t.Errorf("legacy approval notification = %+v", nd)
	}

	b.sendAction(t, CmdReject, ApprovalActionData{Agent: "home", ID: "ap-9"})
	msgs = d.drain()
	var ack FleetAckData
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdReject || ack.Agent != "home" || ack.ID != "ap-9" {
		t.Errorf("legacy reject ack = %+v", ack)
	}
	hostMu.Lock()
	got := append([]GatewayMessage(nil), host...)
	hostMu.Unlock()
	if len(got) != 1 || got[0].Type != CmdApprovalResponse {
		t.Fatalf("host got %s, want one approval_response", typesOf(got))
	}
	var ar ApprovalResponseData
	decodeFrame(t, got[0], &ar)
	if ar.ID != "ap-9" || ar.Decision != DecisionDeny {
		t.Errorf("legacy approval_response = %+v", ar)
	}

	// Another agent's dialog is not reachable without the resolver.
	b.sendAction(t, CmdApprove, ApprovalActionData{Agent: "alice", ID: "ap-9"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeFeatureUnavailable || e.Agent != "alice" {
		t.Errorf("unreachable approval error = %+v", e)
	}
}

// fakeSessionLister is the session store behind the spawn sheet's picker.
type fakeSessionLister struct {
	sessions   []*session.Session
	transcript map[string][]string // session id -> words of its transcript
	snippets   map[string]string
	queries    []string
}

func (l *fakeSessionLister) List() ([]*session.Session, error) { return l.sessions, nil }

func (l *fakeSessionLister) SearchSessions(query string, maxResults int) ([]session.SearchResult, error) {
	l.queries = append(l.queries, query)
	var out []session.SearchResult
	for _, s := range l.sessions {
		words := strings.ToLower(strings.Join(l.transcript[s.ID], " "))
		hit := true
		for _, k := range strings.Fields(strings.ToLower(query)) {
			if !strings.Contains(words, k) {
				hit = false
			}
		}
		if hit && len(l.transcript[s.ID]) > 0 {
			out = append(out, session.SearchResult{SessionID: s.ID, Title: s.Title})
		}
	}
	return out, nil
}

func (l *fakeSessionLister) RecentMessages(id string, n int) []session.RecentMessage {
	if s, ok := l.snippets[id]; ok {
		return []session.RecentMessage{{Role: "assistant", Content: "ignored"}, {Role: "user", Content: s}}
	}
	return nil
}

// 钉测(#19):the session picker. session_search returns the persisted sessions
// of every workspace that match the keyword (title hits first, then transcript
// hits, newest first inside a tier), hides child runs, filters by workspace
// and answers with session_search_result.
func TestFleetSessionSearchReturnsKeywordMatches(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	l := &fakeSessionLister{
		sessions: []*session.Session{
			{ID: "s1", Title: "Login flow refactor", Workspace: "/ws/app", UpdatedAt: base.Add(3 * time.Hour)},
			{ID: "s2", Title: "Fix parser crash", Workspace: "/ws/lib", UpdatedAt: base.Add(1 * time.Hour)},
			{ID: "s3", Title: "Parser cleanup", Workspace: "/ws/lib", UpdatedAt: base.Add(2 * time.Hour)},
			{ID: "sa-1", ParentSessionID: "s1", Title: "parser sub-agent", Workspace: "/ws/app", UpdatedAt: base.Add(4 * time.Hour)},
			{ID: "s4", Title: "Docs", Workspace: "/ws/docs", UpdatedAt: base.Add(30 * time.Minute)},
		},
		transcript: map[string][]string{"s4": []string{"the login page screenshot"}},
		snippets:   map[string]string{"s1": "refactor the login flow\nproperly", "s2": "fix the crash"},
	}
	b.SetFleetSessionLister(l)

	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "parser"})
	var res SessionSearchResultData
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.Query != "parser" || res.Count != 2 || len(res.Sessions) != 2 {
		t.Fatalf("parser search = %+v", res)
	}
	if res.Sessions[0].SessionID != "s3" || res.Sessions[1].SessionID != "s2" {
		t.Errorf("parser search order = %+v, want s3 (newest title hit) then s2", res.Sessions)
	}
	if res.Sessions[1].Snippet != "fix the crash" || res.Sessions[1].Workspace != "/ws/lib" {
		t.Errorf("row = %+v", res.Sessions[1])
	}
	if !res.Sessions[0].Updated.Equal(base.Add(2 * time.Hour)) {
		t.Errorf("row updated = %v", res.Sessions[0].Updated)
	}

	// A transcript hit ranks after title hits; the child run never shows.
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "login"})
	res = SessionSearchResultData{}
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.Query != "login" || res.Count != 2 || res.Sessions[0].SessionID != "s1" || res.Sessions[1].SessionID != "s4" {
		t.Errorf("login search = %+v, want the title hit s1 then the transcript hit s4", res)
	}
	for _, row := range res.Sessions {
		if row.SessionID == "sa-1" {
			t.Errorf("child run leaked into the picker: %+v", row)
		}
	}

	// No query lists the most recent sessions; workspace filters; limit caps.
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Limit: 2})
	res = SessionSearchResultData{}
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.Query != "" || res.Count != 2 || res.Sessions[0].SessionID != "s1" || res.Sessions[1].SessionID != "s3" {
		t.Errorf("recent search = %+v, want s1, s3", res)
	}
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Workspace: "LIB"})
	res = SessionSearchResultData{}
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.Count != 2 || res.Sessions[0].SessionID != "s3" || res.Sessions[1].SessionID != "s2" {
		t.Errorf("workspace search = %+v, want s3, s2", res)
	}
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "nothing-matches"})
	res = SessionSearchResultData{}
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.Count != 0 || res.Sessions == nil {
		t.Errorf("empty search = %+v, want an empty list", res)
	}

	// Without a lister the search is refused.
	b.SetFleetSessionLister(nil)
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "parser"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeFeatureUnavailable {
		t.Errorf("no lister error = %+v", e)
	}
}

// 钉测(#19):the push path is filtered. A mention of the human, an urgent post
// and an approval produce one notification each, named after the agent; a
// plain agent post, the human's own post, a system row and agent text do not.
// A run that had a tool open ends with one "done" notification carrying the
// agent's last line - not while it still works.
func TestFleetPushFiltering(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t, "alice", "bob")

	fl.Say("alice", "team update: the build is green")
	fl.Say("bob", "@human please review   PR 42\nwhen you can")
	fl.Room().Append(peers.Message{From: "alice", Kind: peers.KindPost, Text: "prod is   down", Urgent: true})
	fl.HumanSay("@human note to self")
	fl.Room().Append(peers.Message{From: peers.SystemFrom, Kind: peers.KindNotice, Text: "alice joined"})
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "plain agent text"})
	b.PushAgentApproval("bob", "ap-2", "bash", "ls")
	msgs := d.drain()

	if got := countType(msgs, EventRoomPost); got != 5 {
		t.Errorf("room_post frames = %d, want 5 (every post is streamed)", got)
	}
	notes := findAll(msgs, EventNotification)
	if len(notes) != 3 {
		t.Fatalf("notifications = %d, want 3 (mention, urgent, approval): %s", len(notes), typesOf(msgs))
	}
	want := []NotificationData{
		{Kind: NotifyMention, Agent: "bob", Text: "@human please review PR 42 when you can", Cursor: 2},
		{Kind: NotifyUrgent, Agent: "alice", Text: "prod is down", Cursor: 3},
		{Kind: NotifyApproval, Agent: "bob", ID: "ap-2", Text: "bash ls"},
	}
	for i, n := range notes {
		var nd NotificationData
		decodeFrame(t, n, &nd)
		if nd != want[i] || n.StreamID != want[i].Agent {
			t.Errorf("notification %d = %+v (stream %q), want %+v", i, nd, n.StreamID, want[i])
		}
		if n.EventID == "" {
			t.Errorf("notification %d has no event id", i)
		}
	}
	// The plain post still reached the stream, unnamed.
	var pd RoomPostData
	decodeFrame(t, findAll(msgs, EventRoomPost)[0], &pd)
	if pd.From != "alice" || pd.Text != "team update: the build is green" {
		t.Errorf("plain post = %+v", pd)
	}
	// The home agent's legacy approval_request takes the push path too.
	b.PushApprovalRequest("ap-3", "edit_file", "a.go")
	notes = findAll(d.drain(), EventNotification)
	if len(notes) != 1 {
		t.Fatalf("legacy approval notifications = %d, want 1", len(notes))
	}
	var nd NotificationData
	decodeFrame(t, notes[0], &nd)
	if nd.Kind != NotifyApproval || nd.ID != "ap-3" || nd.Agent != "" {
		t.Errorf("legacy approval notification = %+v (no home agent known yet)", nd)
	}

	// A run of alice: working, a bash call, its result - nothing is pushed for
	// these; a status while still working (the call returned, inflight ""
	// again) is not the end either.
	fl.SetStatus("alice", true)
	d.drain()
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolCallDone, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "bash", Arguments: []byte(`{"command":"make"}`)}})
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventToolResult, Tool: provider.ToolCallDelta{ID: "tc-1", Name: "bash"}, Result: "ok"})
	if msgs := d.drain(); countType(msgs, EventNotification) != 0 {
		t.Errorf("a tool call / result is a push: %s", typesOf(msgs))
	}
	b.PushFleetFrame(peers.FleetEvent{Kind: EventAgentStatus, Agent: "alice", Data: AgentStatusData{Status: peers.StatusWorking, Inflight: ""}})
	if msgs := d.drain(); countType(msgs, EventNotification) != 0 {
		t.Errorf("a status while working announced the end of the run: %s", typesOf(msgs))
	}
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "the build is green\n(colorized)"})
	d.drain()
	// inflight "bash" -> "" on the idle status: exactly one done.
	fl.SetStatus("alice", false)
	msgs = d.drain()
	notes = findAll(msgs, EventNotification)
	if len(notes) != 1 {
		t.Fatalf("done notifications = %d, want exactly 1: %s", len(notes), typesOf(msgs))
	}
	nd = NotificationData{}
	decodeFrame(t, notes[0], &nd)
	if nd != (NotificationData{Kind: NotifyDone, Agent: "alice", Text: "the build is green (colorized)"}) || notes[0].StreamID != "alice" {
		t.Errorf("done notification = %+v (stream %q), want alice's last line", nd, notes[0].StreamID)
	}
	// Another idle status (no tool open since) is not another done.
	b.PushFleetFrame(peers.FleetEvent{Kind: EventAgentStatus, Agent: "alice", Data: AgentStatusData{Status: peers.StatusIdle}})
	if msgs := d.drain(); countType(msgs, EventNotification) != 0 {
		t.Errorf("a second idle status is a push: %s", typesOf(msgs))
	}
}

// 钉测(#19):replay on (re)connect. A client connect sends nothing of the
// Room; fleet_resume sends the roster, the Room stream and the per-agent text
// after the client's cursor, with the cursors and times inside the data, and
// ends with fleet_replay_done carrying the cursor to resume from - one marker
// for a connect plus its resume, never two.
func TestFleetReplayAfterCursor(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t, "alice")
	fl.HumanSay("one")
	fl.Say("alice", "two")
	fl.Say("alice", "@human three")
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "alice t1"})
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "alice t2"})
	d.drain()

	// Connect: no roster, no marker - the app's fleet_resume is the only replay.
	b.handleRelayConnected(RelayConnectedState{Role: "client", ProtocolVersion: ShareProtocolV3, SessionID: b.SessionID()})
	msgs := d.drain()
	if countType(msgs, EventFleetReplayDone) != 0 || countType(msgs, EventAgentSpawn) != 0 || countType(msgs, EventBoardUpdate) != 0 {
		t.Errorf("connect sent fleet frames: %s, want none (fleet_resume is the only replay)", typesOf(msgs))
	}

	// Resume from nothing: the newest page, in order, with cursors and times.
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{})
	msgs = d.drain()
	if got := countType(msgs, EventFleetReplayDone); got != 1 {
		t.Errorf("connect + resume markers = %d, want exactly 1: %s", got, typesOf(msgs))
	}
	if countType(msgs, EventAgentSpawn) != 1 || countType(msgs, EventAgentStatus) != 1 {
		t.Errorf("resume roster = %s, want spawn / status", typesOf(msgs))
	}
	posts := findAll(msgs, EventRoomPost)
	if len(posts) != 3 {
		t.Fatalf("resume room_post frames = %d, want 3", len(posts))
	}
	for i, m := range posts {
		if got := frameCursor(t, m); got != int64(i+1) {
			t.Errorf("room_post %d cursor = %d", i, got)
		}
		frameHasAt(t, m)
	}
	texts := findAll(msgs, EventAgentText)
	if len(texts) != 2 || texts[0].StreamID != "alice" {
		t.Fatalf("resume agent_text frames = %d, want alice's two", len(texts))
	}
	if frameCursor(t, texts[0]) != 0 || frameCursor(t, texts[1]) != 1 {
		t.Errorf("agent_text cursors = %d, %d, want 0, 1 (the ring sequences)", frameCursor(t, texts[0]), frameCursor(t, texts[1]))
	}
	var td AgentTextData
	decodeFrame(t, texts[1], &td)
	if td.Text != "alice t2" {
		t.Errorf("agent_text order: %q", td.Text)
	}
	var bd BoardUpdateData
	decodeFrame(t, mustFind(t, msgs, EventBoardUpdate), &bd)
	if bd.Reason != "replay" {
		t.Errorf("board digest reason = %q, want replay", bd.Reason)
	}
	var rd FleetReplayDoneData
	decodeFrame(t, mustFind(t, msgs, EventFleetReplayDone), &rd)
	// A ring sequence starts at 0, so two items leave alice at 1.
	if rd.Cursor != "room=3;alice=1" {
		t.Errorf("resume cursor = %q, want room=3;alice=1", rd.Cursor)
	}
	if types := typesOf(msgs); strings.Contains(types, EventNotification) {
		t.Errorf("a replay is not a push: %s", types)
	}

	// Resume after a cursor: only what follows it (room=2 leaves the third
	// post; alice=1 - the newest ring sequence - leaves no ring item; a
	// per-agent cursor of 0 is the zero cursor, so seq 0 always replays).
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{Cursor: "room=2;alice=1"})
	msgs = d.drain()
	posts = findAll(msgs, EventRoomPost)
	if len(posts) != 1 || frameCursor(t, posts[0]) != 3 {
		t.Fatalf("resume after room=2: room_post frames = %s", typesOf(msgs))
	}
	var pd RoomPostData
	decodeFrame(t, posts[0], &pd)
	if pd.Text != "@human three" {
		t.Errorf("resume after room=2 replayed %q", pd.Text)
	}
	texts = findAll(msgs, EventAgentText)
	if len(texts) != 0 {
		t.Errorf("resume after alice=1 agent_text frames = %s, want none", typesOf(msgs))
	}
	// The roster comes with every replay; the focus when one is set.
	if countType(msgs, EventAgentSpawn) != 1 {
		t.Errorf("resume roster = %s", typesOf(msgs))
	}
	if err := fl.SetFocus("alice"); err != nil {
		t.Fatal(err)
	}
	d.drain()
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{Cursor: "room=3;alice=1"})
	msgs = d.drain()
	if countType(msgs, EventRoomPost) != 0 || countType(msgs, EventAgentText) != 0 {
		t.Errorf("an up-to-date cursor replayed content: %s", typesOf(msgs))
	}
	var fdat FleetFocusData
	decodeFrame(t, mustFind(t, msgs, EventFleetFocus), &fdat)
	if fdat.Agent != "alice" {
		t.Errorf("replayed focus = %q", fdat.Agent)
	}

	// A live post after the cursor is the only thing the next resume adds.
	fl.Say("alice", "four")
	d.drain()
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{Cursor: "room=3;alice=1"})
	msgs = d.drain()
	posts = findAll(msgs, EventRoomPost)
	if len(posts) != 1 || frameCursor(t, posts[0]) != 4 {
		t.Errorf("resume after a live post: %s", typesOf(msgs))
	}
	decodeFrame(t, mustFind(t, msgs, EventFleetReplayDone), &rd)
	if rd.Cursor != "room=4;alice=1" {
		t.Errorf("resume cursor after the post = %q", rd.Cursor)
	}
	// A malformed cursor replays from the start instead of failing.
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{Cursor: "garbage"})
	if got := len(findAll(waitFleetFrame(t, d, EventFleetReplayDone), EventRoomPost)); got != 4 {
		t.Errorf("malformed cursor replayed %d room posts, want the whole page (4)", got)
	}
}

// 钉测(#19):spawn from the phone. agent_spawn validates role / charter /
// name before anything is built, builds off the relay goroutine and acks with
// the settled workspace; the agent_spawn event reaches the stream through the
// host's sink; a duplicate or an unknown session is refused; agent_close
// removes an idle agent at once (the phone is the human) but holds a working
// one back until force, and never closes the home agent.
func TestFleetSpawnAndCloseFromPhone(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t, "alice")
	built := map[string]*fleetTestRunner{}
	var builtMu sync.Mutex
	fl.Build = func(spec peers.AgentSpec) (peers.Runner, error) {
		r := &fleetTestRunner{}
		builtMu.Lock()
		built[spec.Name] = r
		builtMu.Unlock()
		return r, nil
	}
	fl.ResolveSpec = func(spec peers.AgentSpec) (peers.AgentSpec, error) {
		if spec.SessionID != "" && spec.SessionID != "s-ok" {
			return spec, fmt.Errorf("session %q not found - use session_search to list persisted sessions", spec.SessionID)
		}
		if spec.Workspace == "" {
			spec.Workspace = "/host/ws/.worktrees/" + spec.Name
		}
		return spec, nil
	}

	b.sendAction(t, CmdAgentSpawn, AgentSpawnActionData{Role: "dev", Charter: "build the login page", Model: "glm-5"})
	msgs := waitFleetFrame(t, d, EventFleetAck)
	var ack FleetAckData
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentSpawn || ack.Agent != "dev" || ack.Workspace != "/host/ws/.worktrees/dev" {
		t.Errorf("agent_spawn ack = %+v", ack)
	}
	spawn := mustFind(t, msgs, EventAgentSpawn)
	var sd AgentSpawnData
	decodeFrame(t, spawn, &sd)
	if sd.Name != "dev" || sd.Role != "dev" || sd.SpawnedBy != peers.Human || sd.Charter != "build the login page" || sd.Model != "glm-5" || spawn.StreamID != "dev" {
		t.Errorf("agent_spawn event = %+v (stream %q)", sd, spawn.StreamID)
	}
	if _, ok := fl.Agent("dev"); !ok {
		t.Fatal("dev was not registered")
	}
	// The Room host comes up with the second agent, as after a spawn from the
	// terminal or the browser (room view audit 2026-12-28: the phone's spawn
	// left the Room without a host, so bare posts fell back to home).
	if host, ok := fl.Agent(peers.NameRoom); !ok || host == nil {
		t.Fatal("a spawn from the phone must bring up the Room host")
	}

	// Validation is synchronous and builds nothing.
	for _, act := range []AgentSpawnActionData{
		{Role: "dev", Charter: "again"},
		{Role: "Dev!", Charter: "x"},
		{Role: "", Charter: "x"},
		{Role: "qa", Charter: "  "},
		{Role: "qa", Charter: "x", Name: "bad name"},
	} {
		b.sendAction(t, CmdAgentSpawn, act)
		if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeInvalidAction {
			t.Errorf("agent_spawn %+v error = %+v, want invalid_action", act, e)
		}
	}
	// The host's spec resolution (session / workspace) runs in SpawnBuilt.
	b.sendAction(t, CmdAgentSpawn, AgentSpawnActionData{Role: "qa", Charter: "test it", SessionID: "s-missing"})
	if e := fleetErrorOf(t, waitFleetFrame(t, d, EventError)); e.Code != ErrCodeSpawnFailed || e.Agent != "qa" || !strings.Contains(e.Message, "s-missing") {
		t.Errorf("unknown session error = %+v", e)
	}
	b.sendAction(t, CmdAgentSpawn, AgentSpawnActionData{Role: "qa", Charter: "test it", SessionID: "s-ok"})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentSpawn || ack.Agent != "qa" || ack.Workspace != "/host/ws/.worktrees/qa" {
		t.Errorf("qa spawn ack = %+v", ack)
	}

	// Close: an idle agent closes at once (the phone is the human) and the
	// agent_status closed event follows through the sink.
	b.sendAction(t, CmdAgentClose, AgentCloseActionData{Agent: "dev"})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentClose || ack.Agent != "dev" || ack.Pending {
		t.Errorf("agent_close ack = %+v", ack)
	}
	if _, ok := fl.Agent("dev"); ok {
		t.Error("dev is still in the roster")
	}
	// A working agent is held back without force: the ack is pending and asks
	// for force, nothing is closed; with force the run is cancelled and the
	// agent removed.
	builtMu.Lock()
	qa := built["qa"]
	builtMu.Unlock()
	qa.setBusy(true)
	b.sendAction(t, CmdAgentClose, AgentCloseActionData{Agent: "qa"})
	msgs = d.drain()
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentClose || ack.Agent != "qa" || !ack.Pending || !strings.Contains(ack.Note, "force:true") {
		t.Errorf("close of a working agent ack = %+v, want pending with the force note", ack)
	}
	if countType(msgs, EventAgentStatus) != 0 {
		t.Errorf("a held-back close changed the roster: %s", typesOf(msgs))
	}
	if _, ok := fl.Agent("qa"); !ok {
		t.Error("qa was closed without force")
	}
	b.sendAction(t, CmdAgentClose, AgentCloseActionData{Agent: "qa", Force: true})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	ack = FleetAckData{}
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentClose || ack.Agent != "qa" || ack.Pending || ack.Note != "" {
		t.Errorf("forced close ack = %+v", ack)
	}
	if _, ok := fl.Agent("qa"); ok {
		t.Error("qa is still in the roster")
	}
	b.sendAction(t, CmdAgentClose, AgentCloseActionData{Agent: "nobody"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeUnknownAgent {
		t.Errorf("close unknown agent error = %+v", e)
	}
	// The home agent is never closed from the phone.
	if err := fl.Add(&peers.Agent{Name: "home", Role: "main", Workspace: "/host/ws", Home: true, Status: peers.StatusIdle}, &fleetTestRunner{}); err != nil {
		t.Fatal(err)
	}
	d.drain()
	b.sendAction(t, CmdAgentClose, AgentCloseActionData{Agent: "home"})
	if e := fleetErrorOf(t, waitFleetFrame(t, d, EventError)); e.Code != ErrCodeInvalidAction || !strings.Contains(e.Message, "home agent") {
		t.Errorf("close home error = %+v", e)
	}
}

// minimalFleet is a FleetSource with the five required methods only.
type minimalFleet struct {
	agents map[string]bool
	focus  string
	posts  []string
}

func (f *minimalFleet) Replay(cursor peers.FleetCursor, maxRoom, maxText int) []peers.FleetEvent {
	return nil
}
func (f *minimalFleet) Cursor() peers.FleetCursor { return peers.FleetCursor{} }
func (f *minimalFleet) Agent(name string) (*peers.Agent, bool) {
	if f.agents[name] {
		return &peers.Agent{Name: name}, true
	}
	return nil, false
}
func (f *minimalFleet) HumanSay(text string) (peers.Message, error) {
	f.posts = append(f.posts, text)
	return peers.Message{ID: int64(len(f.posts)), From: peers.Human, Text: text}, nil
}
func (f *minimalFleet) SetFocus(name string) error { f.focus = name; return nil }

// 钉测(#19):the seam. Without a source every fleet action answers
// fleet_unavailable and the host's handler is not bothered; the other commands
// still reach it. A source without the optional capabilities answers
// feature_unavailable for the actions that need them and serves the rest.
func TestFleetSeamWithoutSourceAndCapabilities(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	var hostMu sync.Mutex
	var host []GatewayMessage
	b.OnCommand(func(cmd GatewayMessage) {
		hostMu.Lock()
		host = append(host, cmd)
		hostMu.Unlock()
	})

	b.dispatchInbound(GatewayMessage{Type: CmdRoomPost, Data: mustMarshalJSON(RoomPostActionData{Text: "hi"})})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeFleetUnavailable {
		t.Errorf("room_post without a fleet error = %+v", e)
	}
	b.dispatchInbound(GatewayMessage{Type: CmdFleetFocus, Data: mustMarshalJSON(FleetFocusActionData{})})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeFleetUnavailable {
		t.Errorf("fleet_focus without a fleet error = %+v", e)
	}
	b.dispatchInbound(GatewayMessage{Type: CmdMessage, Data: mustMarshalJSON(MessageData{Text: "legacy chat"})})
	hostMu.Lock()
	got := append([]GatewayMessage(nil), host...)
	hostMu.Unlock()
	if len(got) != 1 || got[0].Type != CmdMessage {
		t.Fatalf("host got %s, want the legacy message only", typesOf(got))
	}

	src := &minimalFleet{agents: map[string]bool{"alice": true}}
	b.SetFleetSource(src)
	b.dispatchInbound(GatewayMessage{Type: CmdRoomPost, Data: mustMarshalJSON(RoomPostActionData{Text: "@alice hi", Agent: "alice"})})
	msgs := d.drain()
	if countType(msgs, EventFleetAck) != 1 || len(src.posts) != 1 || src.posts[0] != "@alice hi" {
		t.Errorf("room_post through a minimal source = %s posts %q", typesOf(msgs), src.posts)
	}
	b.dispatchInbound(GatewayMessage{Type: CmdFleetFocus, Data: mustMarshalJSON(FleetFocusActionData{Agent: "alice"})})
	msgs = d.drain()
	if countType(msgs, EventFleetAck) != 1 || src.focus != "alice" || countType(msgs, EventAgentText) != 0 {
		t.Errorf("fleet_focus through a minimal source = %s focus %q", typesOf(msgs), src.focus)
	}
	for _, typ := range []string{CmdPrompt, CmdAgentSpawn, CmdAgentClose, CmdApprove, CmdReject} {
		data := map[string]any{"agent": "alice", "text": "x", "id": "ap-1", "role": "dev", "charter": "c"}
		b.dispatchInbound(GatewayMessage{Type: typ, Data: mustMarshalJSON(data)})
		if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeFeatureUnavailable {
			t.Errorf("%s through a minimal source error = %+v, want feature_unavailable", typ, e)
		}
	}
	b.dispatchInbound(GatewayMessage{Type: CmdFleetResume, Data: mustMarshalJSON(FleetResumeActionData{})})
	msgs = d.drain()
	if countType(msgs, EventFleetReplayDone) != 1 {
		t.Errorf("fleet_resume through a minimal source = %s, want fleet_replay_done", typesOf(msgs))
	}
}

// 钉测(#19):the frame data carries the cursor and the time inside the payload
// (the relay re-encodes the envelope), and the new payload shapes keep their
// snake_case wire names.
func TestFleetFrameDataAndPayloadJSON(t *testing.T) {
	at := time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC)
	data := fleetFrameData(peers.FleetEvent{Kind: peers.EventRoomPost, Agent: "alice", Cursor: 12, At: at,
		Data: RoomPostData{From: "alice", Kind: peers.KindPost, Text: "hi"}})
	want := `{"cursor":12,"at":"2026-12-27T09:30:00Z","from":"alice","kind":"post","text":"hi"}`
	if string(data) != want {
		t.Errorf("frame data = %s, want %s", data, want)
	}
	var pd RoomPostData
	var extra struct {
		Cursor int64  `json:"cursor"`
		At     string `json:"at"`
	}
	if err := json.Unmarshal(data, &pd); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &extra); err != nil || extra.Cursor != 12 || extra.At != "2026-12-27T09:30:00Z" {
		t.Fatalf("cursor / at inside the payload: %v %+v", err, extra)
	}
	if got := string(fleetFrameData(peers.FleetEvent{Kind: peers.EventAgentStatus, Data: AgentStatusData{Status: peers.StatusIdle}})); got != `{"status":"idle","unread":0,"approvals":0}` {
		t.Errorf("cursor-less frame data = %s", got)
	}
	if got := string(fleetFrameData(peers.FleetEvent{Kind: "x", Data: "not an object"})); got != `"not an object"` {
		t.Errorf("non-object payload = %s", got)
	}
	if got := fleetFrameData(peers.FleetEvent{Kind: "x", Data: make(chan int)}); got != nil {
		t.Errorf("unserializable payload = %s, want nil", got)
	}
	// A payload past the frame bound is not framed (the allocation is bounded
	// by the constant, never by the sum of two unbounded lengths).
	if got := fleetFrameData(peers.FleetEvent{Kind: peers.EventRoomPost, Cursor: 3,
		Data: RoomPostData{From: "alice", Kind: peers.KindPost, Text: strings.Repeat("x", maxFleetFrameBytes+1)}}); got != nil {
		t.Errorf("oversized payload = %d bytes, want nil", len(got))
	}
	if got := fleetFrameData(peers.FleetEvent{Kind: peers.EventRoomPost, Cursor: 3,
		Data: RoomPostData{From: "alice", Kind: peers.KindPost, Text: strings.Repeat("x", 1024)}}); !strings.HasPrefix(string(got), `{"cursor":3,"from":"alice"`) {
		t.Errorf("a payload under the bound is framed: %.40s", got)
	}

	raw, _ := json.Marshal(AgentApprovalData{Agent: "alice", ID: "ap-1", ToolName: "bash", Input: "ls"})
	if string(raw) != `{"agent":"alice","id":"ap-1","tool_name":"bash","input":"ls"}` {
		t.Errorf("agent_approval payload: %s", raw)
	}
	raw, _ = json.Marshal(AgentApprovalData{Agent: "alice", ID: "ap-1", Resolved: true, Decision: DecisionAllow})
	if string(raw) != `{"agent":"alice","id":"ap-1","tool_name":"","input":"","resolved":true,"decision":"allow"}` {
		t.Errorf("resolved agent_approval payload: %s", raw)
	}
	raw, _ = json.Marshal(NotificationData{Kind: NotifyMention, Agent: "bob", Text: "hi", Cursor: 3})
	if string(raw) != `{"kind":"mention","agent":"bob","text":"hi","cursor":3}` {
		t.Errorf("notification payload: %s", raw)
	}
	raw, _ = json.Marshal(FleetAckData{Action: CmdAgentClose, Agent: "dev", Pending: true, Note: "asked in the Room"})
	if string(raw) != `{"action":"agent_close","agent":"dev","pending":true,"note":"asked in the Room"}` {
		t.Errorf("fleet_ack payload: %s", raw)
	}
	raw, _ = json.Marshal(SessionSearchResultData{Query: "parser", Sessions: []SessionRow{{SessionID: "s1", Title: "T", Workspace: "/w", Updated: at, Snippet: "s"}}, Count: 1})
	if string(raw) != `{"query":"parser","sessions":[{"session_id":"s1","title":"T","workspace":"/w","updated":"2026-12-27T09:30:00Z","snippet":"s"}],"count":1}` {
		t.Errorf("session_search_result payload: %s", raw)
	}
	raw, _ = json.Marshal(SessionSearchActionData{Query: "parser", RequestID: "r-7"})
	if string(raw) != `{"query":"parser","request_id":"r-7"}` {
		t.Errorf("session_search action with a request id: %s", raw)
	}
	raw, _ = json.Marshal(SessionSearchResultData{RequestID: "r-7", Count: 0, Sessions: []SessionRow{}})
	if string(raw) != `{"sessions":[],"count":0,"request_id":"r-7"}` {
		t.Errorf("session_search_result echoing a request id: %s", raw)
	}
	raw, _ = json.Marshal(ErrorData{Message: "unknown agent \"x\"", Code: ErrCodeUnknownAgent, Agent: "x"})
	if string(raw) != `{"message":"unknown agent \"x\"","code":"unknown_agent","agent":"x"}` {
		t.Errorf("error payload: %s", raw)
	}
	if EventAgentApproval != "agent_approval" || EventFleetReplayDone != "fleet_replay_done" || EventNotification != "notification" ||
		EventSessionSearchResult != "session_search_result" || EventFleetAck != "fleet_ack" {
		t.Error("fleet frame names changed")
	}
	if CmdPrompt != "prompt" || CmdApprove != "approve" || CmdReject != "reject" || CmdSessionSearch != "session_search" ||
		CmdAgentSpawn != "agent_spawn" || CmdAgentClose != "agent_close" || CmdFleetResume != "fleet_resume" {
		t.Error("fleet action names changed")
	}
	if isFleetCommand(CmdMessage) || isFleetCommand(CmdApprovalResponse) || !isFleetCommand(CmdFleetResume) {
		t.Error("isFleetCommand misclassifies")
	}
	if fleetStreamID(peers.FleetEvent{Kind: peers.EventRoomPost, Agent: "alice"}) != "room" ||
		fleetStreamID(peers.FleetEvent{Kind: peers.EventBoardUpdate}) != "board" ||
		fleetStreamID(peers.FleetEvent{Kind: peers.EventFleetFocus, Agent: ""}) != "focus" ||
		fleetStreamID(peers.FleetEvent{Kind: peers.EventAgentStatus}) != "room" {
		t.Error("fleet stream ids changed")
	}
}

// 钉测(#19):oneLine collapses whitespace and bounds the text.
func TestFleetOneLine(t *testing.T) {
	if got := oneLine("  a   b\nc  ", 100); got != "a b c" {
		t.Errorf("oneLine = %q", got)
	}
	if got := oneLine("abcdef", 3); got != "abc…" {
		t.Errorf("bounded oneLine = %q", got)
	}
	if got := oneLine("", 3); got != "" {
		t.Errorf("empty oneLine = %q", got)
	}
}

// isFleetFrame reports whether a gateway message is one of the Room's frames
// (the current app has no case for any of them).
func isFleetFrame(m GatewayMessage) bool {
	switch m.Type {
	case EventRoomPost, EventAgentSpawn, EventAgentStatus, EventAgentText, EventBoardUpdate, EventFleetFocus,
		EventAgentApproval, EventFleetReplayDone, EventNotification, EventSessionSearchResult, EventFleetAck:
		return true
	}
	return false
}

// eventOrdinal is the number behind a broker event id ("ev-000000012").
func eventOrdinal(t *testing.T, m GatewayMessage) int64 {
	t.Helper()
	n, err := strconv.ParseInt(strings.TrimPrefix(m.EventID, "ev-"), 10, 64)
	if err != nil {
		t.Fatalf("event id %q: %v", m.EventID, err)
	}
	return n
}

// assertContiguousIds checks that the frames a client received carry
// consecutive event ids: nothing was dropped between them (a delivered frame
// the client cannot apply is what its ordinal gap detection trips on).
func assertContiguousIds(t *testing.T, msgs []GatewayMessage) {
	t.Helper()
	for i := 1; i < len(msgs); i++ {
		if prev, cur := eventOrdinal(t, msgs[i-1]), eventOrdinal(t, msgs[i]); cur != prev+1 {
			t.Errorf("frames %s (ev-%d) and %s (ev-%d) are not contiguous", msgs[i-1].Type, prev, msgs[i].Type, cur)
		}
	}
}

// 钉测(#19):the Room is opt-in. Until the phone sends a fleet action, no fleet
// frame reaches the stream - neither a live Room event, nor an approval card,
// nor anything on connect - while the chat frames keep contiguous event ids
// (the current app drops a frame it cannot apply without advancing its
// applied cursor, so a fleet frame in between makes the next chat frame look
// like an ordinal gap and starts its gap-recovery reconnect). The first fleet
// action opens the gate: the replay and every later live frame arrive, again
// contiguous; a reconnect adds no second marker; Stop closes the gate.
func TestFleetOptInGate(t *testing.T) {
	b, d := newBrokerForTest()
	t.Cleanup(b.Stop)
	fl, err := peers.NewFleet(peers.FleetConfig{HostWorkspace: "/host/ws", RoomDir: t.TempDir(), TalkGuard: 6})
	if err != nil {
		t.Fatal(err)
	}
	if err := fl.Add(&peers.Agent{Name: "alice", Role: "dev", Workspace: "/ws/alice", Status: peers.StatusIdle}, &fleetTestRunner{}); err != nil {
		t.Fatal(err)
	}
	fl.SetEventSink(func(ev peers.FleetEvent) { b.PushFleetFrame(ev) })
	b.SetFleetSource(fl)
	var recorded []GatewayMessage
	b.SetEventRecorder(func(m GatewayMessage) { recorded = append(recorded, m) })

	// Not opted in: the Room lives, the stream does not show it, and the chat
	// frames keep consecutive ids.
	b.enqueue(EventStatus, StatusData{Status: "idle"})
	fl.HumanSay("one")
	fl.Say("alice", "@human two")
	fl.RecordStream("alice", provider.StreamEvent{Type: provider.StreamEventText, Text: "working"})
	b.PushAgentApproval("alice", "ap-1", "bash", "ls")
	b.handleRelayConnected(RelayConnectedState{Role: "client", ProtocolVersion: ShareProtocolV3, SessionID: b.SessionID()})
	b.enqueue(EventStatus, StatusData{Status: "working"})
	msgs := d.drain()
	if len(msgs) != 2 || countType(msgs, EventStatus) != 2 {
		t.Fatalf("before the opt-in the stream = %s, want the two status frames only", typesOf(msgs))
	}
	assertContiguousIds(t, msgs)
	if len(recorded) != 2 {
		t.Errorf("recorded = %d events before the opt-in, want the two status frames only", len(recorded))
	}

	// Opt-in: fleet_resume opens the gate and is the first replay.
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{})
	msgs = d.drain()
	if countType(msgs, EventFleetReplayDone) != 1 || countType(msgs, EventRoomPost) != 2 || countType(msgs, EventAgentText) != 1 || countType(msgs, EventAgentSpawn) != 1 {
		t.Errorf("resume after the opt-in = %s, want the roster, both posts, the text and one marker", typesOf(msgs))
	}
	// Live frames flow from now on, with ids consecutive to the chat frames.
	b.enqueue(EventStatus, StatusData{Status: "idle"})
	fl.Say("alice", "@human three")
	msgs = d.drain()
	if countType(msgs, EventRoomPost) != 1 || countType(msgs, EventNotification) != 1 {
		t.Errorf("a live post after the opt-in = %s, want the post and its mention notification", typesOf(msgs))
	}
	assertContiguousIds(t, msgs)

	// A reconnect sends nothing of the Room: the app's resume is the one
	// replay, with one marker.
	b.handleRelayConnected(RelayConnectedState{Role: "client", ProtocolVersion: ShareProtocolV3, SessionID: b.SessionID()})
	msgs = d.drain()
	for _, m := range msgs {
		if isFleetFrame(m) {
			t.Errorf("reconnect sent the fleet frame %s", m.Type)
		}
	}
	b.sendAction(t, CmdFleetResume, FleetResumeActionData{Cursor: "room=3;alice=1"})
	msgs = d.drain()
	if got := countType(msgs, EventFleetReplayDone); got != 1 || countType(msgs, EventRoomPost) != 0 {
		t.Errorf("resume after a reconnect = %s, want the roster and exactly one marker", typesOf(msgs))
	}

	// Stop closes the gate.
	b.Stop()
	if b.fleetWanted.Load() {
		t.Error("Stop left the fleet gate open")
	}
}

// 钉测(#19):an agent that failed or left the roster is pushed as one "left"
// notification carrying the reason (a plain close has none: the text says it
// left), and the broker forgets the agent - a stale status never announces a
// run of its anymore.
func TestFleetLeftNotification(t *testing.T) {
	b, d, fl, _ := newFleetBroker(t, "alice", "bob")
	fl.RecordStream("bob", provider.StreamEvent{Type: provider.StreamEventText, Text: "bob's last line"})
	b.PushFleetFrame(peers.FleetEvent{Kind: EventAgentStatus, Agent: "bob", Data: AgentStatusData{Status: peers.StatusWorking, Inflight: "bash"}})
	d.drain()

	// A failed run: the reason is the banner, its open tool call is forgotten
	// (no "done" on top).
	fl.Fail("bob", "provider down")
	msgs := d.drain()
	notes := findAll(msgs, EventNotification)
	if len(notes) != 1 {
		t.Fatalf("a failed agent: notifications = %d, want exactly 1: %s", len(notes), typesOf(msgs))
	}
	var nd NotificationData
	decodeFrame(t, notes[0], &nd)
	if nd != (NotificationData{Kind: NotifyLeft, Agent: "bob", Text: "provider down"}) || notes[0].StreamID != "bob" {
		t.Errorf("left notification = %+v (stream %q), want bob's reason", nd, notes[0].StreamID)
	}

	// A close from the roster: no reason, the banner says it left; the board
	// and the notice that come with it are not pushes.
	fl.Close("alice", peers.Human, false)
	msgs = d.drain()
	notes = findAll(msgs, EventNotification)
	if len(notes) != 1 {
		t.Fatalf("a closed agent: notifications = %d, want exactly 1: %s", len(notes), typesOf(msgs))
	}
	decodeFrame(t, notes[0], &nd)
	if nd != (NotificationData{Kind: NotifyLeft, Agent: "alice", Text: "left the Room"}) {
		t.Errorf("left notification of a close = %+v", nd)
	}
	// Forgotten: a late idle status of bob (whose bash call was open) is no done.
	b.PushFleetFrame(peers.FleetEvent{Kind: EventAgentStatus, Agent: "bob", Data: AgentStatusData{Status: peers.StatusIdle}})
	if msgs := d.drain(); countType(msgs, EventNotification) != 0 {
		t.Errorf("a status of a gone agent is a push: %s", typesOf(msgs))
	}
}

// gatedLister is the fake lister with a gate per query: SearchSessions waits
// for the query's channel, so one search can be made to answer after a later
// one.
type gatedLister struct {
	*fakeSessionLister
	gate map[string]chan struct{}
}

func (l *gatedLister) SearchSessions(query string, maxResults int) ([]session.SearchResult, error) {
	if ch, ok := l.gate[query]; ok {
		<-ch
	}
	return l.fakeSessionLister.SearchSessions(query, maxResults)
}

// 钉测(#19):session_search echoes the action's request_id: each search is its
// own goroutine, so a slow one answers after a later fast one, and a type-ahead
// client matches the results by id.
func TestFleetSessionSearchRequestID(t *testing.T) {
	b, d := newBrokerForTest()
	defer b.Stop()
	slow := make(chan struct{})
	l := &gatedLister{fakeSessionLister: &fakeSessionLister{sessions: []*session.Session{
		{ID: "s1", Title: "Login flow", Workspace: "/ws"},
		{ID: "s2", Title: "Parser fix", Workspace: "/ws"},
	}}, gate: map[string]chan struct{}{"login": slow}}
	b.SetFleetSessionLister(l)

	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "login", RequestID: "type-1"})
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "parser", RequestID: "type-2"})
	var res SessionSearchResultData
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.RequestID != "type-2" || res.Query != "parser" || res.Count != 1 || res.Sessions[0].SessionID != "s2" {
		t.Errorf("the fast search's result = %+v, want the parser row tagged type-2", res)
	}
	close(slow)
	res = SessionSearchResultData{}
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.RequestID != "type-1" || res.Query != "login" || res.Count != 1 || res.Sessions[0].SessionID != "s1" {
		t.Errorf("the slow search's result = %+v, want the login row tagged type-1", res)
	}
	// Without a request id the result carries none.
	b.sendAction(t, CmdSessionSearch, SessionSearchActionData{Query: "parser"})
	res = SessionSearchResultData{}
	decodeFrame(t, mustFind(t, waitFleetFrame(t, d, EventSessionSearchResult), EventSessionSearchResult), &res)
	if res.RequestID != "" || res.Query != "parser" || res.Count != 1 {
		t.Errorf("an untagged search = %+v, want no request_id", res)
	}
}

// 钉测(#19):the phone builds the roster up to maxPhoneSpawnRoster agents. With
// a full roster agent_spawn is invalid_action and nothing is built; closing an
// agent frees the slot.
func TestFleetSpawnCap(t *testing.T) {
	names := make([]string, 0, maxPhoneSpawnRoster)
	for i := 0; i < maxPhoneSpawnRoster; i++ {
		names = append(names, fmt.Sprintf("a%d", i+1))
	}
	b, d, fl, _ := newFleetBroker(t, names...)
	built := map[string]*fleetTestRunner{}
	var builtMu sync.Mutex
	fl.Build = func(spec peers.AgentSpec) (peers.Runner, error) {
		r := &fleetTestRunner{}
		builtMu.Lock()
		built[spec.Name] = r
		builtMu.Unlock()
		return r, nil
	}
	fl.ResolveSpec = func(spec peers.AgentSpec) (peers.AgentSpec, error) {
		if spec.Workspace == "" {
			spec.Workspace = "/host/ws/.worktrees/" + spec.Name
		}
		return spec, nil
	}

	b.sendAction(t, CmdAgentSpawn, AgentSpawnActionData{Role: "dev", Charter: "build it"})
	if e := fleetErrorOf(t, d.drain()); e.Code != ErrCodeInvalidAction || !strings.Contains(e.Message, "full") || !strings.Contains(e.Message, "8") {
		t.Errorf("spawn into a full roster error = %+v, want invalid_action naming the cap", e)
	}
	builtMu.Lock()
	n := len(built)
	builtMu.Unlock()
	if n != 0 {
		t.Errorf("%d agents were built behind a refused spawn", n)
	}

	// One agent fewer: the spawn goes through and fills the roster again.
	b.sendAction(t, CmdAgentClose, AgentCloseActionData{Agent: "a8"})
	msgs := waitFleetFrame(t, d, EventFleetAck)
	d.drain()
	var ack FleetAckData
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentClose || ack.Agent != "a8" || ack.Pending {
		t.Errorf("agent_close ack = %+v", ack)
	}
	b.sendAction(t, CmdAgentSpawn, AgentSpawnActionData{Role: "dev", Charter: "build it"})
	msgs = waitFleetFrame(t, d, EventFleetAck)
	decodeFrame(t, mustFind(t, msgs, EventFleetAck), &ack)
	if ack.Action != CmdAgentSpawn || ack.Agent != "dev" {
		t.Errorf("spawn into the freed slot ack = %+v", ack)
	}
	// The cap counts workers: the Room host that came up with the second
	// agent (room view audit 2026-12-28, as the WebUI's spawn does) is extra.
	workers := 0
	for _, a := range fl.Agents() {
		if a.Name != peers.NameRoom {
			workers++
		}
	}
	if _, ok := fl.Agent(peers.NameRoom); !ok {
		t.Errorf("a spawn from the phone must bring up the Room host, roster = %+v", fl.Agents())
	}
	if workers != maxPhoneSpawnRoster {
		t.Errorf("roster = %d workers, want %d", workers, maxPhoneSpawnRoster)
	}
}
