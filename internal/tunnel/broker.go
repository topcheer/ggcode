package tunnel

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/ggcode/internal/safego"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

type Broker struct {
	session              *Session
	callbackMu           sync.RWMutex
	onCommand            func(cmd GatewayMessage)
	onConnect            func(info RelayConnectedState)
	onClientDisconnected func(remaining int)
	replayProvider       func() []GatewayMessage
	eventRecorder        func(msg GatewayMessage)

	sessionMu         sync.RWMutex
	sessionID         string
	sessionGeneration uint64
	nextEvent         atomic.Int64
	cachedSessionInfo SessionInfoData

	outMu    sync.Mutex
	outCond  *sync.Cond
	outbound []GatewayMessage
	outDone  chan struct{}
	stopOnce sync.Once

	waitMu      sync.Mutex
	sendWaiters map[string]chan struct{}

	snapshotMu       sync.RWMutex
	snapshotProvider func() BrokerSnapshot

	// joinReplayMaxEvents / joinReplayMaxBytes bound what a client receives
	// when it joins an empty relay room (replayTail, D4 S4#43); guarded by
	// snapshotMu, zero means the package defaults.
	joinReplayMaxEvents int
	joinReplayMaxBytes  int

	statusMu         sync.RWMutex
	currentStatus    StatusData
	hasCurrentStatus bool

	activityMu         sync.RWMutex
	currentActivity    ActivityData
	hasCurrentActivity bool

	toolMu           sync.Mutex
	toolArgs         map[string]string
	subagentToolMeta map[string]subagentToolMeta

	reasoningMu        sync.Mutex
	activeReasoning    map[string]string
	activeReasoningBuf map[string]string

	textMu     sync.Mutex
	textBuf    map[string]*textEntry
	activeText map[string]*textEntry
	textTick   *time.Ticker
	textDone   chan struct{}

	reasoningBuf map[string]*reasoningEntry

	projectionMu      sync.Mutex
	projectionCond    *sync.Cond
	projectionSyncing bool

	p2pTransportMu   sync.RWMutex
	p2pTransport     Transport
	p2pNegotiating   atomic.Bool
	relayLastEventMu sync.RWMutex
	relayLastEventID string

	// P2P end-to-end confirmation. The host's DataChannel.OnOpen only proves
	// the host side: the mobile may never activate the channel (or drop it
	// without the close reaching us) while pion's Send keeps returning nil, so
	// every downstream event would vanish into a one-way black hole (#1876
	// case 2). Until the first upstream message arrives on the channel, every
	// downstream event is mirrored to the relay as well (the mobile dedupes by
	// EventID). p2pPongSeen flips once the client answered a keepalive ping on
	// the channel (mobile builds that reply `pong`); from then on the upgrade
	// manager treats a keepalive miss streak as a dead channel.
	p2pConfirmCh      chan struct{}
	p2pConfirmed      atomic.Bool
	p2pOpenedAt       atomic.Int64
	p2pLastUpstreamAt atomic.Int64
	p2pPongCount      atomic.Int32
	p2pPongSeen       atomic.Bool
	relaySender       func(GatewayMessage) error // nil = session.Send (tests override)

	projectionHashCacheMu sync.RWMutex
	projectionHashCache   string

	clientReplayMu         sync.Mutex
	clientReplayInFlight   bool
	activeClientReplay     *pendingClientReplay
	pendingClientReplay    *pendingClientReplay
	clientProjectionSeeded atomic.Bool

	// relayClients counts the mobile clients the relay reports in the room. A
	// P2P DataChannel serves exactly one client, so with more than one client
	// every downstream event must also go through the relay (which broadcasts
	// to the whole room); the P2P client dedupes by EventID.
	relayClients     atomic.Int32
	relayClientIDsMu sync.Mutex
	relayClientIDs   map[string]struct{}

	// The Room / agents seam of the mobile share (peer-agents #19), guarded by
	// fleetMu: the host's fleet (nil = no fleet frames, fleet actions error),
	// the session lister behind the spawn sheet's picker, the per-agent
	// approval resolver, the home agent's Room name (learned from its
	// agent_spawn, names the legacy approval_request notifications and routes
	// a decision to the host's legacy approval_response path), the pending
	// agent approvals by id (a decision is applied to its own agent only),
	// and the push path's view of a run: each working agent's open tool call
	// (a run that ends is one "done" notification) and its last line.
	fleetMu        sync.RWMutex
	fleetSrc       FleetSource
	fleetSessions  SessionLister
	fleetApprovals ApprovalResolver
	fleetHome      string
	// fleetCommand runs a slash command typed in the phone's Room composer on
	// the host (nil: slashes are posted as text).
	fleetCommand  func(text string) error
	fleetPending  map[string]string // approval id -> agent
	fleetInflight map[string]string // agent -> its open tool call while working
	fleetLastText map[string]string // agent -> its last post / text line (one line)

	// fleetWanted is the client's opt-in to the Room: set by its first fleet
	// action, cleared by Stop. Until then no fleet frame is pushed (the
	// current app drops an unknown frame without advancing its applied
	// cursor, which starts a gap-recovery reconnect loop; broker_fleet.go).
	fleetWanted atomic.Bool
}

type subagentToolMeta struct {
	RawArgs     string
	DisplayName string
	Detail      string
}

type BrokerSnapshot struct {
	SessionInfo SessionInfoData
	History     []HistoryEntry
	Status      StatusData
	Activity    ActivityData
	ExtraEvents []SnapshotEvent
}

type SnapshotEvent struct {
	Type     string
	StreamID string
	Data     json.RawMessage
}

type pendingClientReplay struct {
	info       RelayConnectedState
	sessionID  string
	generation uint64
}

func NewBroker(sess *Session) *Broker {
	b := &Broker{
		session:            sess,
		sessionID:          newTunnelSessionID(),
		sessionGeneration:  1,
		outDone:            make(chan struct{}),
		textBuf:            make(map[string]*textEntry),
		activeText:         make(map[string]*textEntry),
		textTick:           time.NewTicker(300 * time.Millisecond),
		textDone:           make(chan struct{}),
		reasoningBuf:       make(map[string]*reasoningEntry),
		sendWaiters:        make(map[string]chan struct{}),
		toolArgs:           make(map[string]string),
		subagentToolMeta:   make(map[string]subagentToolMeta),
		activeReasoning:    make(map[string]string),
		activeReasoningBuf: make(map[string]string),
	}
	b.outCond = sync.NewCond(&b.outMu)
	b.projectionCond = sync.NewCond(&b.projectionMu)

	safego.Go("tunnel.broker.senderLoop", func() { b.senderLoop() })

	safego.Go("tunnel.broker.textFlushLoop", func() { b.textFlushLoop() })

	if sess != nil {
		sess.OnMessage(func(msg GatewayMessage) {
			b.dispatchInbound(msg)
		})
		sess.OnConnected(func(info RelayConnectedState) {
			b.handleRelayConnected(info)
		})
		sess.OnClientDisconnected(func(remaining int) {
			b.NoteRelayClientDisconnected(remaining)
		})
	}

	return b
}

func newTunnelSessionID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err == nil {
		return "sess-" + hex.EncodeToString(buf)
	}
	return fmt.Sprintf("sess-%d", time.Now().UnixNano())
}

type textEntry struct {
	agentID string
	text    string
	kind    string
}

type reasoningEntry struct {
	agentID string
	text    string
}

func (b *Broker) senderLoop() {
	for {
		b.outMu.Lock()
		for len(b.outbound) == 0 {
			select {
			case <-b.outDone:
				b.outMu.Unlock()
				return
			default:
			}
			b.outCond.Wait()
		}
		batch := b.outbound
		b.outbound = nil
		b.outMu.Unlock()

		for _, msg := range batch {

			if b.sendViaTransport(msg) {
				// Unconfirmed channel: mirror to the relay until the mobile has
				// proven it actually reads this DataChannel. With several clients
				// in the room the channel only reaches one of them, so the relay
				// stays in the fan-out path for everybody (the mobile dedupes by
				// EventID).
				if !b.p2pConfirmed.Load() || b.MultiClient() {
					b.sendViaRelay(msg, "mirror")
				}
				b.signalSent(msg.EventID)
				continue
			}
			if !b.sendViaRelay(msg, "send") {
				continue
			}
			b.signalSent(msg.EventID)
		}
	}
}

// sendViaRelay is the relay egress used by senderLoop both for plain relay
// sends and for the unconfirmed-P2P mirror. It reports whether the relay
// accepted the message.
func (b *Broker) sendViaRelay(msg GatewayMessage, what string) bool {
	if b.relaySender != nil {
		if err := b.relaySender(msg); err != nil {
			debug.Log("tunnel", "broker: relay %s %s event=%s failed: %v", what, msg.Type, msg.EventID, err)
			return false
		}
		return true
	}
	if b.session == nil {
		return false
	}
	if err := b.session.Send(msg); err != nil {
		debug.Log("tunnel", "broker: %s %s event=%s failed: %v", what, msg.Type, msg.EventID, err)
		return false
	}
	return true
}

func (b *Broker) sendViaTransport(msg GatewayMessage) bool {
	b.p2pTransportMu.RLock()
	t := b.p2pTransport
	b.p2pTransportMu.RUnlock()
	if t == nil {
		return false
	}
	data, err := json.Marshal(msg)
	if err != nil {
		debug.Log("tunnel", "broker: marshal for p2p, falling back to relay: %v", err)
		return false
	}
	if err := t.Send(data); err != nil {
		debug.Log("tunnel", "broker: p2p send %s event=%s failed, falling back to relay: %v", msg.Type, msg.EventID, err)
		return false
	}
	debug.Log("tunnel", "broker: p2p send %s event=%s ok", msg.Type, msg.EventID)
	return true
}

func (b *Broker) SetP2PTransport(t Transport) {
	b.p2pTransportMu.Lock()
	old := b.p2pTransport
	b.p2pTransport = t
	if t != nil && t != old {
		now := time.Now().UnixNano()
		b.p2pConfirmed.Store(false)
		b.p2pPongSeen.Store(false)
		b.p2pPongCount.Store(0)
		b.p2pOpenedAt.Store(now)
		b.p2pLastUpstreamAt.Store(now)
		b.p2pConfirmCh = make(chan struct{})
	}
	b.p2pTransportMu.Unlock()
	if old != nil && old != t {
		_ = old.Close()
	}
	if t != nil {
		debug.Log("tunnel", "broker: upgraded to P2P transport (unconfirmed until the mobile sends on the channel)")
	} else if old != nil {
		debug.Log("tunnel", "broker: reverted to relay transport")
	}
}

// P2PConfirmCh is closed on the first upstream message the broker receives on
// the current P2P transport. Callers must treat a nil channel as "no
// transport".
func (b *Broker) P2PConfirmCh() <-chan struct{} {
	b.p2pTransportMu.RLock()
	defer b.p2pTransportMu.RUnlock()
	return b.p2pConfirmCh
}

// P2PConfirmed reports whether the mobile has proven it reads the current
// DataChannel.
func (b *Broker) P2PConfirmed() bool {
	return b.p2pConfirmed.Load()
}

// SendP2PKeepalive probes the DataChannel with a `ping`; the mobile (newer
// builds) answers `pong` on the same channel.
func (b *Broker) SendP2PKeepalive() error {
	b.p2pTransportMu.RLock()
	t := b.p2pTransport
	b.p2pTransportMu.RUnlock()
	if t == nil {
		return fmt.Errorf("tunnel: no P2P transport")
	}
	data, err := json.Marshal(GatewayMessage{Type: EventPing})
	if err != nil {
		return err
	}
	return t.Send(data)
}

func (b *Broker) p2pPongs() int32        { return b.p2pPongCount.Load() }
func (b *Broker) p2pPongSupported() bool { return b.p2pPongSeen.Load() }

// noteP2PUpstream records liveness evidence from the mobile on the current
// DataChannel.
func (b *Broker) noteP2PUpstream(msgType string) {
	if !b.HasP2PTransport() {
		return
	}
	b.p2pLastUpstreamAt.Store(time.Now().UnixNano())
	if msgType == CmdPong {
		b.p2pPongSeen.Store(true)
		b.p2pPongCount.Add(1)
	}
	b.p2pTransportMu.Lock()
	first := !b.p2pConfirmed.Load()
	if first {
		b.p2pConfirmed.Store(true)
		if ch := b.p2pConfirmCh; ch != nil {
			close(ch)
		}
	}
	b.p2pTransportMu.Unlock()
	if first {
		debug.Log("tunnel", "broker: P2P confirmed by upstream %s (relay mirror off)", msgType)
	}
}

func (b *Broker) p2pUpgradePending() bool {
	return b.p2pNegotiating.Load() || b.HasP2PTransport()
}

func (b *Broker) SetP2PNegotiating(v bool) {
	b.p2pNegotiating.Store(v)
}

func (b *Broker) HasP2PTransport() bool {
	b.p2pTransportMu.RLock()
	defer b.p2pTransportMu.RUnlock()
	return b.p2pTransport != nil
}

func (b *Broker) TriggerReplayNow() {
	events := b.canonicalReplayEvents()
	if len(events) == 0 {
		debug.Log("tunnel", "broker: triggerReplayNow: no projection events")
		return
	}

	b.SetP2PNegotiating(false)
	debug.Log("tunnel", "broker: triggerReplayNow: replaying %d projection events to relay (mobile dedupes by EventID)", len(events))
	if replayed := b.replayCanonicalEvents(false, events); replayed {
		b.enqueueControl(EventReplayDone, nil)
		b.markRelayReady()
	}
}

func (b *Broker) canonicalReplayEvents() []GatewayMessage {
	b.snapshotMu.RLock()
	provider := b.replayProvider
	b.snapshotMu.RUnlock()
	if provider == nil {
		return nil
	}
	return provider()
}

func (b *Broker) SyncP2PReplay() {
	events := b.canonicalReplayEvents()
	if len(events) == 0 {
		return
	}
	b.p2pTransportMu.RLock()
	t := b.p2pTransport
	b.p2pTransportMu.RUnlock()
	if t == nil {
		return
	}

	b.relayLastEventMu.RLock()
	relayLastID := b.relayLastEventID
	b.relayLastEventMu.RUnlock()
	suffix := events
	if relayLastID != "" {
		for i, ev := range events {
			if ev.EventID == relayLastID {
				suffix = events[i+1:]
				break
			}
		}
	}
	if len(suffix) == 0 {
		debug.Log("tunnel", "broker: syncP2PReplay: no gap (relayLast=%s, local=%d events)", relayLastID, len(events))
		return
	}
	debug.Log("tunnel", "broker: syncP2PReplay: sending %d missed events via P2P (relayLast=%s, local=%d)", len(suffix), relayLastID, len(events))
	for _, msg := range suffix {
		data, err := json.Marshal(msg)
		if err != nil {
			continue
		}
		if err := t.Send(data); err != nil {
			debug.Log("tunnel", "broker: syncP2PReplay send error: %v", err)
			return
		}
	}
	if !b.p2pConfirmed.Load() {
		// The relay recovery replay was skipped because an upgrade was pending;
		// until the mobile proves it reads the channel the gap must also reach
		// it over the relay (senderLoop mirrors every replayed event).
		debug.Log("tunnel", "broker: syncP2PReplay: P2P unconfirmed, mirroring the replay to relay")
		b.TriggerReplayNow()
	}
}

func (b *Broker) HandleP2PMessage(data []byte) {
	var msg GatewayMessage
	if err := json.Unmarshal(data, &msg); err != nil {
		debug.Log("tunnel", "broker: p2p unmarshal error: %v", err)
		return
	}
	b.noteP2PUpstream(msg.Type)
	if msg.Type == CmdPong {
		// keepalive answer, not a command
		return
	}
	b.dispatchInbound(msg)
}

func (b *Broker) SendSignal(signal SignalMessage) error {
	gm, err := EncodeSignalMessage(signal)
	if err != nil {
		return err
	}
	debug.Log("tunnel", "broker: SendSignal type=%s enqueued", signal.Type)
	b.enqueueOut(gm)
	return nil
}

func (b *Broker) textFlushLoop() {
	for {
		select {
		case <-b.textTick.C:
			b.waitProjectionSync()
			b.flushAllText()
			b.flushAllReasoning()
		case <-b.textDone:
			return
		}
	}
}

func (b *Broker) flushAllText() {
	b.textMu.Lock()
	if len(b.textBuf) == 0 {
		b.textMu.Unlock()
		return
	}
	bufs := make(map[string]*textEntry)
	for k, v := range b.textBuf {
		if v.text != "" {
			bufs[k] = v
		}
	}
	for k := range b.textBuf {
		delete(b.textBuf, k)
	}
	b.textMu.Unlock()

	for msgID, entry := range bufs {

		if entry.text == "" {
			continue
		}
		if entry.agentID != "" {
			b.enqueueWithStream(EventSubagentText, msgID, SubagentTextData{AgentID: entry.agentID, ID: msgID, Chunk: entry.text})
		} else {
			b.enqueueWithStream(EventText, msgID, TextData{ID: msgID, Chunk: entry.text, Kind: entry.kind})
		}
	}
}

func (b *Broker) appendTextLocked(msgID, agentID, chunk, kind string) {
	if b.textBuf[msgID] == nil {
		b.textBuf[msgID] = &textEntry{agentID: agentID, kind: kind}
	}
	b.textBuf[msgID].text += chunk
	if kind != "" && b.textBuf[msgID].kind == "" {
		b.textBuf[msgID].kind = kind
	}
	if b.activeText[msgID] == nil {
		b.activeText[msgID] = &textEntry{agentID: agentID, kind: kind}
	}
	b.activeText[msgID].text += chunk
	if kind != "" && b.activeText[msgID].kind == "" {
		b.activeText[msgID].kind = kind
	}
}

func (b *Broker) flushText(msgID string) {
	b.textMu.Lock()
	entry := b.textBuf[msgID]
	if entry == nil || entry.text == "" {
		b.textMu.Unlock()
		return
	}
	delete(b.textBuf, msgID)
	b.textMu.Unlock()

	if entry.agentID != "" {
		b.enqueueWithStream(EventSubagentText, msgID, SubagentTextData{AgentID: entry.agentID, ID: msgID, Chunk: entry.text})
	} else {
		b.enqueueWithStream(EventText, msgID, TextData{ID: msgID, Chunk: entry.text, Kind: entry.kind})
	}
}

func (b *Broker) appendReasoningLocked(msgID, agentID, chunk string) {
	b.reasoningMu.Lock()
	defer b.reasoningMu.Unlock()
	if b.activeReasoning == nil {
		b.activeReasoning = make(map[string]string)
	}
	if b.activeReasoningBuf == nil {
		b.activeReasoningBuf = make(map[string]string)
	}
	if b.reasoningBuf == nil {
		b.reasoningBuf = make(map[string]*reasoningEntry)
	}
	b.activeReasoning[msgID] = agentID
	b.activeReasoningBuf[msgID] += chunk
	if b.reasoningBuf[msgID] == nil {
		b.reasoningBuf[msgID] = &reasoningEntry{agentID: agentID}
	}
	b.reasoningBuf[msgID].text += chunk
}

func (b *Broker) flushAllReasoning() {
	b.reasoningMu.Lock()
	if len(b.reasoningBuf) == 0 {
		b.reasoningMu.Unlock()
		return
	}
	bufs := make(map[string]*reasoningEntry)
	for k, v := range b.reasoningBuf {
		if v.text != "" {
			bufs[k] = v
		}
	}
	for k := range b.reasoningBuf {
		delete(b.reasoningBuf, k)
	}
	b.reasoningMu.Unlock()

	for msgID, entry := range bufs {
		if entry.agentID != "" {
			b.enqueueWithStream(EventSubagentReasoning, msgID, SubagentReasoningData{
				AgentID: entry.agentID, ID: msgID, Chunk: entry.text,
			})
		} else {
			b.enqueueWithStream(EventReasoning, msgID, TextData{ID: msgID, Chunk: entry.text})
		}
	}
}

func (b *Broker) flushReasoning(msgID string) {
	b.reasoningMu.Lock()
	entry := b.reasoningBuf[msgID]
	if entry == nil || entry.text == "" {
		b.reasoningMu.Unlock()
		return
	}
	delete(b.reasoningBuf, msgID)
	b.reasoningMu.Unlock()

	if entry.agentID != "" {
		b.enqueueWithStream(EventSubagentReasoning, msgID, SubagentReasoningData{
			AgentID: entry.agentID, ID: msgID, Chunk: entry.text,
		})
	} else {
		b.enqueueWithStream(EventReasoning, msgID, TextData{ID: msgID, Chunk: entry.text})
	}
}

func (b *Broker) activeTextSnapshot() map[string]textEntry {
	b.textMu.Lock()
	defer b.textMu.Unlock()
	if len(b.activeText) == 0 {
		return nil
	}
	out := make(map[string]textEntry, len(b.activeText))
	for id, entry := range b.activeText {
		if entry == nil || entry.text == "" {
			continue
		}
		out[id] = *entry
	}
	return out
}

func (b *Broker) replayActiveText(active map[string]textEntry) {
	if len(active) == 0 {
		return
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := active[id]
		if entry.agentID != "" {
			b.enqueueWithStream(EventSubagentText, id, SubagentTextData{AgentID: entry.agentID, ID: id, Chunk: entry.text})
		} else {
			b.enqueueWithStream(EventText, id, TextData{ID: id, Chunk: entry.text, Kind: entry.kind})
		}
	}
}

func (b *Broker) activeReasoningSnapshot() map[string]reasoningEntry {
	b.reasoningMu.Lock()
	defer b.reasoningMu.Unlock()
	if len(b.activeReasoningBuf) == 0 {
		return nil
	}
	out := make(map[string]reasoningEntry, len(b.activeReasoningBuf))
	for id, text := range b.activeReasoningBuf {
		if text == "" {
			continue
		}
		out[id] = reasoningEntry{
			agentID: b.activeReasoning[id],
			text:    text,
		}
	}
	return out
}

func (b *Broker) replayActiveReasoning(active map[string]reasoningEntry) {
	if len(active) == 0 {
		return
	}
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		entry := active[id]
		if entry.text == "" {
			continue
		}
		if entry.agentID != "" {
			b.enqueueWithStream(EventSubagentReasoning, id, SubagentReasoningData{
				AgentID: entry.agentID,
				ID:      id,
				Chunk:   entry.text,
			})
		} else {
			b.enqueueWithStream(EventReasoning, id, TextData{ID: id, Chunk: entry.text})
		}
	}
}

func (b *Broker) OnCommand(fn func(cmd GatewayMessage)) {
	b.callbackMu.Lock()
	defer b.callbackMu.Unlock()
	b.onCommand = fn
}

func (b *Broker) OnRelayConnected(fn func(info RelayConnectedState)) {
	b.callbackMu.Lock()
	defer b.callbackMu.Unlock()
	b.onConnect = fn
}

// OnRelayClientDisconnected registers the callback invoked when the relay
// reports a client leaving the room (remaining = clients still connected).
func (b *Broker) OnRelayClientDisconnected(fn func(remaining int)) {
	b.callbackMu.Lock()
	defer b.callbackMu.Unlock()
	b.onClientDisconnected = fn
}

// noteRelayClientConnected updates the room's client count from a relay
// "connected" notice. A relay that reports the count is authoritative;
// otherwise clients are tracked by id when the relay names them, and as a
// monotonic join count as a last resort (older relays never report
// departures, so that count only grows for the lifetime of the share).
func (b *Broker) noteRelayClientConnected(info RelayConnectedState) {
	if info.ClientCount > 0 {
		b.relayClients.Store(int32(info.ClientCount))
		return
	}
	if info.ClientID != "" {
		b.relayClientIDsMu.Lock()
		if b.relayClientIDs == nil {
			b.relayClientIDs = make(map[string]struct{})
		}
		if _, seen := b.relayClientIDs[info.ClientID]; !seen {
			b.relayClientIDs[info.ClientID] = struct{}{}
			b.relayClients.Add(1)
		}
		b.relayClientIDsMu.Unlock()
		return
	}
	b.relayClients.Add(1)
}

// NoteRelayClientDisconnected applies a relay "client_disconnected" notice.
// remaining is the number of clients still in the room (0 = unknown: fall
// back to a decrement).
func (b *Broker) NoteRelayClientDisconnected(remaining int) {
	if remaining > 0 {
		b.relayClients.Store(int32(remaining))
	} else if b.relayClients.Load() > 0 {
		b.relayClients.Add(-1)
	}
	b.callbackMu.RLock()
	fn := b.onClientDisconnected
	b.callbackMu.RUnlock()
	if fn != nil {
		fn(b.RelayClientCount())
	}
}

// RelayClientCount is the number of mobile clients currently in the share
// room as far as the relay has told us.
func (b *Broker) RelayClientCount() int { return int(b.relayClients.Load()) }

// MultiClient reports whether more than one mobile client is in the share
// room. The P2P DataChannel can only serve one of them, so the relay must
// stay in the fan-out path.
func (b *Broker) MultiClient() bool { return b.relayClients.Load() > 1 }

func (b *Broker) SetSnapshotProvider(fn func() BrokerSnapshot) {
	b.snapshotMu.Lock()
	defer b.snapshotMu.Unlock()
	b.snapshotProvider = fn
}

func (b *Broker) SetReplayProvider(fn func() []GatewayMessage) {
	b.snapshotMu.Lock()
	defer b.snapshotMu.Unlock()
	b.replayProvider = fn
}

func (b *Broker) SetEventRecorder(fn func(msg GatewayMessage)) {
	b.snapshotMu.Lock()
	defer b.snapshotMu.Unlock()
	b.eventRecorder = fn
}

func (b *Broker) Stop() {
	b.stopOnce.Do(func() {
		b.textTick.Stop()
		close(b.textDone)
		close(b.outDone)
		b.outCond.Broadcast()
		b.fleetWanted.Store(false)
	})
}

func (b *Broker) SessionID() string {
	b.sessionMu.RLock()
	defer b.sessionMu.RUnlock()
	return b.sessionID
}

func (b *Broker) AuthorityEpoch() uint64 {
	b.sessionMu.RLock()
	defer b.sessionMu.RUnlock()
	if b.sessionGeneration == 0 {
		return 1
	}
	return b.sessionGeneration
}

func (b *Broker) sessionState() (string, uint64) {
	b.sessionMu.RLock()
	defer b.sessionMu.RUnlock()
	return b.sessionID, b.sessionGeneration
}

func (b *Broker) isSessionStateCurrent(sessionID string, generation uint64) bool {
	b.sessionMu.RLock()
	defer b.sessionMu.RUnlock()
	return b.sessionID == sessionID && b.sessionGeneration == generation
}

func (b *Broker) resetSession() string {
	b.sessionMu.Lock()
	defer b.sessionMu.Unlock()
	b.sessionID = newTunnelSessionID()
	if b.sessionGeneration == 0 {
		b.sessionGeneration = 1
	} else {
		b.sessionGeneration++
	}
	b.nextEvent.Store(0)
	b.clientProjectionSeeded.Store(false)

	b.projectionHashCacheMu.Lock()
	b.projectionHashCache = ""
	b.projectionHashCacheMu.Unlock()
	return b.sessionID
}

func (b *Broker) SendSessionInfo(data SessionInfoData) {
	b.sessionMu.Lock()

	if data.Title == "" && b.cachedSessionInfo.Title != "" {
		data.Title = b.cachedSessionInfo.Title
	}
	b.cachedSessionInfo = data
	b.sessionMu.Unlock()
	b.enqueue(EventSessionInfo, data)
}

func (b *Broker) SendLanguageChange(lang string) {
	b.enqueue(EventLanguageChange, LanguageChangeData{Language: lang})
}

func (b *Broker) SendThemeChange(theme string) {
	b.enqueue(EventThemeChange, ThemeChangeData{Theme: theme})
}

func (b *Broker) SendSnapshot(snapshot BrokerSnapshot) {
	if snapshot.SessionInfo != (SessionInfoData{}) {
		b.sessionMu.RLock()
		cachedTitle := b.cachedSessionInfo.Title
		b.sessionMu.RUnlock()
		if snapshot.SessionInfo.Title == "" && cachedTitle != "" {
			snapshot.SessionInfo.Title = b.cachedSessionInfo.Title
		}
		b.SendSessionInfo(snapshot.SessionInfo)
	}
	if len(snapshot.History) > 0 {
		b.SeedHistory(snapshot.History)
	}
	for _, ev := range snapshot.ExtraEvents {
		b.enqueueSnapshotEvent(ev)
	}
	if snapshot.Status.Status != "" {
		b.statusMu.Lock()
		b.currentStatus = snapshot.Status
		b.hasCurrentStatus = true
		b.statusMu.Unlock()
		b.enqueue(EventStatus, snapshot.Status)
	}
	if snapshot.Activity.Activity != "" {
		b.activityMu.Lock()
		b.currentActivity = snapshot.Activity
		b.hasCurrentActivity = true
		b.activityMu.Unlock()
		b.enqueue(EventActivity, snapshot.Activity)
	}
}

func (b *Broker) SendSnapshotFromProvider() {
	b.snapshotMu.RLock()
	provider := b.snapshotProvider
	b.snapshotMu.RUnlock()
	if provider == nil {
		return
	}
	b.SendSnapshot(provider())
}

func (b *Broker) ResetSession() {
	b.resetSessionAndEnqueue(true)
}

func (b *Broker) BindSession(sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	b.sessionMu.Lock()
	changed := b.sessionID != sessionID
	b.sessionID = sessionID
	if changed {
		if b.sessionGeneration == 0 {
			b.sessionGeneration = 1
		} else {
			b.sessionGeneration++
		}
		b.nextEvent.Store(0)
		b.clientProjectionSeeded.Store(false)

		b.projectionHashCacheMu.Lock()
		b.projectionHashCache = ""
		b.projectionHashCacheMu.Unlock()
	} else if b.sessionGeneration == 0 {
		b.sessionGeneration = 1
	}
	b.sessionMu.Unlock()
	return changed
}

func (b *Broker) SetAuthorityEpoch(epoch uint64) {
	if epoch == 0 {
		epoch = 1
	}
	b.sessionMu.Lock()
	b.sessionGeneration = epoch
	b.sessionMu.Unlock()
}

func (b *Broker) SwitchSession(sessionID string) {
	if !b.BindSession(sessionID) && strings.TrimSpace(sessionID) == "" {
		return
	}

	b.toolMu.Lock()
	b.toolArgs = make(map[string]string)
	b.subagentToolMeta = make(map[string]subagentToolMeta)
	b.toolMu.Unlock()

	b.statusMu.Lock()
	b.currentStatus = StatusData{}
	b.hasCurrentStatus = false
	b.statusMu.Unlock()

	b.activityMu.Lock()
	b.currentActivity = ActivityData{}
	b.hasCurrentActivity = false
	b.activityMu.Unlock()

	b.clientReplayMu.Lock()
	b.clientReplayInFlight = false
	b.clientReplayMu.Unlock()

	b.sendActiveSession(sessionID)
	b.resetProjectionAndEnqueue(true)
	b.markRelayReady()
}

func (b *Broker) AnnounceActiveSession(sessionID string) {
	if !b.BindSession(sessionID) && strings.TrimSpace(sessionID) == "" {
		return
	}
	b.sendActiveSession(sessionID)
	b.markRelayReady()
}

func (b *Broker) activeSessionBarrier() (string, int64, string) {
	b.flushAllText()
	ordinal := b.nextEvent.Load()
	eventID := ""
	if ordinal > 0 {
		eventID = fmt.Sprintf("ev-%09d", ordinal)
	}

	b.projectionHashCacheMu.RLock()
	hash := b.projectionHashCache
	b.projectionHashCacheMu.RUnlock()
	return eventID, ordinal, hash
}

func (b *Broker) sendActiveSession(sessionID string) {
	if b == nil || b.session == nil {
		return
	}
	barrierEventID, barrierOrdinal, projectionHash := b.activeSessionBarrier()

	b.sessionMu.RLock()
	info := b.cachedSessionInfo
	b.sessionMu.RUnlock()
	_ = b.session.SendActiveSessionWithParams(sessionID, b.AuthorityEpoch(), barrierEventID, barrierOrdinal, projectionHash, info.Workspace, info.Provider, info.Model)
}

func (b *Broker) sendActiveSessionWithMode(sessionID, mode string) {
	if b == nil || b.session == nil {
		return
	}
	barrierEventID, barrierOrdinal, projectionHash := b.activeSessionBarrier()

	b.sessionMu.RLock()
	info := b.cachedSessionInfo
	b.sessionMu.RUnlock()
	_ = b.session.SendActiveSessionWithMode(sessionID, mode, b.AuthorityEpoch(), barrierEventID, barrierOrdinal, projectionHash, info.Workspace, info.Provider, info.Model)
}

func (b *Broker) markRelayReady() {
	if b == nil || b.session == nil {
		return
	}
	_ = b.session.SendServerReady(b.AuthorityEpoch())
}

func (b *Broker) resetSessionAndEnqueue(clearActive bool) {
	b.resetSession()
	b.resetProjectionAndEnqueue(clearActive)
}

func (b *Broker) resetProjectionAndEnqueue(clearActive bool) {

	b.textMu.Lock()
	b.textBuf = make(map[string]*textEntry)
	if clearActive {
		b.activeText = make(map[string]*textEntry)
	}
	b.textMu.Unlock()
	b.reasoningMu.Lock()
	b.activeReasoning = make(map[string]string)
	b.activeReasoningBuf = make(map[string]string)
	b.reasoningMu.Unlock()
	b.enqueueControl(EventSnapshotReset, nil)
}

func (b *Broker) PushSharingStopped() {
	b.enqueue("sharing_stopped", nil)
}

func (b *Broker) StopSharingGracefully(timeout time.Duration) {
	if b == nil {
		return
	}
	b.flushAllText()
	dataBytes, err := json.Marshal(nil)
	if err == nil {
		msg, wait := b.enqueueWithBytes("sharing_stopped", "", dataBytes, false, true)
		if msg.Type != "" && wait != nil {
			timer := time.NewTimer(timeout)
			select {
			case <-wait:
			case <-timer.C:
				debug.Log("tunnel", "broker: timed out waiting to enqueue sharing_stopped event=%s", msg.EventID)
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
	b.Stop()
	if b.session != nil {
		b.session.DestroyGracefully(timeout)
	}
}

func (b *Broker) handleRelayConnected(info RelayConnectedState) {
	if info.Role == "client" {
		b.noteRelayClientConnected(info)
	}
	b.callbackMu.RLock()
	fn := b.onConnect
	b.callbackMu.RUnlock()
	if fn != nil {
		fn(info)
	}
	currentSessionID, currentGeneration := b.sessionState()
	if info.Role == "client" {
		if info.ProtocolVersion != 0 && info.ProtocolVersion < ShareProtocolV3 {
			debug.Log("tunnel", "broker: rejecting unsupported relay client protocol=%d session=%q", info.ProtocolVersion, currentSessionID)
			return
		}
		// Nothing of the Room is sent on connect (peer-agents #19): the relay
		// consumes resume_hello, so the fleet cursor cannot ride the connect
		// handshake, and a client that never asked for the Room must not see
		// its frames at all (fleetWanted, broker_fleet.go). A fleet-aware app
		// sends fleet_resume with its own cursor right after `connected` and
		// gets the roster, the Room stream and one fleet_replay_done from it.

		if b.clientProjectionSeeded.Load() && b.trustRelayHistory(info, currentSessionID) {
			b.bumpNextEvent(info.LastEventID)
			b.flushAllText()
			return
		}

		if b.p2pUpgradePending() && !b.MultiClient() {

			b.relayLastEventMu.Lock()
			b.relayLastEventID = info.LastEventID
			b.relayLastEventMu.Unlock()
			debug.Log("tunnel", "broker: skipping relay recovery replay (P2P upgrade pending), relay count=%d lastEvent=%s", info.HistoryCount, info.LastEventID)
			return
		}
		b.snapshotMu.RLock()
		provider := b.snapshotProvider
		b.snapshotMu.RUnlock()
		if provider == nil {
			return
		}
		if !b.beginClientReplaySync(info, currentSessionID, currentGeneration) {
			debug.Log("tunnel", "broker: coalescing duplicate client replay sync for session=%q count=%d", currentSessionID, info.HistoryCount)
			return
		}
		b.beginProjectionSync()
		safego.Go("tunnel.broker.clientReplay", func() {
			defer b.endProjectionSync()
			defer b.endClientReplaySync()
			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}

			plan, events := b.relayRecoveryPlan(info, currentSessionID)
			debug.Log("tunnel", "broker: client connected recovery plan trusted=%t reset=%t suffix_from=%d relay session=%q count=%d local session=%q", plan.trusted, plan.reset, plan.replayFrom, info.SessionID, info.HistoryCount, currentSessionID)
			if plan.trusted {

				b.bumpNextEvent(info.LastEventID)
				b.flushAllText()
				if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
					return
				}
				b.snapshotMu.RLock()
				provider := b.snapshotProvider
				b.snapshotMu.RUnlock()
				if provider != nil {
					if snapshot, ok := b.currentSnapshot(provider); ok {
						if snapshot.SessionInfo != (SessionInfoData{}) {
							b.enqueue(EventSessionInfo, snapshot.SessionInfo)
						}
					}
				}
				if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
					return
				}
				b.sendActiveSession(currentSessionID)
				b.enqueueWithStream(EventReplayDone, "", nil)
				b.clientProjectionSeeded.Store(true)
				return
			}
			b.flushAllText()
			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}

			if plan.reset {
				b.sendActiveSessionWithMode(currentSessionID, ActiveSessionModeReplaceHistory)
			} else {
				b.sendActiveSession(currentSessionID)
			}
			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}

			suffix := events
			if plan.replayFrom < len(events) {
				suffix = events[plan.replayFrom:]
			} else {
				suffix = nil
			}
			// D4 (S4#43): a client joining an empty relay room gets the newest
			// events within the join bounds, without tool bodies - not the whole
			// projection since the share started.
			suffix = b.boundJoinReplay(suffix)
			if len(suffix) > 0 {
				if replayed := b.replayCanonicalEvents(true, suffix); replayed {
					b.enqueueControl(EventReplayDone, nil)
					b.clientProjectionSeeded.Store(true)
					return
				}
			}

			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}
			activeText := b.activeTextSnapshot()
			activeReasoning := b.activeReasoningSnapshot()
			snapshot, ok := b.currentSnapshot(provider)
			if !ok {
				return
			}
			b.enqueueControl(EventSnapshotReset, nil)
			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}
			b.sendSnapshotDirect(snapshot)
			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}
			b.replayActiveText(activeText)
			if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
				return
			}
			b.replayActiveReasoning(activeReasoning)
			b.enqueueControl(EventReplayDone, nil)
			b.clientProjectionSeeded.Store(true)
		})
		return
	}
	if info.Role != "server" {
		return
	}

	b.beginProjectionSync()
	safego.Go("tunnel.broker.relayReplay", func() {
		defer b.endProjectionSync()
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		plan, events := b.relayRecoveryPlan(info, currentSessionID)
		if plan.trusted {
			if info.LastEventID != "" {
				b.bumpNextEvent(info.LastEventID)
			}
			b.markRelayReady()

			b.sendActiveSession(currentSessionID)
			return
		}
		b.snapshotMu.RLock()
		provider := b.snapshotProvider
		b.snapshotMu.RUnlock()
		if provider == nil {
			return
		}
		snapshot := provider()
		if snapshot.Status.Status == "" {
			if status, ok := b.CurrentStatus(); ok {
				snapshot.Status = status
			}
		}
		if snapshot.Activity.Activity == "" {
			if activity, ok := b.CurrentActivity(); ok {
				snapshot.Activity = activity
			}
		}
		if snapshot.SessionInfo == (SessionInfoData{}) && len(snapshot.History) == 0 && len(snapshot.ExtraEvents) == 0 && snapshot.Status.Status == "" && snapshot.Activity.Activity == "" {
			return
		}
		debug.Log("tunnel", "broker: relay recovery plan trusted=%t reset=%t suffix_from=%d relay session=%q count=%d local session=%q", plan.trusted, plan.reset, plan.replayFrom, info.SessionID, info.HistoryCount, currentSessionID)
		b.flushAllText()
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		if plan.reset {
			b.sendActiveSessionWithMode(currentSessionID, ActiveSessionModeReplaceHistory)
		} else {
			b.sendActiveSession(currentSessionID)
		}
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		if plan.replayFrom < len(events) {
			events = events[plan.replayFrom:]
		} else {
			events = nil
		}
		if replayed := b.replayCanonicalEvents(false, events); replayed {
			b.enqueueControl(EventReplayDone, nil)
			b.markRelayReady()
			return
		}
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		activeText := b.activeTextSnapshot()
		activeReasoning := b.activeReasoningSnapshot()
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		b.sendSnapshotDirect(snapshot)
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		b.replayActiveText(activeText)
		if !b.isSessionStateCurrent(currentSessionID, currentGeneration) {
			return
		}
		b.replayActiveReasoning(activeReasoning)
		b.markRelayReady()
	})
}

func (b *Broker) beginClientReplaySync(info RelayConnectedState, sessionID string, generation uint64) bool {
	b.clientReplayMu.Lock()
	defer b.clientReplayMu.Unlock()
	next := &pendingClientReplay{
		info:       info,
		sessionID:  sessionID,
		generation: generation,
	}
	if b.clientReplayInFlight {
		if b.activeClientReplay != nil &&
			b.activeClientReplay.info == info &&
			b.activeClientReplay.sessionID == sessionID &&
			b.activeClientReplay.generation == generation {
			return false
		}
		b.pendingClientReplay = next
		return false
	}
	b.activeClientReplay = next
	b.pendingClientReplay = nil
	b.clientReplayInFlight = true
	return true
}

func (b *Broker) endClientReplaySync() {
	b.clientReplayMu.Lock()
	b.clientReplayInFlight = false
	b.activeClientReplay = nil
	pending := b.pendingClientReplay
	b.pendingClientReplay = nil
	b.clientReplayMu.Unlock()
	if pending == nil {
		return
	}
	next := *pending
	safego.Go("tunnel.broker.clientReplayDeferred", func() {
		b.waitProjectionSync()
		if !b.isSessionStateCurrent(next.sessionID, next.generation) {
			return
		}
		b.handleRelayConnected(next.info)
	})
}

type relayRecoveryPlan struct {
	trusted    bool
	reset      bool
	replayFrom int
}

func (b *Broker) trustRelayHistory(info RelayConnectedState, currentSessionID string) bool {
	if info.SessionID != currentSessionID {
		return false
	}
	if info.AuthorityEpoch == 0 || info.AuthorityEpoch != b.AuthorityEpoch() {
		return false
	}
	events, available := b.canonicalReplayState()
	if !available {
		return false
	}
	if len(events) != info.HistoryCount {
		return relayHoldsNewestSuffix(info, events)
	}
	if ProjectionHash(events) != strings.TrimSpace(info.ProjectionHash) {
		return false
	}
	if len(events) == 0 {
		return strings.TrimSpace(info.LastEventID) == ""
	}
	lastEventID := events[len(events)-1].EventID
	return lastEventID != "" && lastEventID == info.LastEventID
}

// relayHoldsNewestSuffix reports whether the relay's history is exactly the
// newest HistoryCount of our events. The relay bounds its room buffer
// (ggcode-relay maxRoomHistoryEvents), so a session longer than that bound
// reconnects with a shorter relay history even though the relay is missing
// nothing we still expect it to hold. Treated as a mismatch, that forced a
// full replace_history re-upload on every reconnect of a long session.
func relayHoldsNewestSuffix(info RelayConnectedState, events []GatewayMessage) bool {
	n := info.HistoryCount
	if n <= 0 || n >= len(events) || strings.TrimSpace(info.LastEventID) == "" {
		return false
	}
	if strings.TrimSpace(info.ProjectionHash) == "" || ProjectionHashSuffix(events, n) != strings.TrimSpace(info.ProjectionHash) {
		return false
	}
	ordered := append([]GatewayMessage(nil), events...)
	SortReplayEvents(ordered)
	return ordered[len(ordered)-1].EventID == info.LastEventID
}

func (b *Broker) relayRecoveryPlan(info RelayConnectedState, currentSessionID string) (relayRecoveryPlan, []GatewayMessage) {
	events, available := b.canonicalReplayState()

	if available && len(events) > 0 {
		h := ProjectionHash(events)
		b.projectionHashCacheMu.Lock()
		b.projectionHashCache = h
		b.projectionHashCacheMu.Unlock()
	}
	if !available {
		return relayRecoveryPlan{reset: info.HistoryCount > 0}, nil
	}
	currentAuthority := b.AuthorityEpoch()
	debug.Log("tunnel", "broker: recovery plan inputs: relayEpoch=%d localEpoch=%d relaySession=%q localSession=%q relayCount=%d localCount=%d relayLastEvent=%q relayHash=%q",
		info.AuthorityEpoch, currentAuthority, info.SessionID, currentSessionID, info.HistoryCount, len(events), info.LastEventID, info.ProjectionHash)
	if info.AuthorityEpoch == 0 || info.AuthorityEpoch != currentAuthority {

		if info.SessionID == currentSessionID &&
			info.HistoryCount > 0 && info.HistoryCount <= len(events) &&
			strings.TrimSpace(info.ProjectionHash) != "" &&
			strings.TrimSpace(info.LastEventID) != "" {
			prefixHash := ProjectionHashPrefix(events, info.HistoryCount)
			localLastAtCount := events[info.HistoryCount-1].EventID
			debug.Log("tunnel", "broker: epoch mismatch hash check: localPrefix=%q relayHash=%q localLastAtCount=%q relayLastEvent=%q match=%t",
				prefixHash, info.ProjectionHash, localLastAtCount, info.LastEventID,
				prefixHash == strings.TrimSpace(info.ProjectionHash) && localLastAtCount == info.LastEventID)
			if prefixHash == strings.TrimSpace(info.ProjectionHash) &&
				localLastAtCount == info.LastEventID {
				debug.Log("tunnel", "broker: authority epoch mismatch but projection hash verified, trusting relay history")
				if info.HistoryCount == len(events) {
					return relayRecoveryPlan{trusted: true}, events
				}
				return relayRecoveryPlan{replayFrom: info.HistoryCount}, events
			}
		}
		if len(events) == 0 && info.HistoryCount == 0 {
			return relayRecoveryPlan{trusted: true}, events
		}
		return relayRecoveryPlan{reset: info.HistoryCount > 0, replayFrom: 0}, events
	}
	if info.SessionID != currentSessionID {
		return relayRecoveryPlan{reset: info.HistoryCount > 0, replayFrom: 0}, events
	}
	if len(events) == 0 {
		if info.HistoryCount == 0 && strings.TrimSpace(info.LastEventID) == "" && strings.TrimSpace(info.ProjectionHash) == "" {
			return relayRecoveryPlan{trusted: true}, nil
		}
		return relayRecoveryPlan{reset: true, replayFrom: 0}, nil
	}
	if info.HistoryCount == 0 {
		return relayRecoveryPlan{replayFrom: 0}, events
	}
	if relayHoldsNewestSuffix(info, events) {
		// The relay capped its buffer and holds our newest events: nothing to
		// re-upload, the older events were dropped by design.
		return relayRecoveryPlan{trusted: true}, events
	}
	if info.HistoryCount > len(events) || info.LastEventID == "" {
		return relayRecoveryPlan{reset: true, replayFrom: 0}, events
	}
	prefixHash := ProjectionHashPrefix(events, info.HistoryCount)
	if prefixHash == "" || prefixHash != strings.TrimSpace(info.ProjectionHash) {
		return relayRecoveryPlan{reset: true, replayFrom: 0}, events
	}
	last := events[info.HistoryCount-1].EventID
	if last == "" || last != info.LastEventID {
		return relayRecoveryPlan{reset: true, replayFrom: 0}, events
	}
	if info.HistoryCount == len(events) {
		return relayRecoveryPlan{trusted: true}, events
	}
	return relayRecoveryPlan{replayFrom: info.HistoryCount}, events
}

func (b *Broker) currentSnapshot(provider func() BrokerSnapshot) (BrokerSnapshot, bool) {
	if provider == nil {
		return BrokerSnapshot{}, false
	}
	snapshot := provider()
	if snapshot.Status.Status == "" {
		if status, ok := b.CurrentStatus(); ok {
			snapshot.Status = status
		}
	}
	if snapshot.Activity.Activity == "" {
		if activity, ok := b.CurrentActivity(); ok {
			snapshot.Activity = activity
		}
	}
	if snapshot.SessionInfo == (SessionInfoData{}) && len(snapshot.History) == 0 && len(snapshot.ExtraEvents) == 0 && snapshot.Status.Status == "" && snapshot.Activity.Activity == "" {
		return BrokerSnapshot{}, false
	}
	return snapshot, true
}

func (b *Broker) PushUserMessage(text string) {
	b.PushUserMessageData(MessageData{Text: text})
}

func (b *Broker) PushUserMessageData(data MessageData) {
	b.waitProjectionSync()
	// #5633: strip LLM-facing mid-run guidance preamble before wire + record
	b.enqueue(EventUserMessage, StripUserMessageData(data))
}

func (b *Broker) PushSystemMessage(text string) {
	b.PushSystemMessageData(MessageData{Text: text})
}

func (b *Broker) PushSystemMessageData(data MessageData) {
	b.waitProjectionSync()
	b.enqueue(EventSystemMessage, data)
}

func (b *Broker) PushText(id, chunk string) {
	b.waitProjectionSync()
	b.textMu.Lock()
	b.appendTextLocked(id, "", chunk, "")
	b.textMu.Unlock()
}

func (b *Broker) PushTextData(data TextData) {
	b.waitProjectionSync()
	b.textMu.Lock()
	b.appendTextLocked(data.ID, "", data.Chunk, data.Kind)
	b.textMu.Unlock()
}

func (b *Broker) PushTextDone(id string) {
	b.waitProjectionSync()

	b.flushText(id)
	b.enqueueWithStream(EventTextDone, id, TextData{ID: id, Done: true})
	b.textMu.Lock()
	delete(b.activeText, id)
	b.textMu.Unlock()
}

func (b *Broker) PushReasoning(id, chunk string) {
	b.waitProjectionSync()
	if strings.TrimSpace(id) == "" || chunk == "" {
		return
	}
	b.appendReasoningLocked(id, "", chunk)
}

func (b *Broker) PushReasoningDone(id string) {
	b.waitProjectionSync()
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}

	b.flushReasoning(id)
	b.reasoningMu.Lock()
	agentID, ok := b.activeReasoning[id]
	if ok {
		delete(b.activeReasoning, id)
		delete(b.activeReasoningBuf, id)
	}
	b.reasoningMu.Unlock()
	if !ok {
		return
	}
	if agentID != "" {
		b.enqueueWithStream(EventSubagentReasoningDone, id, SubagentReasoningData{AgentID: agentID, ID: id, Done: true})
		return
	}
	b.enqueueWithStream(EventReasoningDone, id, TextData{ID: id, Done: true})
}

func (b *Broker) PushStatus(status, message string) {
	b.waitProjectionSync()
	b.statusMu.Lock()
	if b.hasCurrentStatus && b.currentStatus.Status == status && b.currentStatus.Message == message {
		b.statusMu.Unlock()
		return
	}
	b.currentStatus = StatusData{Status: status, Message: message}
	b.hasCurrentStatus = status != ""
	b.statusMu.Unlock()
	b.enqueue(EventStatus, StatusData{Status: status, Message: message})
}

func (b *Broker) CurrentStatus() (StatusData, bool) {
	b.statusMu.RLock()
	defer b.statusMu.RUnlock()
	return b.currentStatus, b.hasCurrentStatus
}

func (b *Broker) PushActivity(activity string) {
	b.waitProjectionSync()
	b.activityMu.Lock()
	if b.hasCurrentActivity && b.currentActivity.Activity == activity {
		b.activityMu.Unlock()
		return
	}
	b.currentActivity = ActivityData{Activity: activity}
	b.hasCurrentActivity = activity != ""
	b.activityMu.Unlock()
	b.enqueue(EventActivity, ActivityData{Activity: activity})
}

func (b *Broker) CurrentActivity() (ActivityData, bool) {
	b.activityMu.RLock()
	defer b.activityMu.RUnlock()
	return b.currentActivity, b.hasCurrentActivity
}

func (b *Broker) PushToolCall(toolID, toolName, displayName, args, detail string) {
	b.waitProjectionSync()
	if toolID != "" {
		b.toolMu.Lock()
		if b.toolArgs == nil {
			b.toolArgs = make(map[string]string)
		}
		b.toolArgs[toolID] = args
		b.toolMu.Unlock()
	}
	b.enqueueWithStream(EventToolCall, toolID, ToolCallData{
		ToolID:      toolID,
		ToolName:    toolName,
		DisplayName: displayName,
		Args:        args,
		Detail:      detail,
	})
}

func (b *Broker) PushToolResult(toolID, toolName, result string, isError bool) {
	b.waitProjectionSync()
	rawArgs := ""
	if toolID != "" {
		b.toolMu.Lock()
		rawArgs = b.toolArgs[toolID]
		delete(b.toolArgs, toolID)
		b.toolMu.Unlock()
	}
	payload := ToolResultData{ToolID: toolID, ToolName: toolName, Result: result, IsError: isError}
	if present, ok := toolpkg.DescribeToolResult(toolName, rawArgs, result, isError); ok {
		payload.Summary = present.Summary
		payload.Payload = present.Payload
		payload.PayloadMode = present.PayloadMode
	} else {
		applyTextPayloadFallback(&payload.Summary, &payload.Payload, &payload.PayloadMode, result)
	}
	b.enqueueWithStream(EventToolResult, toolID, payload)
}

func applyTextPayloadFallback(summary, payload *string, payloadMode *string, result string) {
	*summary = tunnelCompactSingleLine(result)
	*payload = result
	*payloadMode = "text"
}

func tunnelCompactSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > 120 {
		return string([]rune(s)[:120]) + "..."
	}
	return s
}

func (b *Broker) PushApprovalRequest(id, toolName, input string) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventApprovalRequest, id, ApprovalRequestData{ID: id, ToolName: toolName, Input: input})
	// The home agent's dialog is an approval card too: it takes the push path,
	// named after the home agent once the broker has seen its agent_spawn.
	b.pushNotification(NotificationData{Kind: NotifyApproval, Agent: b.fleetHomeName(), ID: id, Text: oneLine(toolName+" "+input, notificationMaxRunes)})
}

func (b *Broker) PushApprovalResult(id, decision string) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventApprovalResult, id, map[string]string{"id": id, "decision": decision})
}

func (b *Broker) PushError(message string) {
	b.waitProjectionSync()
	b.enqueue(EventError, ErrorData{Message: message})
}

func (b *Broker) PushServerAck(messageID string) {
	if messageID == "" {
		return
	}
	dataBytes, err := json.Marshal(AckData{MessageID: messageID})
	if err != nil {
		debug.Log("tunnel", "broker: marshal error for %s: %v", EventServerAck, err)
		return
	}

	b.enqueueWithBytes(EventServerAck, "", dataBytes, false, false)
}

func (b *Broker) PushAskUserRequest(id, title string, questions []AskUserQuestion) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventAskUserRequest, id, AskUserRequestData{ID: id, Title: title, Questions: questions})
}

func (b *Broker) PushAskUserResponse(id, status string, answers []AskUserAnswer) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventAskUserResponse, id, AskUserResponseData{ID: id, Status: status, Answers: answers})
}

func (b *Broker) PushSubagentSpawn(agentID, name, task, color, parentID string) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventSubagentSpawn, agentID, SubagentSpawnData{
		AgentID: agentID, Name: name, Task: task, Color: color, ParentID: parentID,
	})
}

func (b *Broker) PushSubagentText(agentID, msgID, chunk string, done bool) {
	b.waitProjectionSync()
	if !done {
		b.textMu.Lock()
		b.appendTextLocked(msgID, agentID, chunk, "")
		b.textMu.Unlock()
	} else {
		b.flushText(msgID)
		b.textMu.Lock()
		delete(b.activeText, msgID)
		b.textMu.Unlock()
	}
}

func (b *Broker) PushSubagentReasoning(agentID, msgID, chunk string, done bool) {
	b.waitProjectionSync()
	if strings.TrimSpace(msgID) == "" {
		return
	}
	if chunk != "" {
		b.appendReasoningLocked(msgID, agentID, chunk)
	}
	if done {
		b.PushReasoningDone(msgID)
	}
}

func (b *Broker) PushSubagentStatus(agentID, status, message string) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventSubagentStatus, agentID, SubagentStatusData{AgentID: agentID, Status: status, Message: message})
}

func (b *Broker) PushSubagentComplete(agentID, name, summary string, success bool) {
	b.waitProjectionSync()
	b.enqueueWithStream(EventSubagentComplete, agentID, SubagentCompleteData{
		AgentID: agentID, Name: name, Summary: summary, Success: success,
	})
}

// PushFleetEvent publishes one fleet event to the share's clients the way
// the subagent_* events travel: a recorded gateway message with an event id
// (so a reconnecting client's last_event_id replay carries it), the agent as
// the stream id ("room" for a Room message, "board" / "focus" for the
// fleet-wide kinds). PushFleetFrame is the fuller form: it carries the
// event's cursor and time and drives the notification path (broker_fleet.go).
func (b *Broker) PushFleetEvent(kind, stream string, data interface{}) {
	b.PushFleetFrame(peers.FleetEvent{Kind: kind, Agent: stream, Data: data})
}

func (b *Broker) PushSubagentToolCall(agentID, toolID, toolName, displayName, args, detail string) {
	b.waitProjectionSync()
	streamID := toolID
	if streamID == "" {
		streamID = fmt.Sprintf("%s-tool", agentID)
	}
	b.toolMu.Lock()
	if b.subagentToolMeta == nil {
		b.subagentToolMeta = make(map[string]subagentToolMeta)
	}
	b.subagentToolMeta[fmt.Sprintf("%s:%s", agentID, streamID)] = subagentToolMeta{
		RawArgs:     args,
		DisplayName: displayName,
		Detail:      detail,
	}
	b.toolMu.Unlock()
	b.enqueueWithStream(EventSubagentToolCall, streamID, SubagentToolCallData{
		AgentID:     agentID,
		ToolID:      toolID,
		ToolName:    toolName,
		DisplayName: displayName,
		Args:        args,
		Detail:      detail,
	})
}

func (b *Broker) PushSubagentToolResult(agentID, toolID, toolName, displayName, detail, result string, isError bool) {
	b.waitProjectionSync()
	streamID := toolID
	if streamID == "" {
		streamID = fmt.Sprintf("%s-tool", agentID)
	}
	meta := subagentToolMeta{}
	key := fmt.Sprintf("%s:%s", agentID, streamID)
	b.toolMu.Lock()
	meta = b.subagentToolMeta[key]
	delete(b.subagentToolMeta, key)
	b.toolMu.Unlock()
	if displayName == "" {
		displayName = meta.DisplayName
	}
	if detail == "" {
		detail = meta.Detail
	}
	payload := SubagentToolResultData{
		AgentID:     agentID,
		ToolID:      toolID,
		ToolName:    toolName,
		DisplayName: displayName,
		Detail:      detail,
		Result:      result,
		IsError:     isError,
	}
	if present, ok := toolpkg.DescribeToolResult(toolName, meta.RawArgs, result, isError); ok {
		payload.Summary = present.Summary
		payload.Payload = present.Payload
		payload.PayloadMode = present.PayloadMode
	} else {
		applyTextPayloadFallback(&payload.Summary, &payload.Payload, &payload.PayloadMode, result)
	}
	b.enqueueWithStream(EventSubagentToolResult, streamID, SubagentToolResultData{
		AgentID:     payload.AgentID,
		ToolID:      payload.ToolID,
		ToolName:    payload.ToolName,
		DisplayName: payload.DisplayName,
		Detail:      payload.Detail,
		Result:      payload.Result,
		Summary:     payload.Summary,
		Payload:     payload.Payload,
		PayloadMode: payload.PayloadMode,
		IsError:     payload.IsError,
	})
}

func (b *Broker) NextMessageID() string {
	return fmt.Sprintf("msg-%d", msgCount.Add(1))
}

var msgCount atomic.Int64

type HistoryEntry struct {
	Role        string `json:"role"`
	Content     string `json:"content"`
	DisplayText string `json:"display_text,omitempty"`
	Kind        string `json:"kind,omitempty"`

	ToolID          string `json:"tool_id,omitempty"`
	ToolName        string `json:"tool_name,omitempty"`
	ToolDisplayName string `json:"tool_display_name,omitempty"`
	ToolArgs        string `json:"tool_args,omitempty"`
	ToolDetail      string `json:"tool_detail,omitempty"`
	Result          string `json:"result,omitempty"`
	IsError         bool   `json:"is_error,omitempty"`
}

func (b *Broker) SeedHistory(messages []HistoryEntry) {
	for _, entry := range messages {
		switch entry.Role {
		case "user":
			if entry.Content != "" {
				b.PushUserMessageData(MessageData{
					Text:        entry.Content,
					DisplayText: entry.DisplayText,
					Kind:        entry.Kind,
				})
			}
		case "system":
			if entry.Content != "" {
				b.PushSystemMessageData(MessageData{
					Text:        entry.Content,
					DisplayText: entry.DisplayText,
					Kind:        entry.Kind,
				})
			}
		case "assistant":
			if entry.Content == "" {
				continue
			}
			msgID := b.NextMessageID()
			b.enqueueWithStream(EventText, msgID, TextData{ID: msgID, Chunk: entry.Content, Kind: entry.Kind})
			b.enqueueWithStream(EventTextDone, msgID, TextData{ID: msgID, Done: true, Kind: entry.Kind})
		case "reasoning":
			if entry.Content == "" {
				continue
			}
			msgID := b.NextMessageID()
			b.enqueueWithStream(EventReasoning, msgID, TextData{ID: msgID, Chunk: entry.Content})
			b.enqueueWithStream(EventReasoningDone, msgID, TextData{ID: msgID, Done: true})
		case "tool_call":
			displayName := strings.TrimSpace(entry.ToolDisplayName)
			if displayName == "" {
				displayName = fallbackToolDisplayName(entry.ToolName)
			}
			detail := entry.ToolDetail
			if detail == "" && entry.ToolArgs != "" {
				present := toolpkg.DescribeTool(entry.ToolName, entry.ToolArgs)
				detail = present.Detail
			}
			b.PushToolCall(entry.ToolID, entry.ToolName, displayName, entry.ToolArgs, detail)
		case "tool_result":
			b.PushToolResult(entry.ToolID, entry.ToolName, entry.Result, entry.IsError)
		case "error":
			if entry.Content != "" {
				b.PushError(entry.Content)
			}
		}
	}
}

func fallbackToolDisplayName(toolName string) string {
	toolName = strings.ReplaceAll(toolName, "-", " ")
	toolName = strings.ReplaceAll(toolName, "_", " ")
	parts := strings.Fields(toolName)
	for i, part := range parts {
		if part == "" {
			continue
		}
		parts[i] = strings.ToUpper(string([]rune(part)[:1])) + string([]rune(part)[1:])
	}
	return strings.Join(parts, " ")
}

func (b *Broker) sendSnapshotDirect(snapshot BrokerSnapshot) {
	if snapshot.SessionInfo != (SessionInfoData{}) {
		b.enqueue(EventSessionInfo, snapshot.SessionInfo)
	}
	if len(snapshot.History) > 0 {
		b.seedHistoryDirect(snapshot.History)
	}
	for _, ev := range snapshot.ExtraEvents {
		b.enqueueSnapshotEvent(ev)
	}
	if snapshot.Status.Status != "" {
		b.statusMu.Lock()
		b.currentStatus = snapshot.Status
		b.hasCurrentStatus = true
		b.statusMu.Unlock()
		b.enqueue(EventStatus, snapshot.Status)
	}
	if snapshot.Activity.Activity != "" {
		b.activityMu.Lock()
		b.currentActivity = snapshot.Activity
		b.hasCurrentActivity = true
		b.activityMu.Unlock()
		b.enqueue(EventActivity, snapshot.Activity)
	}
}

func (b *Broker) seedHistoryDirect(messages []HistoryEntry) {
	for _, entry := range messages {
		switch entry.Role {
		case "user":
			if entry.Content != "" {
				// #5633: snapshot history carries the session-stored LLM-facing
				// preamble; strip it before seeding the wire + recorded events.
				content := StripUserPreamble(entry.Content)
				if content == "" {
					// preamble-only (e.g. retraction notice): do not render
					continue
				}
				b.enqueue(EventUserMessage, MessageData{
					Text:        content,
					DisplayText: StripUserPreamble(entry.DisplayText),
					Kind:        entry.Kind,
				})
			}
		case "system":
			if entry.Content != "" {
				b.enqueue(EventSystemMessage, MessageData{
					Text:        entry.Content,
					DisplayText: entry.DisplayText,
					Kind:        entry.Kind,
				})
			}
		case "assistant":
			if entry.Content == "" {
				continue
			}
			msgID := b.NextMessageID()
			b.enqueueWithStream(EventText, msgID, TextData{ID: msgID, Chunk: entry.Content, Kind: entry.Kind})
			b.enqueueWithStream(EventTextDone, msgID, TextData{ID: msgID, Done: true, Kind: entry.Kind})
		case "reasoning":
			if entry.Content == "" {
				continue
			}
			msgID := b.NextMessageID()
			b.enqueueWithStream(EventReasoning, msgID, TextData{ID: msgID, Chunk: entry.Content})
			b.enqueueWithStream(EventReasoningDone, msgID, TextData{ID: msgID, Done: true})
		case "tool_call":
			displayName := strings.TrimSpace(entry.ToolDisplayName)
			if displayName == "" {
				displayName = fallbackToolDisplayName(entry.ToolName)
			}
			detail := entry.ToolDetail
			if detail == "" && entry.ToolArgs != "" {
				present := toolpkg.DescribeTool(entry.ToolName, entry.ToolArgs)
				detail = present.Detail
			}
			if entry.ToolID != "" {
				b.toolMu.Lock()
				if b.toolArgs == nil {
					b.toolArgs = make(map[string]string)
				}
				b.toolArgs[entry.ToolID] = entry.ToolArgs
				b.toolMu.Unlock()
			}
			b.enqueueWithStream(EventToolCall, entry.ToolID, ToolCallData{
				ToolID:      entry.ToolID,
				ToolName:    entry.ToolName,
				DisplayName: displayName,
				Args:        entry.ToolArgs,
				Detail:      detail,
			})
		case "tool_result":
			rawArgs := ""
			if entry.ToolID != "" {
				b.toolMu.Lock()
				rawArgs = b.toolArgs[entry.ToolID]
				delete(b.toolArgs, entry.ToolID)
				b.toolMu.Unlock()
			}
			payload := ToolResultData{
				ToolID:   entry.ToolID,
				ToolName: entry.ToolName,
				Result:   entry.Result,
				IsError:  entry.IsError,
			}
			if present, ok := toolpkg.DescribeToolResult(entry.ToolName, rawArgs, entry.Result, entry.IsError); ok {
				payload.Summary = present.Summary
				payload.Payload = present.Payload
				payload.PayloadMode = present.PayloadMode
			} else {
				applyTextPayloadFallback(&payload.Summary, &payload.Payload, &payload.PayloadMode, entry.Result)
			}
			b.enqueueWithStream(EventToolResult, entry.ToolID, payload)
		case "error":
			if entry.Content != "" {
				b.enqueue(EventError, ErrorData{Message: entry.Content})
			}
		}
	}
}

func (b *Broker) beginProjectionSync() {
	b.projectionMu.Lock()
	for b.projectionSyncing {
		b.projectionCond.Wait()
	}
	b.projectionSyncing = true
	b.projectionMu.Unlock()
}

func (b *Broker) endProjectionSync() {
	b.projectionMu.Lock()
	if b.projectionSyncing {
		b.projectionSyncing = false
		b.projectionCond.Broadcast()
	}
	b.projectionMu.Unlock()
}

var projectionSyncWaitTimeout atomic.Int64

func init() {
	projectionSyncWaitTimeout.Store(int64(10 * time.Second))
}

func (b *Broker) waitProjectionSync() {
	b.projectionMu.Lock()
	if !b.projectionSyncing {
		b.projectionMu.Unlock()
		return
	}

	timedOut := false
	timer := time.AfterFunc(time.Duration(projectionSyncWaitTimeout.Load()), func() {
		b.projectionMu.Lock()
		timedOut = true
		b.projectionMu.Unlock()
		b.projectionCond.Broadcast()
	})
	for b.projectionSyncing && !timedOut {
		b.projectionCond.Wait()
	}
	timer.Stop()
	b.projectionMu.Unlock()
}

func (b *Broker) enqueueOut(msg GatewayMessage) {
	b.outMu.Lock()
	b.outbound = append(b.outbound, msg)
	b.outMu.Unlock()
	b.outCond.Signal()
}

func (b *Broker) enqueueRecorded(msg GatewayMessage) {

	if msg.Type == EventSessionInfo {
		b.sessionMu.RLock()
		cachedTitle := b.cachedSessionInfo.Title
		b.sessionMu.RUnlock()
		if cachedTitle != "" {
			var info SessionInfoData
			if err := json.Unmarshal(msg.Data, &info); err == nil && info.Title == "" {
				info.Title = cachedTitle
				if dataBytes, err := json.Marshal(info); err == nil {
					msg.Data = dataBytes
				}
			}
		}
	}
	b.bumpNextEvent(msg.EventID)
	b.enqueueOut(msg)
}

func (b *Broker) enqueueControl(eventType string, data interface{}) {
	dataBytes, err := json.Marshal(data)
	if err != nil {
		debug.Log("tunnel", "broker: marshal control error for %s: %v", eventType, err)
		return
	}

	sid := b.SessionID()
	epoch := b.AuthorityEpoch()
	b.enqueueOut(GatewayMessage{
		SessionID:      sid,
		AuthorityEpoch: epoch,
		Type:           eventType,
		Data:           dataBytes,
	})
}

func (b *Broker) enqueueSnapshotEvent(ev SnapshotEvent) {
	if ev.Type == "" {
		return
	}
	data := append(json.RawMessage(nil), ev.Data...)

	sid := b.SessionID()
	epoch := b.AuthorityEpoch()
	b.outMu.Lock()
	eventNum := b.nextEvent.Add(1)
	msg := GatewayMessage{
		SessionID:      sid,
		EventID:        fmt.Sprintf("ev-%09d", eventNum),
		StreamID:       ev.StreamID,
		AuthorityEpoch: epoch,
		Type:           ev.Type,
		Data:           data,
	}
	b.outbound = append(b.outbound, msg)
	b.outMu.Unlock()
	b.outCond.Signal()
	b.recordEvent(msg)
}

func (b *Broker) signalSent(eventID string) {
	b.waitMu.Lock()
	ch := b.sendWaiters[eventID]
	delete(b.sendWaiters, eventID)
	b.waitMu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (b *Broker) enqueue(eventType string, data interface{}) {
	dataBytes, err := json.Marshal(data)
	if err != nil {
		debug.Log("tunnel", "broker: marshal error for %s: %v", eventType, err)
		return
	}
	b.enqueueWithBytes(eventType, "", dataBytes, true, false)
}

func (b *Broker) enqueueWithStream(eventType, streamID string, data interface{}) {

	dataBytes, err := json.Marshal(data)
	if err != nil {
		debug.Log("tunnel", "broker: marshal error for %s: %v", eventType, err)
		return
	}
	b.enqueueWithBytes(eventType, streamID, dataBytes, true, false)
}

func (b *Broker) enqueueWithBytes(eventType, streamID string, dataBytes []byte, record, waitForSend bool) (GatewayMessage, <-chan struct{}) {
	if eventType == "" {
		return GatewayMessage{}, nil
	}

	sid := b.SessionID()
	epoch := b.AuthorityEpoch()
	b.outMu.Lock()
	eventNum := b.nextEvent.Add(1)
	msg := GatewayMessage{
		SessionID:      sid,
		EventID:        fmt.Sprintf("ev-%09d", eventNum),
		StreamID:       streamID,
		AuthorityEpoch: epoch,
		Type:           eventType,
		Data:           dataBytes,
	}
	var wait <-chan struct{}
	if waitForSend {
		ch := make(chan struct{})
		b.waitMu.Lock()
		if b.sendWaiters == nil {
			b.sendWaiters = make(map[string]chan struct{})
		}
		b.sendWaiters[msg.EventID] = ch
		b.waitMu.Unlock()
		wait = ch
	}
	b.outbound = append(b.outbound, msg)
	b.outMu.Unlock()
	b.outCond.Signal()
	if record {
		b.recordEvent(msg)
	}
	return msg, wait
}

func (b *Broker) recordEvent(msg GatewayMessage) {
	b.snapshotMu.RLock()
	recorder := b.eventRecorder
	b.snapshotMu.RUnlock()
	if recorder != nil {
		recorder(msg)
	}
}

func (b *Broker) canonicalReplayState() ([]GatewayMessage, bool) {
	b.snapshotMu.RLock()
	provider := b.replayProvider
	b.snapshotMu.RUnlock()
	if provider == nil {
		return nil, false
	}
	events := provider()
	if events == nil {
		return nil, false
	}
	return events, true
}

func (b *Broker) replayCanonicalEvents(reset bool, events []GatewayMessage) bool {
	if len(events) == 0 {
		return false
	}
	if reset {
		b.resetProjectionAndEnqueue(false)
	}
	for _, msg := range events {
		b.enqueueRecorded(msg)
	}
	return true
}

func (b *Broker) ReplayEvents(events []GatewayMessage, reset bool) {
	if len(events) == 0 {
		return
	}
	if reset {
		b.resetProjectionAndEnqueue(false)
	}
	for _, msg := range events {
		b.enqueueRecorded(msg)
	}
	b.enqueueControl(EventReplayDone, nil)
}

func (b *Broker) PublishRecordedEvent(msg GatewayMessage) {
	b.waitProjectionSync()
	b.enqueueRecorded(msg)
}

func (b *Broker) PrimeEventIDs(events []GatewayMessage) {
	for _, msg := range events {
		b.bumpNextEvent(msg.EventID)
	}
}

func (b *Broker) bumpNextEvent(eventID string) {
	if eventID == "" {
		return
	}
	idx := strings.LastIndex(eventID, "-")
	raw := eventID
	if idx >= 0 {
		raw = eventID[idx+1:]
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return
	}
	for {
		cur := b.nextEvent.Load()
		if cur >= n {
			return
		}
		if b.nextEvent.CompareAndSwap(cur, n) {
			return
		}
	}
}
