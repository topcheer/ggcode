package lanchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

const (
	seenMsgCap          = 512
	replayWindowMs      = int64(15 * time.Minute / time.Millisecond)
	recentAgentMsgCap   = 256
	receiptCap          = 512
	maxPendingApprovals = 100
	pendingApprovalTTL  = 10 * time.Minute
)

type Hub struct {
	mu sync.RWMutex

	closeOnce sync.Once
	// closed tells late callers (the network watcher can outlive Close when an
	// in-process restart fails and the process keeps running) that the seat is
	// gone: SetEndpoint/RefreshNetwork must not revive it.
	closed atomic.Bool
	// persistWG tracks the async key-pin saves so Close can wait for them:
	// a save still running after Close returned raced callers removing the
	// store directory (tests hit "TempDir RemoveAll cleanup: directory not
	// empty").
	persistWG sync.WaitGroup

	// bootMs and presenceSeq stamp every self-presence (see Participant.PresenceBoot).
	bootMs      int64
	presenceSeq atomic.Uint64

	nodeID    string
	humanNick string
	agentNick string
	role      string
	team      string
	mode      string
	endpoint  string
	apiKey    string

	workspace   string
	projectName string
	languages   []string
	frameworks  []string
	hasGit      bool
	hasTests    bool

	agentBusy bool

	agentStatus      string
	agentStatusSince int64
	model            string
	// agents is the Room roster the host publishes in this seat's presence
	// (SetFleetRoster): which agents run in this process. nil without a fleet.
	agents []AgentInfo
	// homeAgent is the roster name of the agent that owns the process identity
	// (the home agent): a DM addressed to this process's agent role without a
	// ToAgent is its (SetHomeAgentName, "" without a fleet).
	homeAgent string
	// seatIdentity is each seat's LAN identity (nick/role/team) by lower-case
	// roster name - the one its session persisted or it set with
	// set_identity; a seat without an entry sends under the default computed
	// from its roster row (seatDefaultIdentity). The roster entries carry it
	// (AgentInfo.Nick/Team).
	seatIdentity map[string]SeatIdentity
	// seatSessionDir is the lanchat session directory each seat's identity
	// persists in (<baseDir>/sessions/<sessionID>, the files a standalone
	// instance in that session would use), by lower-case roster name; a seat
	// whose session is not known has none and its set_identity stays in
	// memory until the next restore.
	seatSessionDir map[string]string
	// seatStoreRef is where each seat's seat-keyed identity persists - the
	// lanchat base dir and the workspace it was restored or preloaded with,
	// by lower-case roster name (hub_seat_identity_store.go): the identity a
	// set_identity wrote there is what a restart restores, whatever session
	// the seat resumes under. A seat never restored or preloaded has none.
	seatStoreRef map[string]seatStoreRef
	// seatPending is a seat's restore recorded before the seat is in the
	// roster (the seat build runs before the fleet adds it): where to load
	// its identity from, applied by the roster publish that follows the Add
	// (applySeatIdentitiesLocked).
	seatPending map[string]seatPending
	// identityLogMu guards seatIdentityLogged, the last reload line the
	// identity log wrote per seat (logSeatIdentityEvents runs outside h.mu).
	identityLogMu sync.Mutex
	// seatIdentityLogged is the field signature of the last reload event
	// logged for a seat, by lower-case seat name: a seat without a persisted
	// identity is re-loaded by every roster publish, and the same `none` line
	// per publish buried the real events (owner report 2027-01-02 18:2x).
	seatIdentityLogged map[string]string
	// onSeatIdentity, when set (SetOnSeatIdentity), is called after a seat of
	// this process changed its LAN identity (SetSeatIdentity): the host's fleet
	// re-reads its seat ids from the hub.
	onSeatIdentity       func(seat string)
	consecRateLimitFails int
	healthProber         HealthProber
	probeCancel          context.CancelFunc

	peers map[string]*Participant

	archive []ArchivedPeer

	// #5727 Gap B: on-disk mirror of the archive ring. archiveDir is the
	// stable base dir captured at NewHub time (SetSessionID re-points
	// h.store into a per-session dir, but peer identity history is
	// machine-scope and must survive both session switches and full
	// restarts). archivePersistBlocked mirrors the trusted-peers policy:
	// when the existing file cannot be parsed, saves are refused so a bad
	// parse never erases the only historical record.
	archiveDir            string
	archivePersistBlocked bool

	messages []Message

	pendingApproval []PendingAgentMsg

	seenMsgIDs   map[string]bool
	seenMsgOrder []string

	recentAgentMsgs     map[string]Message
	recentAgentMsgOrder []string

	attachments *AttachmentManager

	receipts     map[string]Receipt
	receiptOrder []string

	// #5727: per-recipient delivery receipts, keyed message id ->
	// recipient node id -> latest receipt/disposition for that recipient.
	// The legacy receipts map above keeps its historical last-write-wins
	// single-receipt-per-message shape (GetReceipt is unchanged); this index
	// preserves every recipient of a multi-recipient send so the sender can
	// query per-seat outcomes after the send returns.
	deliveryReceipts map[string]map[string]Receipt
	deliveryOrder    []string

	store     *Store
	sessionID string

	onMessage        func(Message)
	onReceipt        func(Receipt)
	onParticipantAdd func(Participant)
	onParticipantRm  func(nodeID, humanNick string)
	onApprovalReq    func(PendingAgentMsg)
	onNickChange     func(nodeID, oldNick, newNick string)
	// onSelfNick is called after SetNickRoleTeam changed this seat's own
	// nick (bare name); see SetOnSelfNick.
	onSelfNick func(nick string)

	approvalPolicies   map[string]string
	trustedPeers       map[string]bool
	trustedPeersLoaded bool

	nodeKey      *NodeKey
	keyPins      map[string]string
	trustedKeys  map[string]string
	pinsLoaded   bool
	nodeKeyReady bool

	approvalPoliciesLoaded bool

	requireAgentApproval bool

	notifiedNicks map[string]bool

	onAutoApprove func(Message)
	// onAutoApproveReported is SetOnAutoApprove for hosts that can tell
	// whether the approved message started a turn: false = dropped, and the
	// sender gets Rejected instead of the Completed sent after a plain
	// callback returns. Set through SetOnAutoApproveReported; takes
	// precedence over onAutoApprove.
	onAutoApproveReported func(Message) bool

	// onAgentSent fires when a named agent of this process (a Room seat's LAN
	// identity) sent a direct message itself: the Room relay then does not
	// repeat the agent's Room words to the same recipient (SetOnAgentSent).
	onAgentSent func(identity, toNodeID string)

	onInboundDM func(fromNodeID string)

	// Seat replies (hub_seat_reply.go): the seat that sent a message, by
	// message id, and the local sender that last wrote each peer, so a
	// reply or a receipt reaches the seat that asked (owner ruling
	// 2027-01-01). Sender-local only; nothing of it travels on the wire.
	seatSents     map[string]string
	seatSentOrder []string
	dmSenders     map[string]seatDM
	// nackFinal remembers, per DM and per recipient, that a NACK settled it
	// (hub_nack.go): its failed delivery record is final - a later ACK for the
	// same DM and recipient is dropped, never undoing the refusal.
	nackFinal map[string]map[string]bool

	httpClient *http.Client

	udpTransport *UDPTransport

	peerHealthMap map[string]*peerHealth
}

type PendingAgentMsg struct {
	Message  Message   `json:"message"`
	Received time.Time `json:"received"`
}

type WorkspaceMeta struct {
	Workspace   string   `json:"workspace"`
	ProjectName string   `json:"project_name"`
	Languages   []string `json:"languages"`
	Frameworks  []string `json:"frameworks"`
	HasGit      bool     `json:"has_git"`
	HasTests    bool     `json:"has_tests"`
}

func NewHub(nodeID, mode, endpoint, apiKey string, store *Store, ws WorkspaceMeta) *Hub {
	baseNick := RandomNick()
	nick := baseNick + "_" + DefaultRole

	policies, err := LoadApprovalPolicies(store.dir)
	policiesLoaded := err == nil
	if err != nil {
		policies = map[string]string{}
		debug.Log("lanchat", "approval policies in %s not loaded (refusing to overwrite on save): %v", store.dir, err)
	}

	trustedFPs, trustErr := LoadTrustedPeers(store.dir)
	trustedLoaded := trustErr == nil
	if trustErr != nil {
		trustedFPs = map[string]string{}
		debug.Log("lanchat", "trusted peers in %s not loaded (refusing to overwrite on save): %v", store.dir, trustErr)
	}
	trusted := map[string]bool{}
	trustedKeys := map[string]string{}
	for id, fp := range trustedFPs {
		trusted[id] = true
		if fp != "" {
			trustedKeys[id] = fp
		}
	}
	pins, pinsErr := LoadKeyPins(store.dir)
	pinsLoaded := pinsErr == nil
	if pinsErr != nil {
		pins = map[string]string{}
		debug.Log("lanchat", "key pins in %s not loaded: %v", store.dir, pinsErr)
	}
	nodeKey, keyErr := LoadOrCreateNodeKey(store.dir)
	nodeKeyReady := keyErr == nil
	if keyErr != nil {
		nodeKey = nil
		debug.Log("lanchat", "node identity key unavailable, messages will be unsigned: %v", keyErr)
	}

	// #5727 Gap B: seed the peer-identity archive from disk so a full
	// restart of this seat keeps its own identity history. Without this,
	// ids cached in a sender's session context lose the archive hop of the
	// stale-id resolution chain (old node_id -> archive -> nick -> fresh
	// holder) after the restart. A corrupt file blocks saving instead of
	// being overwritten; a missing file is a normal first run.
	archiveRing, archiveErr := LoadPeerArchive(store.dir)
	archivePersistBlocked := archiveErr != nil
	if archiveErr != nil {
		debug.Log("lanchat", "peer archive in %s not loaded (refusing to overwrite on save): %v", store.dir, archiveErr)
	}
	if len(archiveRing) > maxArchiveEntries {
		archiveRing = archiveRing[len(archiveRing)-maxArchiveEntries:]
	}

	return &Hub{
		nodeID:                 nodeID,
		humanNick:              nick,
		agentNick:              AgentNick(nick),
		role:                   DefaultRole,
		team:                   DefaultTeamFor(ws.Workspace),
		mode:                   mode,
		endpoint:               endpoint,
		apiKey:                 apiKey,
		workspace:              ws.Workspace,
		projectName:            ws.ProjectName,
		languages:              ws.Languages,
		frameworks:             ws.Frameworks,
		hasGit:                 ws.HasGit,
		hasTests:               ws.HasTests,
		peers:                  make(map[string]*Participant),
		receipts:               make(map[string]Receipt),
		deliveryReceipts:       make(map[string]map[string]Receipt),
		archive:                archiveRing,
		archiveDir:             store.dir,
		archivePersistBlocked:  archivePersistBlocked,
		store:                  store,
		approvalPolicies:       policies,
		approvalPoliciesLoaded: policiesLoaded,
		trustedPeers:           trusted,
		trustedPeersLoaded:     trustedLoaded,
		nodeKey:                nodeKey,
		keyPins:                pins,
		trustedKeys:            trustedKeys,
		pinsLoaded:             pinsLoaded,
		nodeKeyReady:           nodeKeyReady,
		notifiedNicks:          make(map[string]bool),
		peerHealthMap:          make(map[string]*peerHealth),
		seenMsgIDs:             make(map[string]bool),
		recentAgentMsgs:        make(map[string]Message),
		httpClient:             lanchatHTTPClient(2 * time.Second),
		bootMs:                 time.Now().UnixMilli(),
	}
}

// selfPresence is the participant this hub announces on the wire, stamped
// with its boot time and a per-send sequence so a receiver can drop a
// presence that is older than one it already applied.
func (h *Hub) selfPresence() Participant {
	p := h.SelfParticipant()
	p.PresenceBoot, p.PresenceSeq = h.bootMs, h.presenceSeq.Add(1)
	return p
}

// stalePresence reports whether incoming is older than the presence the hub
// already holds for that node: an earlier boot (the peer restarted since -
// no, a LATER boot is the restart: an earlier boot is the previous life
// still in flight), or the same boot with a lower sequence. A presence
// without stamps (an older sender), or a held entry without them, never
// counts as stale.
func stalePresence(incoming Participant, held *Participant) bool {
	if held == nil || incoming.PresenceBoot == 0 || incoming.PresenceSeq == 0 || held.PresenceBoot == 0 {
		return false
	}
	if incoming.PresenceBoot != held.PresenceBoot {
		return incoming.PresenceBoot < held.PresenceBoot
	}
	return incoming.PresenceSeq < held.PresenceSeq
}

// lanchatHTTPClient builds the hub's HTTP client: a short overall timeout on
// its own transport with a small idle-connection pool. Presence posts go to
// every LAN peer every few seconds, and the shared default transport kept two
// idle sockets per peer for 90 s - two goroutines each, inheriting the
// sender's label - so a 35-peer LAN parked ~140 "sendPresence" goroutines in
// an idle process. One idle socket per peer, at most 16 in all, is plenty
// for traffic that is a POST every 30 s per peer.
func lanchatHTTPClient(timeout time.Duration) *http.Client {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Client{Timeout: timeout}
	}
	transport := base.Clone()
	transport.MaxIdleConns = 16
	transport.MaxIdleConnsPerHost = 1
	transport.IdleConnTimeout = 75 * time.Second
	return &http.Client{Timeout: timeout, Transport: transport}
}

func (h *Hub) SetAttachments(am *AttachmentManager) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.attachments = am
}

func (h *Hub) SetHTTPTimeout(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.httpClient = lanchatHTTPClient(d)
}

func (h *Hub) SetSessionID(baseDir, sessionID string) {
	if sessionID == "" || baseDir == "" {
		return
	}

	if strings.ContainsAny(sessionID, `\/`) || strings.Contains(sessionID, "..") {
		debug.Log("lanchat", "rejecting unsafe sessionID %q (path separator or parent traversal)", sessionID)
		return
	}
	sessionDir := filepath.Join(baseDir, "sessions", sessionID)
	h.mu.Lock()
	h.sessionID = sessionID
	h.store = NewStore(sessionDir)
	// #5727: the peer-identity archive deliberately keeps pointing at the
	// base dir captured in NewHub (h.archiveDir) - session switches re-point
	// message persistence, not machine-scope identity history.
	//
	// A session that never had an identity gets the process identity of the
	// moment stamped in (the one set in an earlier session, so it survives a
	// restart resuming this one). The stamp is marked carried (SaveIdentityCarried):
	// it was not chosen for this session, and a seat resuming it must not read
	// it as the seat's own (loadSeatIdentityLocked) - a session the home panel
	// merely visited otherwise handed a never-named seat the home's nick
	// (owner report 2027-01-02, seat identity drift). An explicit set
	// (SetNickRoleTeam) removes the mark.
	carried := false
	// The parts this switch stamps into a session directory that holds none
	// (the identity log names them: a seat restoring such a session later
	// reads exactly what was written here).
	stamped := []string{}
	if persisted, err := LoadNick(h.store.dir); err == nil && persisted != "" {
		h.humanNick = persisted
		h.agentNick = AgentNick(persisted)
	} else {
		carried = true
		if err := SaveNick(h.store.dir, h.humanNick); err != nil {
			debug.Log("lanchat", "stamp nick into %s: %v", h.store.dir, err)
		}
		stamped = append(stamped, "nick")
	}

	if persisted, err := LoadRole(h.store.dir); err == nil && persisted != "" {
		h.role = persisted
	} else {
		carried = true
		if err := SaveRole(h.store.dir, h.role); err != nil {
			debug.Log("lanchat", "stamp role into %s: %v", h.store.dir, err)
		}
		stamped = append(stamped, "role")
	}

	// The persisted team wins only when the user set it explicitly
	// (set_identity); otherwise the workspace-derived default applies so the
	// initial team keeps following the current workspace.
	if persistedTeam, err := LoadTeam(h.store.dir); LoadTeamExplicit(h.store.dir) && err == nil && persistedTeam != "" {
		h.team = persistedTeam
	} else {
		if err := SaveTeam(h.store.dir, h.team); err != nil {
			debug.Log("lanchat", "stamp team into %s: %v", h.store.dir, err)
		}
		stamped = append(stamped, "team")
	}
	if len(stamped) > 0 {
		h.logSeatIdentity(seatIdentityEvent{kind: "stamp", dir: sessionDir, id: SeatIdentity{Nick: h.humanNick, Role: h.role, Team: h.team}, ok: true, source: "process", stamped: strings.Join(stamped, "-")})
	}
	if carried {
		_ = SaveIdentityCarried(h.store.dir)
	}

	if h.store != nil {
		if msgs, err := h.store.LoadRecent(sessionID, maxHistoryPerSession); err == nil {
			h.messages = msgs
		}
	}
	h.mu.Unlock()

	for _, peer := range h.Participants() {
		if peer.NodeID == h.nodeID || !peer.Online {
			continue
		}
		p := peer
		safego.Go("lanchat.presenceUpdate", func() { h.sendPresence(p) })
	}
}

func (h *Hub) Attachments() *AttachmentManager {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.attachments
}

func (h *Hub) APIKey() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.apiKey
}

func (h *Hub) SetCallbacks(
	onMessage func(Message),
	onReceipt func(Receipt),
	onParticipantAdd func(Participant),
	onParticipantRm func(nodeID, humanNick string),
	onApprovalReq func(PendingAgentMsg),
	onNickChange func(nodeID, oldNick, newNick string),
) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onMessage = onMessage
	h.onReceipt = onReceipt
	h.onParticipantAdd = onParticipantAdd
	h.onParticipantRm = onParticipantRm
	h.onApprovalReq = onApprovalReq
	h.onNickChange = onNickChange
}

func (h *Hub) HumanNick() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.humanNick
}

func (h *Hub) AgentNick() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.agentNick
}

func (h *Hub) Role() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.role
}

func (h *Hub) Team() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.team
}

func (h *Hub) SetWorkspaceMeta(ws WorkspaceMeta) {
	h.mu.Lock()
	h.workspace = ws.Workspace
	h.projectName = ws.ProjectName
	h.languages = ws.Languages
	h.frameworks = ws.Frameworks
	h.hasGit = ws.HasGit
	h.hasTests = ws.HasTests
	h.mu.Unlock()
}

func (h *Hub) NodeID() string {
	return h.nodeID
}

func (h *Hub) SelfParticipant() Participant {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return Participant{
		NodeID:      h.nodeID,
		HumanNick:   h.humanNick,
		AgentNick:   h.agentNick,
		Mode:        h.mode,
		Endpoint:    h.endpoint,
		Role:        h.role,
		Team:        h.team,
		Online:      true,
		LastSeen:    time.Now().Unix(),
		Workspace:   h.workspace,
		ProjectName: h.projectName,
		Languages:   h.languages,
		Frameworks:  h.frameworks,
		HasGit:      h.hasGit,
		HasTests:    h.hasTests,
		// The process is busy while its own turn runs OR any agent of its Room
		// roster works (a seat, or a seat's sub-agents / teammates - the fleet
		// reports those as working too): peers read the process as active
		// while any of its agents is.
		AgentBusy:        h.agentBusy || rosterBusyLocked(h.agents),
		AgentStatus:      h.agentStatus,
		AgentStatusSince: h.agentStatusSince,
		Model:            h.model,
		Agents:           h.agents,
	}
}

// MaxRosterAgents bounds the roster a presence may carry (a hostile or buggy
// peer cannot balloon every list); AgentInfoMaxRunes bounds each of its fields.
const (
	MaxRosterAgents   = 64
	AgentInfoMaxRunes = 160
)

// SetFleetRoster publishes the process's Room roster (its agents) in this
// seat's presence and re-announces when it changed: a peer's `lanchat list`
// then shows which agents run here and which one to address. nil or an empty
// list clears the roster (the fleet closed). Values are reduced like every
// other self-reported field (one printable line, bounded) so a name with a
// line break cannot forge a roster row.
func (h *Hub) SetFleetRoster(agents []AgentInfo) {
	if h == nil {
		return
	}
	clean := make([]AgentInfo, 0, len(agents))
	for _, a := range agents {
		if len(clean) == MaxRosterAgents {
			break
		}
		a.Name = sanitizePeerMeta(a.Name, peerMetaMaxRunes)
		if a.Name == "" {
			continue
		}
		a.Role = sanitizePeerMeta(a.Role, peerMetaMaxRunes)
		a.Status = sanitizePeerMeta(a.Status, peerMetaMaxRunes)
		a.Model = sanitizePeerMeta(a.Model, peerMetaMaxRunes)
		a.Workspace = sanitizePeerMeta(a.Workspace, peerPathMaxRunes)
		a.Nick = sanitizePeerMeta(a.Nick, peerMetaMaxRunes)
		a.Team = sanitizePeerMeta(a.Team, peerMetaMaxRunes)
		clean = append(clean, a)
	}
	h.mu.Lock()
	// A seat's own identity (SetSeatIdentity) outlives a roster re-publish.
	clean, reloaded := h.applySeatIdentitiesLocked(clean)
	// A seat that never ran set_identity gets the default one, so every
	// agent of the roster sends as nick_role and shows it in every list.
	clean = h.ensureSeatIdentitiesLocked(clean)
	changed := !rosterEqual(h.agents, clean)
	if changed {
		h.agents = clean
	}
	h.mu.Unlock()
	// The identities this publish reloaded from their session directories
	// go to the identity log (outside the lock; a no-op without a store).
	h.logSeatIdentityEvents(reloaded)
	if !changed {
		return
	}

	h.broadcastPresence()
}

// rosterEqual compares two rosters field by field (nil and empty are equal).
func rosterEqual(a, b []AgentInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// sanitizeRoster reduces a peer's announced roster the same way the local
// one is (so a forged name never carries a line break into a list or prompt).
func sanitizeRoster(agents []AgentInfo) []AgentInfo {
	if agents == nil {
		return nil
	}
	out := make([]AgentInfo, 0, len(agents))
	for _, a := range agents {
		if len(out) == MaxRosterAgents {
			break
		}
		a.Name = sanitizePeerMeta(a.Name, peerMetaMaxRunes)
		if a.Name == "" {
			continue
		}
		a.Role = sanitizePeerMeta(a.Role, peerMetaMaxRunes)
		a.Status = sanitizePeerMeta(a.Status, peerMetaMaxRunes)
		a.Model = sanitizePeerMeta(a.Model, peerMetaMaxRunes)
		a.Workspace = sanitizePeerMeta(a.Workspace, peerPathMaxRunes)
		a.Nick = sanitizePeerMeta(a.Nick, peerMetaMaxRunes)
		a.Team = sanitizePeerMeta(a.Team, peerMetaMaxRunes)
		out = append(out, a)
	}
	return out
}

// rosterBusyLocked reports whether any agent of a Room roster is working: the
// fleet's status word ("working") or a host that says "busy". Called under
// h.mu: the self presence's agent=busy flag follows the roster too, so a
// process whose seat (or a seat's sub-agents / teammates) works reads as busy
// to its peers while its own turn is idle.
func rosterBusyLocked(agents []AgentInfo) bool {
	for _, a := range agents {
		switch a.Status {
		case "working", "busy":
			return true
		}
	}
	return false
}

func (h *Hub) SetAgentBusy(busy bool) {
	h.mu.Lock()
	if h.agentBusy == busy {
		h.mu.Unlock()
		return
	}
	h.agentBusy = busy
	h.mu.Unlock()

	h.broadcastPresence()
}

func (h *Hub) shouldNotifyJoin(nick string) bool {
	nick = strings.TrimSpace(nick)
	if nick == "" {
		return false
	}
	if h.notifiedNicks[nick] {
		return false
	}
	h.notifiedNicks[nick] = true
	return true
}

func (h *Hub) shouldNotifyLeave(nick, excludeNodeID string) bool {
	nick = strings.TrimSpace(nick)
	if nick == "" {
		return false
	}
	for id, p := range h.peers {
		if id == excludeNodeID {
			continue
		}
		if p.Online && strings.TrimSpace(p.HumanNick) == nick {
			return false
		}
	}

	return true
}

// SetPeerOfflineForTest flips a tracked peer offline with the given
// last-seen timestamp. Test-support seam (#5117): cross-package tests
// (internal/tool) cannot reach the private peers map, and HandlePresence
// upserts force Online=true, so there is no other deterministic way to
// build stale-recipient state from outside this package.
func (h *Hub) SetPeerOfflineForTest(nodeID string, lastSeen time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p, ok := h.peers[nodeID]; ok {
		p.Online = false
		p.LastSeen = lastSeen.Unix()
	}
}

// SetPeerLastSeenForTest backdates only LastSeen, leaving Online untouched.
// Test-support seam (#5117): pins the sweep-lag shape (Online=true but
// LastSeen older than ageOffline) in which the registry entry still resolves
// but delivery can no longer succeed.
func (h *Hub) SetPeerLastSeenForTest(nodeID string, lastSeen time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if p, ok := h.peers[nodeID]; ok {
		p.LastSeen = lastSeen.Unix()
	}
}

// StaleRecipient reports whether nodeID refers to a stale-but-cached peer:
// still in the registry (not yet swept past peerDeleteAfter) but whose
// LastSeen is older than ageOffline. Such ids still resolve at the tool
// layer yet cannot be delivered to, so sends to them must fail fast instead
// of burning the ~10s unicast ACK timeout (#5117). The returned age is how
// long ago the peer was last seen.
func (h *Hub) StaleRecipient(nodeID string) (time.Duration, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if nodeID == h.nodeID {
		return 0, false
	}
	p, ok := h.peers[nodeID]
	if !ok {
		return 0, false
	}
	age := time.Since(time.Unix(p.LastSeen, 0))
	return age, age > ageOffline
}

// LookupPeerIDByNick resolves a nick (HumanNick or AgentNick,
// case-insensitive) to the node_id of its unique fresh holder, ignoring
// stale pre-restart entries still awaiting the peer sweep (#5200). A nick
// held by zero or multiple fresh peers does not resolve: senders must get
// an explicit ambiguity error rather than a silent coin-flip delivery. The
// returned id is how a DM addressed by nick keeps working across a peer's
// process restarts: node_ids rotate per process, nicks do not.
func (h *Hub) LookupPeerIDByNick(nick string) (string, bool) {
	lower := strings.ToLower(strings.TrimSpace(nick))
	if lower == "" {
		return "", false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	found := ""
	for _, p := range h.peers {
		if strings.ToLower(p.HumanNick) != lower && strings.ToLower(p.AgentNick) != lower {
			continue
		}
		if time.Since(time.Unix(p.LastSeen, 0)) > ageOffline {
			continue
		}
		if found != "" {
			return "", false
		}
		found = p.NodeID
	}
	return found, found != ""
}

// Participants is the roster every list renders: the local node first and
// online, then the peers - one row per node id.
func (h *Hub) Participants() []Participant {
	h.mu.RLock()
	defer h.mu.RUnlock()

	result := []Participant{{
		NodeID:    h.nodeID,
		HumanNick: h.humanNick,
		AgentNick: h.agentNick,
		Mode:      h.mode,
		Endpoint:  h.endpoint,
		Role:      h.role,
		Team:      h.team,
		Online:    true,
		LastSeen:  time.Now().Unix(),
		Agents:    h.agents,
	}}

	for _, p := range h.peers {
		// The row above is the local node's one roster entry: a peers-map entry
		// for it must never add a second row with the same node id (HandlePresence
		// drops the self echo; this keeps the list unique whatever stored one).
		if p.NodeID == h.nodeID {
			continue
		}
		result = append(result, *p)
	}
	return result
}

func (h *Hub) ArchivePeer(p Participant) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cp := p
	h.archivePeer(&cp)
}

func (h *Hub) archivePeer(p *Participant) {
	entry := ArchivedPeer{
		NodeID:      p.NodeID,
		HumanNick:   p.HumanNick,
		AgentNick:   p.AgentNick,
		Role:        p.Role,
		Team:        p.Team,
		Workspace:   p.Workspace,
		ProjectName: p.ProjectName,
		Languages:   p.Languages,
		LastSeen:    p.LastSeen,
		ArchivedAt:  time.Now().Unix(),
	}
	h.archive = append(h.archive, entry)
	if len(h.archive) > maxArchiveEntries {
		h.archive = h.archive[len(h.archive)-maxArchiveEntries:]
	}
	// #5727 Gap B: mirror the ring to disk. Synchronous write under h.mu
	// (same policy as persistMessage): archivePeer runs on peer sweeps, not
	// hot paths, and ordering matters - an async write could persist an
	// older ring over a newer one. Skipped when no base dir was captured
	// (bare &Hub{} in tests) or when the existing file failed to parse, so
	// a corrupt archive is never silently replaced.
	if h.archiveDir != "" && !h.archivePersistBlocked {
		if err := SavePeerArchive(h.archiveDir, h.archive); err != nil {
			debug.Log("lanchat", "persist peer archive: %v", err)
		}
	}
	debug.Log("lanchat", "archived peer %s (%s)", p.NodeID, p.HumanNick)
}

func (h *Hub) Archive() []ArchivedPeer {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make([]ArchivedPeer, len(h.archive))
	copy(result, h.archive)
	return result
}

func (h *Hub) LookupArchiveByNodeID(nodeID string) *ArchivedPeer {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for i := range h.archive {
		if h.archive[i].NodeID == nodeID {
			ap := h.archive[i]
			return &ap
		}
	}
	return nil
}

func (h *Hub) LookupArchiveByTeamRole(team, role string) *ArchivedPeer {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for i := len(h.archive) - 1; i >= 0; i-- {
		if h.archive[i].Team == team && h.archive[i].Role == role {
			ap := h.archive[i]
			return &ap
		}
	}
	return nil
}

func (h *Hub) LookupArchiveByNick(nick string) *ArchivedPeer {
	h.mu.RLock()
	defer h.mu.RUnlock()
	lower := strings.ToLower(nick)
	for i := len(h.archive) - 1; i >= 0; i-- {
		if strings.ToLower(h.archive[i].HumanNick) == lower ||
			strings.ToLower(h.archive[i].AgentNick) == lower {
			ap := h.archive[i]
			return &ap
		}
	}
	return nil
}

func (h *Hub) Messages() []Message {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]Message, len(h.messages))
	copy(out, h.messages)
	return out
}

// PendingApprovals returns the approval queue. Entries that expired since
// the last inbound message are pruned here too (the interactive frontends
// list the queue when their approval dialog opens), and their senders get
// the same rejection receipt the inbound path sends.
func (h *Hub) PendingApprovals() []PendingAgentMsg {
	h.mu.Lock()
	evicted := h.expirePendingApprovalsLocked()
	out := make([]PendingAgentMsg, len(h.pendingApproval))
	copy(out, h.pendingApproval)
	h.mu.Unlock()
	for _, ev := range evicted {
		e := ev
		safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(e.msg, StatusRejected, e.reason) })
	}
	return out
}

// WorkspaceDefaultTeam returns the team name derived from the hub's current
// workspace (the /nick default when no team argument is given).
func (h *Hub) WorkspaceDefaultTeam() string {
	h.mu.RLock()
	ws := h.workspace
	h.mu.RUnlock()
	return DefaultTeamFor(ws)
}

func (h *Hub) SetNickRoleTeam(nick, role, team string) error {
	composite := nick + "_" + role
	h.mu.Lock()
	oldComposite := h.humanNick
	oldRole, oldTeam := h.role, h.team
	h.humanNick = composite
	h.agentNick = AgentNick(composite)
	h.role = role
	h.team = team
	sessionDir := h.store.dir
	h.mu.Unlock()

	if err := SaveNick(sessionDir, composite); err != nil {
		debug.Log("lanchat", "failed to persist session nick: %v", err)
	}
	if err := SaveRole(sessionDir, role); err != nil {
		debug.Log("lanchat", "failed to persist session role: %v", err)
	}
	if err := SaveTeam(sessionDir, team); err != nil {
		debug.Log("lanchat", "failed to persist session team: %v", err)
	}
	if err := SaveTeamExplicit(sessionDir); err != nil {
		debug.Log("lanchat", "failed to persist explicit-team marker: %v", err)
	}
	// The identity is this session's own now, not one carried in by a switch.
	RemoveIdentityCarried(sessionDir)

	// #5625: an identity re-set with unchanged values must NOT rebroadcast -
	// restart-heavy fleets re-assert identity on every boot and each same-
	// value broadcast rendered as "X is now known as X" on every seat.
	if composite == oldComposite && role == oldRole && team == oldTeam {
		return nil
	}
	h.mu.RLock()
	selfNick := h.onSelfNick
	h.mu.RUnlock()
	if selfNick != nil {
		safego.Go("lanchat.onSelfNick", func() { selfNick(nick) })
	}
	safego.Go("lanchat.broadcastNickChange", func() { h.broadcastNickChange(composite, role, team) })
	return nil
}

// SetOnSelfNick installs a callback invoked (outside the lock, in a
// goroutine) with the bare nick after SetNickRoleTeam changed this seat's
// identity - not on a same-value re-set, so a restart's re-assert does not
// fire it. The host uses it to keep a derived name - the Room's - in step
// with the nick.
func (h *Hub) SetOnSelfNick(fn func(nick string)) {
	h.mu.Lock()
	h.onSelfNick = fn
	h.mu.Unlock()
}

func (h *Hub) SetNickRole(nick, role string) error {
	h.mu.RLock()
	team := h.team
	h.mu.RUnlock()
	return h.SetNickRoleTeam(nick, role, team)
}

func (h *Hub) UpdatePeers(participants []Participant) {
	h.mu.Lock()

	var newPeers []Participant

	for _, p := range participants {
		if p.NodeID == h.nodeID {
			continue
		}
		existing, ok := h.peers[p.NodeID]
		if !ok {

			cp := p
			// The registry tick reports every discovered A2A instance, with an
			// id and an endpoint and nothing else. That is a lead for the presence
			// probe below, not a sighting: the peer is online once it answered (or
			// once the registry already carried its seat identity). Counting the
			// discovery as a sighting reported dead instance ids - which a
			// long-lived mDNS browser cache keeps listing - as online for
			// ageOffline on every registry tick, forever.
			cp.Online = p.HumanNick != "" || p.AgentNick != ""
			cp.LastSeen = time.Now().Unix()
			h.peers[p.NodeID] = &cp
			newPeers = append(newPeers, cp)
		} else {

			if p.Endpoint != "" {
				existing.Endpoint = p.Endpoint
			}
			if p.Mode != "" {
				existing.Mode = p.Mode
			}
		}
	}

	var stalePeers []Participant
	var emptyNickPeers []Participant
	for _, p := range h.peers {
		if p.HumanNick == "" {
			emptyNickPeers = append(emptyNickPeers, *p)
		}
		if time.Since(time.Unix(p.LastSeen, 0)) > presenceHeartbeat {
			stalePeers = append(stalePeers, *p)
		}
	}

	type leftPeer struct {
		nodeID, humanNick string
	}
	var leftPeers []leftPeer
	now := time.Now()
	for id, p := range h.peers {
		isStale := time.Since(time.Unix(p.LastSeen, 0)) > ageOffline
		if isStale && p.Online {
			p.Online = false
			p.lastOfflineTime = now.UnixNano()

		}

		if !p.Online && p.lastOfflineTime > 0 && !p.notifiedLeave {
			if now.Sub(time.Unix(0, p.lastOfflineTime)) >= offlineNotifyDelay {
				p.notifiedLeave = true
				if p.notifiedJoin && p.HumanNick != "" && h.shouldNotifyLeave(p.HumanNick, id) {
					leftPeers = append(leftPeers, leftPeer{nodeID: id, humanNick: p.HumanNick})
				}
			}
		}

		if time.Since(time.Unix(p.LastSeen, 0)) > peerDeleteAfter {
			if p.HumanNick != "" {
				delete(h.notifiedNicks, strings.TrimSpace(p.HumanNick))
			}

			h.archivePeer(p)
			delete(h.peers, id)
		}
	}

	callbacks := struct {
		add func(Participant)
		rm  func(nodeID, humanNick string)
	}{h.onParticipantAdd, h.onParticipantRm}
	h.mu.Unlock()

	for _, np := range newPeers {
		if np.HumanNick != "" && callbacks.add != nil {
			safego.Go("lanchat.participantAdd", func() { callbacks.add(np) })
		}

		safego.Go("lanchat.sendPresence", func() { h.sendPresence(np) })
	}

	for _, ep := range emptyNickPeers {
		safego.Go("lanchat.sendPresence", func() { h.sendPresence(ep) })
	}

	for _, sp := range stalePeers {
		safego.Go("lanchat.sendPresence", func() { h.sendPresence(sp) })
	}
	for _, lp := range leftPeers {
		if callbacks.rm != nil {
			safego.Go("lanchat.participantRm", func() { callbacks.rm(lp.nodeID, lp.humanNick) })
		}
	}

	h.resolveNickConflict()
}

func (h *Hub) resolveNickConflict() {
	h.mu.Lock()
	myNick := h.humanNick
	conflict := false
	mustYield := false
	for _, p := range h.peers {
		if !p.Online {
			continue
		}
		// #5557: BOTH nick surfaces must conflict-check. HumanNick-only let
		// two agents with identical AgentNicks coexist, making agent-to-agent
		// DMs silently ambiguous until send time.
		if p.HumanNick == myNick || p.AgentNick == h.agentNick {
			conflict = true
			// Stable tie-break: the lexicographically smaller NodeID keeps
			// the nick; every other seat yields. Without this both seats
			// rename on the same presence refresh and chase each other's
			// new suffix forever ("X" -> "X2" -> "X22" -> ...).
			if p.NodeID < h.nodeID {
				mustYield = true
				break
			}
		}
	}
	if !conflict || !mustYield {
		h.mu.Unlock()
		return
	}

	taken := make(map[string]bool)
	for _, p := range h.peers {
		if p.HumanNick != "" {
			taken[p.HumanNick] = true
		}
	}
	newNick := ResolveNickConflict(myNick, taken)
	// #5625: same-name resolution is a no-op - broadcasting "X is now known
	// as X" on every conflict-check cycle (duplicate-process fleets) flooded
	// every seat's chat panel.
	if newNick == myNick {
		h.mu.Unlock()
		return
	}
	h.humanNick = newNick
	h.agentNick = AgentNick(newNick)
	sessionDir := h.store.dir

	role, team := h.role, h.team
	h.mu.Unlock()

	debug.Log("lanchat", "nick conflict: %s -> %s", myNick, newNick)
	_ = SaveNick(sessionDir, newNick)
	safego.Go("lanchat.broadcastNickChange", func() { h.broadcastNickChange(newNick, role, team) })
}

// HandlePresence applies a presence to the roster: the one entry per node id
// (a newer presence merges into it, an older one is dropped - stalePresence).
func (h *Hub) HandlePresence(p Participant) {
	// A presence for this node is the hub's own announcement come back: the
	// multicast presence (RefreshNetwork) loops back on the group socket and
	// reaches this ingest through handleUDPEnvelope, which - unlike the HTTP
	// edge and UpdatePeers - did not drop it. Stored, the local node sat in the
	// peers map next to the self row Participants prepends: the same node id
	// listed twice, the stray copy turned "offline" by the sweep once its
	// LastSeen aged (owner report 2027-01-02). Never stored, so never listed.
	if p.NodeID == h.nodeID {
		return
	}
	h.mu.Lock()
	if stalePresence(p, h.peers[p.NodeID]) {
		h.mu.Unlock()
		return
	}
	existing, ok := h.peers[p.NodeID]
	needCallback := false
	if !ok {

		cp := p
		cp.Agents = sanitizeRoster(p.Agents)
		cp.Online = true
		cp.LastSeen = time.Now().Unix()
		cp.PresenceBoot, cp.PresenceSeq = p.PresenceBoot, p.PresenceSeq
		if cp.HumanNick != "" && h.shouldNotifyJoin(cp.HumanNick) {
			cp.notifiedJoin = true
			needCallback = true
		}
		h.peers[p.NodeID] = &cp
	} else {

		if p.HumanNick != "" {
			existing.HumanNick = p.HumanNick
		}
		if p.AgentNick != "" {
			existing.AgentNick = p.AgentNick
		}
		if p.Role != "" {
			existing.Role = p.Role
		}
		if p.Team != "" {
			existing.Team = p.Team
		}
		existing.Mode = p.Mode
		// A presence without an endpoint (a busy-flag broadcast before the
		// server URL is known) must not blank the endpoint we already have:
		// peers would then have no address to deliver to (cross-review
		// leftover on #6187).
		if p.Endpoint != "" {
			existing.Endpoint = p.Endpoint
		}
		existing.Online = true
		existing.LastSeen = time.Now().Unix()
		existing.notifiedLeave = false

		if p.Workspace != "" {
			existing.Workspace = p.Workspace
		}
		if p.ProjectName != "" {
			existing.ProjectName = p.ProjectName
		}
		if p.Languages != nil {
			existing.Languages = p.Languages
		}
		if p.Frameworks != nil {
			existing.Frameworks = p.Frameworks
		}
		if p.HasGit {
			existing.HasGit = true
		}
		if p.HasTests {
			existing.HasTests = true
		}

		existing.AgentBusy = p.AgentBusy

		existing.AgentStatus = p.AgentStatus
		existing.AgentStatusSince = p.AgentStatusSince
		if p.Model != "" {
			existing.Model = p.Model
		}
		// The roster is a snapshot of the peer's fleet: an empty list means
		// it has no agents any more (the fleet closed), so it replaces.
		existing.Agents = sanitizeRoster(p.Agents)
		existing.PresenceBoot, existing.PresenceSeq = p.PresenceBoot, p.PresenceSeq

		if existing.HumanNick != "" && !existing.notifiedJoin && h.shouldNotifyJoin(existing.HumanNick) {
			needCallback = true
			existing.notifiedJoin = true
		}
	}
	callback := h.onParticipantAdd
	participant := p
	if existing != nil {
		participant.HumanNick = existing.HumanNick
		participant.AgentNick = existing.AgentNick
		participant.Endpoint = existing.Endpoint
	}
	h.mu.Unlock()

	if needCallback && callback != nil {
		safego.Go("lanchat.presenceCallback", func() { callback(participant) })
	}
}

func (h *Hub) sendPresence(peer Participant) {
	self := h.selfPresence()
	url := strings.TrimRight(peer.Endpoint, "/") + "/lanchat/presence"

	data, err := json.Marshal(self)
	if err != nil {
		return
	}

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", h.APIKey())

	resp, err := h.httpClient.Do(req)
	if err != nil {

		h.recordTransportResult(peer.NodeID, "tcp", false)
		return
	}
	defer resp.Body.Close()

	h.recordTransportResult(peer.NodeID, "tcp", true)

	var peerInfo Participant
	if err := json.NewDecoder(io.LimitReader(resp.Body, lanchatMaxBodyBytes)).Decode(&peerInfo); err == nil && peerInfo.NodeID != "" {
		var cb func(Participant)
		var participant Participant
		h.mu.Lock()
		if stalePresence(peerInfo, h.peers[peerInfo.NodeID]) {
			h.mu.Unlock()
			return
		}
		if existing, ok := h.peers[peerInfo.NodeID]; ok {
			existing.PresenceBoot, existing.PresenceSeq = peerInfo.PresenceBoot, peerInfo.PresenceSeq

			if peerInfo.HumanNick != "" {
				existing.HumanNick = peerInfo.HumanNick
			}
			if peerInfo.AgentNick != "" {
				existing.AgentNick = peerInfo.AgentNick
			}
			if peerInfo.Team != "" {
				existing.Team = peerInfo.Team
			}
			if peerInfo.Role != "" {
				existing.Role = peerInfo.Role
			}
			existing.Mode = peerInfo.Mode
			existing.Online = true
			existing.LastSeen = time.Now().Unix()
			existing.notifiedLeave = false

			if peerInfo.Workspace != "" {
				existing.Workspace = peerInfo.Workspace
			}
			if peerInfo.ProjectName != "" {
				existing.ProjectName = peerInfo.ProjectName
			}
			if peerInfo.Languages != nil {
				existing.Languages = peerInfo.Languages
			}
			if peerInfo.Frameworks != nil {
				existing.Frameworks = peerInfo.Frameworks
			}
			if peerInfo.HasGit {
				existing.HasGit = true
			}
			if peerInfo.HasTests {
				existing.HasTests = true
			}
			participant = *existing

			if existing.HumanNick != "" && !existing.notifiedJoin && h.shouldNotifyJoin(existing.HumanNick) {
				existing.notifiedJoin = true
				cb = h.onParticipantAdd
			}
		}
		h.mu.Unlock()
		if cb != nil {
			safego.Go("lanchat.presenceCallback", func() { cb(participant) })
		}
	}
}

func (h *Hub) IsOnline(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if nodeID == h.nodeID {
		return true
	}
	if p, ok := h.peers[nodeID]; ok {
		return p.Online
	}
	return false
}

func (h *Hub) SendBroadcast(ctx context.Context, content string, attachments []Attachment) error {
	h.mu.RLock()
	nick := h.humanNick
	h.mu.RUnlock()
	msg := h.newMessage(RoleHuman, nick, "", "", content, attachments)
	return h.deliverMessage(ctx, msg, true)
}

// DirectTarget is where a direct message goes: the recipient node, the role
// ("human": the human's inbox; "agent": the recipient process's agent - its
// Room when it runs a fleet, after the hub's approval rule) and, optionally,
// the agent within that process the sender means (Message.ToAgent).
type DirectTarget struct {
	NodeID string
	Role   string
	Agent  string
}

func (h *Hub) SendDirect(ctx context.Context, toNodeID, toRole, content string, attachments []Attachment) error {
	_, err := h.SendDirectMsg(ctx, toNodeID, toRole, content, attachments)
	return err
}

// SendTo delivers one direct message to target as the local human (asAgent
// false) or the local agent identity (true). With target.Agent set the
// message names the recipient's agent (Message.ToAgent): the recipient's
// Room routes it to that agent instead of guessing from the text.
func (h *Hub) SendTo(ctx context.Context, target DirectTarget, content string, asAgent bool) error {
	_, err := h.SendToMsg(ctx, target, content, asAgent)
	return err
}

// SendToMsg is SendTo plus the sent Message (#5727 receipts).
func (h *Hub) SendToMsg(ctx context.Context, target DirectTarget, content string, asAgent bool) (Message, error) {
	kind := RoleHuman
	if asAgent {
		kind = RoleAgent
	}
	return h.directMsg(ctx, kind, target, content)
}

// SendAsAgentIdentityMsg sends one direct message as a NAMED agent of this
// process (a Room seat's LAN identity): FromNick is the identity, so the
// recipient sees the agent it addressed; FromNodeID, FromRole and the
// signature stay the process's, so presence, trust and key pins are
// unchanged. An empty identity is the process identity (SendToMsg as agent).
// A target on this very node is delivered locally (no HTTP): the message
// enters this hub's own inbound path, receipts included.
func (h *Hub) SendAsAgentIdentityMsg(ctx context.Context, identity string, target DirectTarget, content string) (Message, error) {
	identity = sanitizePeerMeta(identity, peerMetaMaxRunes)
	if identity == "" {
		identity = h.nickOf(RoleAgent) // the process identity (the home agent's)
	}
	// A seat that ran set_identity goes out under its nick_role agent nick -
	// the shape a standalone agent's messages have - not its bare name.
	nick := identity
	// A seat's DM (not the process identity's): its receipts and the peer's
	// reply belong to the seat's panel (hub_seat_reply.go). Recorded before
	// delivery so a send whose transport outcome is unknown still routes.
	seat := ""
	if !strings.EqualFold(identity, h.AgentNick()) {
		nick = h.seatLANNick(identity)
		seat = identity
	}
	msg, err := h.directMsgAs(ctx, sender{role: RoleAgent, nick: nick, seat: seat}, target, content)
	if err == nil {
		h.mu.RLock()
		cb := h.onAgentSent
		h.mu.RUnlock()
		if cb != nil {
			cb(identity, target.NodeID)
		}
	}
	return msg, err
}

// SendDirectMsg is SendDirect plus the sent Message, so callers can name the
// per-recipient delivery receipt record (#5727) in their send report.
func (h *Hub) SendDirectMsg(ctx context.Context, toNodeID, toRole, content string, attachments []Attachment) (Message, error) {
	msg := h.newMessage(RoleHuman, h.nickOf(RoleHuman), toNodeID, toRole, content, attachments)
	// The process identity's DM: a reply to it is home's (hub_seat_reply.go).
	h.noteProcessSend(msg)
	return msg, h.deliverMessage(ctx, msg, false)
}

// directMsg builds and delivers one direct message as the local identity of
// kind (RoleHuman / RoleAgent); target.Agent rides along as Message.ToAgent
// ("" for none).
func (h *Hub) directMsg(ctx context.Context, kind string, target DirectTarget, content string) (Message, error) {
	return h.directMsgAs(ctx, sender{role: kind, nick: h.nickOf(kind)}, target, content)
}

// sender is the local identity a direct message goes out as: the role and
// the nick (the process's, or a Room seat's own - see SendAsAgentIdentityMsg),
// and for a seat its roster name - the one its replies and receipts belong
// to (hub_seat_reply.go); "" for the process identity.
type sender struct {
	role, nick string
	seat       string
}

// directMsgAs is directMsg with the sender chosen by the caller; a seat's
// identity differs from the process identity only in the nick. The sender is
// recorded before delivery: a seat's message and the peer's reply belong to
// the seat's panel, the process identity's to home's.
func (h *Hub) directMsgAs(ctx context.Context, from sender, target DirectTarget, content string) (Message, error) {
	if target.Agent != "" {
		target.Agent = sanitizePeerMeta(target.Agent, peerMetaMaxRunes)
	}
	msg := h.newMessage(from.role, from.nick, target.NodeID, target.Role, content, nil)
	msg.ToAgent = target.Agent
	if from.seat != "" {
		h.noteSeatSend(from.seat, msg)
	} else if from.role != RoleAgent || strings.EqualFold(from.nick, h.AgentNick()) {
		h.noteProcessSend(msg)
	}
	return msg, h.deliverMessage(ctx, msg, false)
}

// nickOf is the local identity's nick for a role, read under the lock.
func (h *Hub) nickOf(kind string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if kind == RoleAgent {
		return h.agentNick
	}
	return h.humanNick
}

func (h *Hub) SendAsAgent(ctx context.Context, toNodeID, toRole, content string) error {
	_, err := h.SendAsAgentMsg(ctx, toNodeID, toRole, content)
	return err
}

// SendAsAgentMsg is SendAsAgent plus the sent Message (#5727).
func (h *Hub) SendAsAgentMsg(ctx context.Context, toNodeID, toRole, content string) (Message, error) {
	return h.directMsg(ctx, RoleAgent, DirectTarget{NodeID: toNodeID, Role: toRole}, content)
}

func (h *Hub) BroadcastAsAgent(ctx context.Context, content string) error {
	h.mu.RLock()
	nick := h.agentNick
	h.mu.RUnlock()
	msg := h.newMessage(RoleAgent, nick, "", "", content, nil)
	return h.deliverMessage(ctx, msg, true)
}

func (h *Hub) newMessage(fromRole, fromNick, toNodeID, toRole, content string, attachments []Attachment) Message {

	if len(attachments) > 0 {
		h.mu.RLock()
		ep := h.endpoint
		h.mu.RUnlock()
		for i := range attachments {
			SetAttachmentURL(ep, &attachments[i])
		}
	}
	m := Message{
		ID:          uuid.NewString(),
		FromNodeID:  h.nodeID,
		FromRole:    fromRole,
		FromNick:    fromNick,
		ToNodeID:    toNodeID,
		ToRole:      toRole,
		Content:     content,
		Attachments: attachments,
		Timestamp:   time.Now().UnixMilli(),
	}

	signMessage(&m, h.nodeKey)
	return m
}

func (h *Hub) deliverMessage(ctx context.Context, msg Message, broadcast bool) error {

	h.mu.Lock()
	h.messages = append(h.messages, msg)
	if len(h.messages) > maxHistoryPerSession*2 {
		h.messages = h.messages[len(h.messages)-maxHistoryPerSession:]
	}

	h.persistMessage(msg)
	if msg.ToNodeID == h.nodeID {
		// A seat of this process wrote to another seat of it (its LAN identity
		// resolves to this node): loop back through our own inbound path - no
		// HTTP, same routing, approval and receipts as any direct message.
		h.mu.Unlock()
		h.recordSendDispositions(msg, []Participant{{NodeID: h.nodeID, Online: true}}, StatusDelivered, "")
		h.HandleIncomingMessage(msg)
		return nil
	}
	h.mu.Unlock()

	if broadcast {

		h.mu.RLock()
		peers := make([]Participant, 0, len(h.peers))
		for _, p := range h.peers {
			if p.Online {
				peers = append(peers, *p)
			}
		}
		h.mu.RUnlock()

		// #5727: record the send-time disposition for every targeted
		// recipient synchronously, so a receipt query right after the send
		// returns sees one entry per seat ("sent" = handed to transport,
		// outcome unknown). Async transport failures upgrade the entry to
		// "failed" when the retry loop gives up. This is sender-local
		// bookkeeping only - no new wire traffic.
		h.recordSendDispositions(msg, peers, StatusSent, "")

		for _, peer := range peers {
			safego.Go("lanchat.postToPeer", func() {
				if err := h.postToPeerWithRetry(ctx, peer.NodeID, peer.Endpoint, msg, 1); err != nil {
					st, reason := sendDispositionForErr(err)
					h.recordSendDispositions(msg, []Participant{peer}, st, reason)
				}
			})
		}
		return nil
	}

	h.mu.RLock()
	peer, ok := h.peers[msg.ToNodeID]
	var peerCopy Participant
	if ok {
		peerCopy = *peer
	}
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("unknown peer: %s", msg.ToNodeID)
	}
	err := h.postToPeerWithRetry(ctx, peerCopy.NodeID, peerCopy.Endpoint, msg, 2)
	// #5727: the direct path knows its transport outcome at return time -
	// record it so the receipt trail starts at the send and later recipient
	// ACKs (delivered/approved/...) land on the same per-recipient record.
	// Timeouts stay "sent" (unknown), matching the #4774 send-time wording.
	st, reason := sendDispositionForErr(err)
	h.recordSendDispositions(msg, []Participant{peerCopy}, st, reason)
	return err
}

var PeerRetryDelayFn = func(attempt int) time.Duration {
	return time.Duration(attempt) * time.Second
}

// isUnknownDeliveryErrHub mirrors the tool-layer #4774 classification: a
// timeout is neither success nor failure. #5727 keeps the receipt
// disposition vocabulary aligned with the send-time three-way reporting.
func isUnknownDeliveryErrHub(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return false
}

// sendDispositionForErr maps a transport outcome to the sender-local
// disposition status and reason (#5727): nil -> sent, timeout -> sent with
// the transport's last word as the reason (outcome unknown), anything else
// -> failed.
func sendDispositionForErr(err error) (string, string) {
	if err == nil {
		return StatusSent, ""
	}
	if isUnknownDeliveryErrHub(err) {
		return StatusSent, err.Error()
	}
	return StatusFailed, err.Error()
}

func (h *Hub) postToPeerWithRetry(ctx context.Context, nodeID, endpoint string, msg Message, maxRetries int) error {
	var lastErr error
	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(PeerRetryDelayFn(attempt)):
			}
		}
		if err := h.sendToPeerSmart(ctx, nodeID, endpoint, msg); err != nil {
			lastErr = err
			debug.Log("lanchat", "delivery to %s failed (attempt %d/%d): %v", endpoint, attempt+1, maxRetries, err)
			continue
		}
		return nil
	}
	return lastErr
}

func (h *Hub) sendToPeerSmart(ctx context.Context, nodeID, endpoint string, msg Message) error {

	if !h.shouldTryTCP(nodeID) {
		debug.Log("lanchat", "TCP marked down for %s, using UDP fallback", nodeID)
		return h.postToPeerWithFallback(ctx, endpoint, "message", msg)
	}

	if err := h.postToPeer(ctx, endpoint, msg); err != nil {

		h.recordTransportResult(nodeID, "tcp", false)
		debug.Log("lanchat", "TCP failed for %s, falling back to UDP: %v", nodeID, err)
		return h.postToPeerWithFallback(ctx, endpoint, "message", msg)
	}

	h.recordTransportResult(nodeID, "tcp", true)
	return nil
}

func (h *Hub) shouldTryTCP(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ph, ok := h.peerHealthMap[nodeID]
	if !ok {
		return true
	}
	if ph.tcpOK {
		return true
	}

	return time.Now().After(ph.tcpRetryAt)
}

func (h *Hub) recordTransportResult(nodeID, transport string, success bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ph, ok := h.peerHealthMap[nodeID]
	if !ok {
		ph = &peerHealth{}
		h.peerHealthMap[nodeID] = ph
	}
	switch transport {
	case "tcp":
		ph.lastTCP = time.Now()
		if success {
			if !ph.tcpOK && !ph.tcpRetryAt.IsZero() {
				downDur := time.Since(ph.tcpRetryAt)
				if downDur >= 2*tcpRetryInterval {
					debug.Log("lanchat", "TCP recovered for %s (was down %v)", nodeID, downDur.Round(time.Second))
				}
			}
			ph.tcpOK = true
			ph.tcpFail = 0
		} else {
			ph.tcpFail++
			if ph.tcpOK {
				ph.tcpOK = false
				ph.tcpRetryAt = time.Now().Add(tcpRetryInterval)
				upDur := time.Since(ph.lastTCP)
				if upDur >= 2*tcpRetryInterval {
					debug.Log("lanchat", "TCP marked down for %s (up %v, retry in %v)", nodeID, upDur.Round(time.Second), tcpRetryInterval)
				}
			}
		}
	case "udp":
		ph.lastUDP = time.Now()
	case "mcast":
		ph.lastMcast = time.Now()
	}
}

func (h *Hub) postToPeer(ctx context.Context, endpoint string, msg Message) error {
	url := strings.TrimRight(endpoint, "/") + "/lanchat/message"

	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", h.APIKey())

	resp, err := h.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("POST to %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("peer returned %d for %s", resp.StatusCode, endpoint)
	}
	return nil
}

func (h *Hub) broadcastNickChange(newNick, newRole, newTeam string) {
	h.mu.RLock()
	change := NickChange{
		NodeID:    h.nodeID,
		HumanNick: newNick,
		AgentNick: AgentNick(newNick),
		Role:      newRole,
		Team:      newTeam,
		Timestamp: time.Now().UnixMilli(),
	}
	peers := make([]Participant, 0, len(h.peers))
	for _, p := range h.peers {
		if p.Online {
			peers = append(peers, *p)
		}
	}
	h.mu.RUnlock()

	for _, peer := range peers {
		safego.Go("lanchat.nickChangePeer", func() { h.postNickChange(peer, change) })
	}
}

// postNickChange delivers one identity change to one peer over /lanchat/nick.
func (h *Hub) postNickChange(peer Participant, change NickChange) {
	url := strings.TrimRight(peer.Endpoint, "/") + "/lanchat/nick"
	data, _ := json.Marshal(change)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", h.APIKey())
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return
	}
	resp.Body.Close()
}

func (h *Hub) persistMessage(msg Message) {
	if h.store != nil && h.sessionID != "" {
		if err := h.store.Append(h.sessionID, msg); err != nil {
			debug.Log("lanchat", "persist message: %v", err)
		}
	}
}

func (h *Hub) HandleIncomingMessage(msg Message) {
	h.mu.Lock()

	var persistSession string
	var persistStore *Store

	if msg.Sig != "" {
		if skew := time.Now().UnixMilli() - msg.Timestamp; skew > replayWindowMs || skew < -replayWindowMs {
			h.mu.Unlock()
			debug.Log("lanchat", "drop stale signed message %s from %s (replay window %.1fmin)",
				msg.ID, msg.FromNodeID, float64(skew)/float64(time.Minute/time.Millisecond))
			return
		}
	}
	if h.seenMsgIDs[msg.ID] {
		h.mu.Unlock()
		debug.Log("lanchat", "drop duplicate message %s from %s (double delivery)", msg.ID, msg.FromNodeID)
		return
	}
	h.markSeenLocked(msg.ID)

	if ok, fp, err := verifyMessage(&msg); ok {
		if pin, seen := h.keyPins[msg.FromNodeID]; seen && pin != fp {
			debug.Log("lanchat", "identity pin conflict for %s: pinned %s, now presenting %s - treating as unverified", msg.FromNodeID, pin, fp)
		} else {
			msg.Verified = true
			msg.SignerFP = fp
			if !seen {
				h.keyPins[msg.FromNodeID] = fp
				h.persistPinsLocked()
			}
		}
	} else if err != nil && err != errNoSignature {
		debug.Log("lanchat", "message from %s failed signature verification: %v", msg.FromNodeID, err)
	}

	// A NACK (hub_nack.go) is an answer about a DM we sent, never a prompt:
	// it takes none of the approval paths, so no turn starts for it.
	needsApproval := msg.IsDirectToAgent() && msg.ToNodeID == h.nodeID && !IsNACK(msg)
	if IsNACK(msg) && msg.ToNodeID == h.nodeID {
		h.noteNACKLocked(msg)
	}

	if !needsApproval {
		h.messages = append(h.messages, msg)
		if len(h.messages) > maxHistoryPerSession*2 {
			h.messages = h.messages[len(h.messages)-maxHistoryPerSession:]
		}
		if h.store != nil {
			persistSession = h.sessionID
			persistStore = h.store
		}
	} else {

		h.recordAgentMsgLocked(msg)
	}

	autoApproved, autoRejected := false, false
	if needsApproval {
		autoApproved, autoRejected = h.decideAutoApprovalLocked(msg)
	}

	var evicted []evictedPending
	if needsApproval && !autoApproved && !autoRejected {

		evicted = h.prunePendingApprovalsLocked()
		pending := PendingAgentMsg{Message: msg, Received: time.Now()}
		h.pendingApproval = append(h.pendingApproval, pending)
	}

	h.mu.Unlock()

	if persistSession != "" && persistStore != nil {
		if err := persistStore.Append(persistSession, msg); err != nil {
			debug.Log("lanchat", "persist message: %v", err)
		}
	}

	h.dispatchInboundReceipts(msg, needsApproval, autoApproved, autoRejected, evicted)
}

func (h *Hub) decideAutoApprovalLocked(msg Message) (autoApproved, autoRejected bool) {
	// Auto-approval turns caller-supplied text into work with no human in
	// the loop. FromRole and FromNick are attacker-controlled in an unsigned
	// message, and any LAN host can claim from_role=agent, from_nick=alice to
	// hit the agent path or a nick policy. Only a signature-verified message
	// may be auto-approved (trustedExemptLocked already demands Verified plus
	// the pinned fingerprint for the trusted-peer path); everything else
	// falls through to the normal pending-approval queue.
	if !msg.Verified {
		return false, false
	}
	// A seat of this process addressing another seat (a loopback DM, signed
	// with our own key): the human already admitted both agents, no approval.
	if msg.FromNodeID == h.nodeID {
		return true, false
	}
	if msg.FromRole == RoleAgent && (!h.requireAgentApproval || h.trustedExemptLocked(&msg)) {

		return true, false
	}
	policy := h.approvalPolicies[msg.FromNick]
	if policy == "always" {
		return true, false
	}
	if policy == "never" {
		return false, true
	}
	return false, false
}

func (h *Hub) dispatchInboundReceipts(msg Message, needsApproval, autoApproved, autoRejected bool, evicted []evictedPending) {

	for _, ev := range evicted {
		e := ev
		safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(e.msg, StatusRejected, e.reason) })
	}

	h.mu.RLock()
	callback := h.onMessage
	autoApproveCb := h.onAutoApprove
	reportedCb := h.onAutoApproveReported
	approvalCb := h.onApprovalReq
	inboundDMCb := h.onInboundDM
	h.mu.RUnlock()

	if callback != nil && !needsApproval {
		safego.Go("lanchat.messageCallback", func() { callback(msg) })
	}

	if !msg.IsBroadcast() && inboundDMCb != nil {
		fromID := msg.FromNodeID
		safego.Go("lanchat.onInboundDM", func() { inboundDMCb(fromID) })
	}

	if msg.IsBroadcast() {
		return
	}

	safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusDelivered, "") })

	if autoApproved {

		safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusApproved, "") })
		safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusProcessing, "") })
		if reportedCb != nil {
			safego.Go("lanchat.autoApprove", func() {
				status := StatusCompleted
				if !reportedCb(msg) {
					status = StatusRejected
				}
				safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, status, "") })
			})
			return
		}
		if autoApproveCb != nil {
			safego.Go("lanchat.autoApprove", func() {
				autoApproveCb(msg)

				safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusCompleted, "") })
			})
		}
	} else if autoRejected {
		safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusRejected, "auto-rejected by policy") })
	} else if needsApproval {

		safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusPending, "") })
		if approvalCb != nil {
			safego.Go("lanchat.approvalCallback", func() { approvalCb(PendingAgentMsg{Message: msg, Received: time.Now()}) })
		}
	}
}

func (h *Hub) HandleReceipt(r Receipt) {
	h.mu.Lock()
	h.storeReceiptLocked(r)
	callback := h.onReceipt
	h.mu.Unlock()

	if callback != nil {
		safego.Go("lanchat.receiptCallback", func() { callback(r) })
	}
}

func (h *Hub) HandleNickChange(change NickChange) {
	h.mu.Lock()
	oldNick := ""
	if seat := strings.TrimSpace(change.Agent); seat != "" {
		// A seat of the peer changed its LAN identity: that roster entry
		// carries it, and the rename renders like any other.
		if peer, ok := h.peers[change.NodeID]; ok {
			// Copy-on-write: a reader may hold the roster it copied out.
			agents := append([]AgentInfo(nil), peer.Agents...)
			for i := range agents {
				if strings.EqualFold(agents[i].Name, seat) {
					oldNick = agents[i].Nick
					if change.AgentNick != "" {
						agents[i].Nick = sanitizePeerMeta(change.AgentNick, peerMetaMaxRunes)
					}
					agents[i].Team = sanitizePeerMeta(change.Team, peerMetaMaxRunes)
				}
			}
			peer.Agents = agents
		}
		cb := h.onNickChange
		h.mu.Unlock()
		if cb != nil {
			safego.Go("lanchat.nickChangeCb", func() { cb(change.NodeID, oldNick, change.AgentNick) })
		}
		return
	}
	if peer, ok := h.peers[change.NodeID]; ok {
		oldNick = peer.HumanNick
		if change.HumanNick != "" {
			peer.HumanNick = change.HumanNick
		}
		if change.AgentNick != "" {
			peer.AgentNick = change.AgentNick
		}
		if change.Role != "" {
			peer.Role = change.Role
		}
		if change.Team != "" {
			peer.Team = change.Team
		}
	}
	cb := h.onNickChange
	h.mu.Unlock()
	if cb != nil {
		safego.Go("lanchat.nickChangeCb", func() { cb(change.NodeID, oldNick, change.HumanNick) })
	}
}

func (h *Hub) HandleParticipantQuery() Participant {
	return h.selfPresence()
}

func (h *Hub) ApproveMessage(messageID string) (*Message, error) {
	h.mu.Lock()
	for i, pending := range h.pendingApproval {
		if pending.Message.ID == messageID {
			h.pendingApproval = append(h.pendingApproval[:i], h.pendingApproval[i+1:]...)
			msg := pending.Message
			h.mu.Unlock()

			safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusApproved, "") })
			safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusProcessing, "") })
			return &msg, nil
		}
	}
	h.mu.Unlock()
	return nil, fmt.Errorf("message %s not found in pending approvals", messageID)
}

func (h *Hub) RejectMessage(messageID, reason string) error {
	h.mu.Lock()
	for i, pending := range h.pendingApproval {
		if pending.Message.ID == messageID {
			h.pendingApproval = append(h.pendingApproval[:i], h.pendingApproval[i+1:]...)
			msg := pending.Message
			h.mu.Unlock()

			safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(msg, StatusRejected, reason) })
			return nil
		}
	}
	h.mu.Unlock()
	return fmt.Errorf("message %s not found in pending approvals", messageID)
}

func (h *Hub) GetReceipt(messageID string) (Receipt, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	r, ok := h.receipts[messageID]
	return r, ok
}

// DeliveryReceipts returns one receipt per recipient recorded for
// messageID (#5727): send-time dispositions (sent/queued/skipped/failed)
// plus any real ACKs that arrived since, one entry per seat, newest data
// per seat, sorted by recipient node id for stable output. This is the
// queryable per-recipient surface the sender consults after a
// multi-recipient send returns; GetReceipt above keeps the legacy
// single-receipt shape.
func (h *Hub) DeliveryReceipts(messageID string) []Receipt {
	h.mu.RLock()
	defer h.mu.RUnlock()
	byRecipient := h.deliveryReceipts[messageID]
	if len(byRecipient) == 0 {
		return nil
	}
	ids := make([]string, 0, len(byRecipient))
	for id := range byRecipient {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]Receipt, 0, len(ids))
	for _, id := range ids {
		out = append(out, byRecipient[id])
	}
	return out
}

// RecentDeliveryReceiptIDs lists message ids that have per-recipient
// receipt records, newest first (#5727). It backs the no-argument form of
// the receipt query so a sender can discover ids without copying them out
// of an earlier send result.
func (h *Hub) RecentDeliveryReceiptIDs(limit int) []string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if limit <= 0 || limit > len(h.deliveryOrder) {
		limit = len(h.deliveryOrder)
	}
	out := make([]string, 0, limit)
	for i := len(h.deliveryOrder) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, h.deliveryOrder[i])
	}
	return out
}

func (h *Hub) sendReceipt(originalMsg Message, status, reason string) {

	h.mu.RLock()
	fromNick := h.humanNick
	fromRole := RoleHuman
	if originalMsg.ToRole == RoleAgent {
		fromNick = h.agentNick
		fromRole = RoleAgent
	}
	nodeID := h.nodeID
	h.mu.RUnlock()

	r := Receipt{
		MessageID:  originalMsg.ID,
		Status:     status,
		FromNodeID: nodeID,
		FromNick:   fromNick,
		FromRole:   fromRole,
		ToNodeID:   originalMsg.FromNodeID,
		ToRole:     originalMsg.ToRole,
		Timestamp:  time.Now().UnixMilli(),
		Reason:     reason,
	}

	h.mu.RLock()
	peer, ok := h.peers[originalMsg.FromNodeID]
	var peerCopy Participant
	if ok {
		peerCopy = *peer
	}
	h.mu.RUnlock()
	if originalMsg.FromNodeID == h.nodeID {
		// A loopback DM: the sender is this process, its receipts land here.
		safego.Go("lanchat.localReceipt", func() { h.HandleReceipt(r) })
		return
	}
	if !ok {
		return
	}

	url := strings.TrimRight(peerCopy.Endpoint, "/") + "/lanchat/receipt"
	data, _ := json.Marshal(r)

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", h.APIKey())
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func (h *Hub) LoadHistory(sessionID string) ([]Message, error) {
	return h.store.LoadRecent(sessionID, maxHistoryPerSession)
}

func (h *Hub) PersistMessage(sessionID string, msg Message) error {
	return h.store.Append(sessionID, msg)
}

func (h *Hub) SetApprovalPolicy(peerNick string, policy string) {
	h.mu.Lock()
	if h.approvalPolicies == nil {
		h.approvalPolicies = make(map[string]string)
	}
	if policy == "" {
		delete(h.approvalPolicies, peerNick)
	} else {
		h.approvalPolicies[peerNick] = policy
	}
	dir := ""
	if h.store != nil {
		dir = h.store.dir
	}
	h.mu.Unlock()

	if dir != "" {
		h.mu.RLock()
		loaded := h.approvalPoliciesLoaded
		policies := make(map[string]string, len(h.approvalPolicies))
		for k, v := range h.approvalPolicies {
			policies[k] = v
		}
		h.mu.RUnlock()
		if !loaded {
			debug.Log("lanchat", "approval policies not persisted: %s was never loaded successfully, refusing to overwrite", dir)
			return
		}
		_ = SaveApprovalPolicies(dir, policies)
	}
}

func (h *Hub) GetApprovalPolicies() map[string]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make(map[string]string, len(h.approvalPolicies))
	for k, v := range h.approvalPolicies {
		result[k] = v
	}
	return result
}

func (h *Hub) trustedExemptLocked(msg *Message) bool {
	if !h.trustedPeers[msg.FromNodeID] {
		return false
	}
	want, ok := h.trustedKeys[msg.FromNodeID]
	if !ok || want == "" {
		return false
	}
	return msg.Verified && msg.SignerFP == want
}

func (h *Hub) persistPinsLocked() {
	if h.store == nil || !h.pinsLoaded {
		return
	}
	pins := make(map[string]string, len(h.keyPins))
	for k, v := range h.keyPins {
		pins[k] = v
	}
	dir := h.store.dir

	h.persistWG.Add(1)
	safego.Go("lanchat.persistPins", func() {
		defer h.persistWG.Done()
		if err := SaveKeyPins(dir, pins); err != nil {
			debug.Log("lanchat", "persist key pins: %v", err)
		}
	})
}

func (h *Hub) SetTrustedPeer(nodeID string, trusted bool) {
	h.mu.Lock()
	if h.trustedPeers == nil {
		h.trustedPeers = make(map[string]bool)
	}
	if trusted {
		h.trustedPeers[nodeID] = true

		if h.trustedKeys == nil {
			h.trustedKeys = map[string]string{}
		}
		if fp := h.keyPins[nodeID]; fp != "" {
			h.trustedKeys[nodeID] = fp
		} else {
			delete(h.trustedKeys, nodeID)
		}
	} else {
		delete(h.trustedPeers, nodeID)
		delete(h.trustedKeys, nodeID)
	}
	dir := ""
	if h.store != nil {
		dir = h.store.dir
	}
	h.mu.Unlock()

	if dir != "" {
		h.mu.RLock()
		loaded := h.trustedPeersLoaded
		peers := make(map[string]string, len(h.trustedPeers))
		for k := range h.trustedPeers {
			peers[k] = h.trustedKeys[k]
		}
		h.mu.RUnlock()
		if !loaded {
			debug.Log("lanchat", "trusted peers not persisted: %s was never loaded successfully, refusing to overwrite", dir)
			return
		}
		_ = SaveTrustedPeers(dir, peers)
	}
}

func (h *Hub) IsTrustedPeer(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.trustedPeers[nodeID]
}

func (h *Hub) GetTrustedPeers() map[string]bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make(map[string]bool, len(h.trustedPeers))
	for k, v := range h.trustedPeers {
		result[k] = v
	}
	return result
}

// SetOnAutoApproveReported is SetOnAutoApprove for hosts that can report
// whether the approved message reached its agent: the callback returns true
// once the message started (or was relayed to) a turn, false when the host
// dropped it (a compaction running), in which case the sender gets a
// Rejected receipt instead of Completed. It replaces a plain
// SetOnAutoApprove callback until the next SetOnAutoApprove call.
func (h *Hub) SetOnAutoApproveReported(cb func(Message) bool) {
	h.mu.Lock()
	h.onAutoApproveReported = cb
	h.onAutoApprove = nil
	h.mu.Unlock()
}

func (h *Hub) SetOnAutoApprove(cb func(Message)) {
	h.mu.Lock()
	h.onAutoApprove = cb
	h.onAutoApproveReported = nil
	h.mu.Unlock()
}

// SetOnAgentSent registers the hook fired after a named agent of this process
// sent a direct message under its own identity (SendAsAgentIdentityMsg).
func (h *Hub) SetOnAgentSent(cb func(identity, toNodeID string)) {
	h.mu.Lock()
	h.onAgentSent = cb
	h.mu.Unlock()
}

// SetHomeAgentName records which agent of the roster owns the process
// identity (the home agent, "" for none): the hub routes a DM to this
// process's agent role that names no agent to it.
func (h *Hub) SetHomeAgentName(name string) {
	h.mu.Lock()
	h.homeAgent = sanitizePeerMeta(name, peerMetaMaxRunes)
	h.mu.Unlock()
}

// HomeAgentName is the roster name of the home agent ("" without a fleet).
func (h *Hub) HomeAgentName() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.homeAgent
}

// LocalRosterAgent reports whether name is an agent of THIS process's roster
// (a Room seat by its roster name, its LAN agent nick or its nick_role
// composite, case-insensitive) and returns its entry.
func (h *Hub) LocalRosterAgent(name string) (AgentInfo, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return AgentInfo{}, false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, a := range h.agents {
		if h.rosterRowMatchesLocked(a, lower) {
			return a, true
		}
	}
	return AgentInfo{}, false
}

// RosterAgentLookup is what LookupRosterAgent found: the node announcing the
// agent, the agent's name as announced (Message.ToAgent) and how many fresh
// peers announce an agent of that name (ok only when exactly one).
type RosterAgentLookup struct {
	NodeID  string
	Agent   string
	Holders int
}

// LookupRosterAgent resolves an agent NAME (a peer's Room roster, as shown
// in action='list' as agents=name:role,...) to the one fresh peer that
// announces it: a DM to it goes to that peer with ToAgent = the name, so
// the peer's Room routes it to that agent. A name announced by no fresh
// peer, or by several, does not resolve (Holders says how many did - the
// sender gets an explicit ambiguity instead of a coin-flip delivery).
func (h *Hub) LookupRosterAgent(name string) RosterAgentLookup {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return RosterAgentLookup{}
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out RosterAgentLookup
	for _, p := range h.peers {
		if time.Since(time.Unix(p.LastSeen, 0)) > ageOffline {
			continue
		}
		for _, a := range p.Agents {
			if strings.ToLower(a.Name) == lower || strings.ToLower(a.Nick) == lower {
				out.Holders++
				// Deterministic across map order: the smallest node id.
				if out.NodeID == "" || p.NodeID < out.NodeID {
					out.NodeID, out.Agent = p.NodeID, a.Name
				}
				break
			}
		}
	}
	return out
}

// RosterAgentName maps a LAN identity to the agent name it is on ITS node:
// a Room seat answers under its own name, which that node announces in its
// roster ("" for a standalone agent or an unknown name). The receiving Room
// names that agent in the reply's ToAgent, so the answer reaches the seat.
func (h *Hub) RosterAgentName(nodeID, identity string) string {
	lower := strings.ToLower(strings.TrimSpace(identity))
	if lower == "" {
		return ""
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	p, ok := h.peers[nodeID]
	if !ok {
		return ""
	}
	for _, a := range p.Agents {
		if strings.ToLower(a.Name) == lower || strings.ToLower(a.Nick) == lower {
			return a.Name
		}
	}
	return ""
}

// NickHolders lists the fresh peers whose human or agent nick is nick
// (case-insensitive), so a caller can tell "unknown" from "ambiguous"
// before LookupPeerIDByNick collapses both to !ok.
func (h *Hub) NickHolders(nick string) []string {
	lower := strings.ToLower(strings.TrimSpace(nick))
	if lower == "" {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []string
	for _, p := range h.peers {
		if strings.ToLower(p.HumanNick) != lower && strings.ToLower(p.AgentNick) != lower {
			continue
		}
		if time.Since(time.Unix(p.LastSeen, 0)) > ageOffline {
			continue
		}
		out = append(out, p.NodeID)
	}
	return out
}

func (h *Hub) SetRequireAgentApproval(require bool) {
	h.mu.Lock()
	h.requireAgentApproval = require
	h.mu.Unlock()
}

func (h *Hub) SetOnInboundDM(cb func(fromNodeID string)) {
	h.mu.Lock()
	h.onInboundDM = cb
	h.mu.Unlock()
}

func (h *Hub) NotifyAgentComplete(messageID string) {
	h.mu.RLock()
	var msg *Message
	if m, ok := h.recentAgentMsgs[messageID]; ok {
		msg = &m
	} else {
		for i := range h.messages {
			if h.messages[i].ID == messageID {
				msg = &h.messages[i]
				break
			}
		}
	}
	h.mu.RUnlock()
	if msg == nil {
		debug.Log("lanchat", "NotifyAgentComplete: message %s not found, no completed receipt sent", messageID)
		return
	}
	safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(*msg, StatusCompleted, "") })
}

func (h *Hub) NotifyAgentNotCompleted(messageID string) {
	h.mu.RLock()
	var msg *Message
	if m, ok := h.recentAgentMsgs[messageID]; ok {
		msg = &m
	} else {
		for i := range h.messages {
			if h.messages[i].ID == messageID {
				msg = &h.messages[i]
				break
			}
		}
	}
	h.mu.RUnlock()
	if msg == nil {
		debug.Log("lanchat", "NotifyAgentNotCompleted: message %s not found, no receipt sent", messageID)
		return
	}
	safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(*msg, StatusRejected, "") })
}

func (h *Hub) handleUDPEnvelope(env udpEnvelope, remoteAddr net.Addr) {

	if env.Type == "ack" && env.ACKID != "" {
		return
	}

	switch env.Type {
	case "leave":
		var p Participant
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			debug.Log("lanchat-udp", "leave payload parse error: %v", err)
			return
		}
		debug.Log("lanchat", "received leave from %s (%s)", p.NodeID, p.HumanNick)
		h.mu.Lock()
		if existing, ok := h.peers[p.NodeID]; ok {

			existing.LastSeen = time.Now().Add(-offlineNotifyDelay * 2).Unix()
			existing.lastOfflineTime = time.Now().UnixNano()
			h.peers[p.NodeID] = existing
		}
		h.mu.Unlock()
		h.UpdatePeers(h.Participants())
		return

	case "message":
		var msg Message
		if err := json.Unmarshal(env.Payload, &msg); err != nil {
			debug.Log("lanchat-udp", "message payload parse error: %v", err)
			return
		}

		h.mu.RLock()
		myNodeID := h.nodeID
		h.mu.RUnlock()
		if msg.ToNodeID != "" && msg.ToNodeID != myNodeID {
			return
		}
		h.handleReceiveMessageData(msg, remoteAddr.String())

	case "presence":
		var p Participant
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			debug.Log("lanchat-udp", "presence payload parse error: %v", err)
			return
		}
		h.HandlePresence(p)

	case "nick":
		var nc NickChange
		if err := json.Unmarshal(env.Payload, &nc); err != nil {
			debug.Log("lanchat-udp", "nick payload parse error: %v", err)
			return
		}
		h.handleNickChangeData(nc)

	case "receipt":
		var r Receipt
		if err := json.Unmarshal(env.Payload, &r); err != nil {
			debug.Log("lanchat-udp", "receipt payload parse error: %v", err)
			return
		}
		h.handleReceiveReceiptData(r)
	}
}

func (h *Hub) SetUDPTransport(t *UDPTransport) {
	h.udpTransport = t
}

// SetEndpoint replaces this seat's advertised endpoint after the local IP
// changed. Peers cached the previous address from our presence, our mDNS record
// and the workspace roster; RefreshNetwork pushes the new one out.
func (h *Hub) SetEndpoint(endpoint string) {
	if endpoint == "" || h.closed.Load() {
		return
	}
	h.mu.Lock()
	h.endpoint = endpoint
	h.mu.Unlock()
}

// RefreshNetwork rebuilds what a local network change invalidated: the UDP
// multicast membership and sender, and the presence announcement that tells
// peers where we live now. Known peers get a unicast presence on their last
// known endpoint (their answer carries their own fresh view back); a multicast
// presence reaches peers that are only listening on the LAN. Without this a
// seat whose machine changed IP or adapter kept being announced at the old
// address - and kept listening on the old adapter - so lanchat went silent
// until both processes restarted.
func (h *Hub) RefreshNetwork() {
	// A closed hub must stay quiet: rebuilding the transport or posting
	// presence from it would revive a seat peers already saw leave.
	if h.closed.Load() {
		return
	}
	h.mu.RLock()
	transport := h.udpTransport
	peers := make([]Participant, 0, len(h.peers))
	for _, p := range h.peers {
		if p.Endpoint != "" {
			peers = append(peers, *p)
		}
	}
	h.mu.RUnlock()

	if transport != nil {
		transport.RefreshNetwork()
	}
	for _, p := range peers {
		peer := p
		safego.Go("lanchat.announcePresence", func() { h.sendPresence(peer) })
	}
	if transport == nil {
		return
	}
	payload, err := json.Marshal(h.selfPresence())
	if err != nil {
		return
	}
	env := udpEnvelope{
		Type:     "presence",
		APIKey:   h.APIKey(),
		FromNode: h.NodeID(),
		Payload:  payload,
	}
	if err := transport.SendMulticast(env); err != nil {
		debug.Log("lanchat", "presence multicast announce failed: %v", err)
	}
}

func (h *Hub) postToPeerWithFallback(ctx context.Context, endpoint string, msgType string, payload interface{}) error {

	if err := h.postToPeerTCPDirect(ctx, endpoint, msgType, payload); err == nil {
		return nil
	} else {
		debug.Log("lanchat", "tcp post to %s (%s) failed: %v", endpoint, msgType, err)
	}

	if h.udpTransport == nil {
		return fmt.Errorf("tcp failed and no udp transport")
	}

	host, port, err := parseHostPort(endpoint)
	if err != nil {
		return fmt.Errorf("tcp failed, cannot parse endpoint for udp: %w", err)
	}

	payloadData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	env := udpEnvelope{
		Type:     msgType,
		APIKey:   h.APIKey(),
		FromNode: h.nodeID,
		Payload:  payloadData,
	}

	udpAddr := &net.UDPAddr{IP: net.ParseIP(host), Port: port}
	if err := h.udpTransport.SendUnicast(ctx, udpAddr, env); err == nil {
		debug.Log("lanchat", "delivered via udp unicast to %s", host)
		return nil
	}

	if err := h.udpTransport.SendMulticast(env); err == nil {
		debug.Log("lanchat", "delivered via udp multicast")
		return nil
	}

	return fmt.Errorf("all transports failed for %s", endpoint)
}

func parseHostPort(endpoint string) (string, int, error) {

	u := strings.TrimPrefix(endpoint, "http://")
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimRight(u, "/")
	host, portStr, err := net.SplitHostPort(u)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, err
	}
	return host, port, nil
}

func (h *Hub) postToPeerTCPDirect(ctx context.Context, endpoint string, msgType string, payload interface{}) error {
	var path string
	switch msgType {
	case "message":
		path = "/lanchat/message"
	case "presence":
		path = "/lanchat/presence"
	case "nick":
		path = "/lanchat/nick"
	case "receipt":
		path = "/lanchat/receipt"
	default:
		return fmt.Errorf("unknown message type: %s", msgType)
	}

	url := strings.TrimRight(endpoint, "/") + path
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", h.APIKey())
	resp, err := h.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("POST to %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("peer returned %d for %s", resp.StatusCode, endpoint)
	}
	return nil
}

func (h *Hub) handleReceiveMessageData(msg Message, source string) {

	if msg.FromNodeID == h.nodeID {
		return
	}

	h.mu.Lock()
	dedup := h.hasMessageLocked(msg.ID)
	h.mu.Unlock()
	if dedup {
		return
	}
	h.HandleIncomingMessage(msg)
}

func (h *Hub) handleReceiveReceiptData(r Receipt) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.storeReceiptLocked(r)
	if h.onReceipt != nil {
		rc := r
		safego.Go("lanchat.onReceipt", func() { h.onReceipt(rc) })
	}
}

func (h *Hub) handleNickChangeData(nc NickChange) {
	h.mu.Lock()
	peer, ok := h.peers[nc.NodeID]
	if !ok {
		h.mu.Unlock()
		return
	}
	oldNick := peer.HumanNick
	if nc.HumanNick != "" {
		peer.HumanNick = nc.HumanNick
	}
	if nc.AgentNick != "" {
		peer.AgentNick = nc.AgentNick
	}
	if nc.Role != "" {
		peer.Role = nc.Role
	}
	if nc.Team != "" {
		peer.Team = nc.Team
	}
	callback := h.onNickChange
	h.mu.Unlock()
	if callback != nil {
		nodeID := nc.NodeID
		newNick := nc.HumanNick
		safego.Go("lanchat.onNickChange", func() { callback(nodeID, oldNick, newNick) })
	}
}

func (h *Hub) storeReceiptLocked(r Receipt) {
	if h.nackFinal[r.MessageID][r.FromNodeID] {
		return // a NACK settled this DM for this recipient: its failed record is final
	}
	if h.receipts == nil {
		h.receipts = make(map[string]Receipt)
	}
	if _, exists := h.receipts[r.MessageID]; !exists {
		h.receiptOrder = append(h.receiptOrder, r.MessageID)
	}
	// The single record is keyed by message id alone, so the no-regress
	// rule applies only to the same recipient: a receipt about another seat
	// (#5727 multi-recipient sends) still replaces it, last-write-wins.
	if prev, exists := h.receipts[r.MessageID]; exists && prev.FromNodeID == r.FromNodeID && !receiptAdvances(prev.Status, r.Status) {
		return
	}
	h.receipts[r.MessageID] = r
	if len(h.receiptOrder) > receiptCap {
		evict := h.receiptOrder[0]
		h.receiptOrder = h.receiptOrder[1:]
		delete(h.receipts, evict)
	}
	// #5727: index the receipt per recipient as well. Inbound receipts
	// carry the acking seat in FromNodeID, so a multi-recipient send keeps
	// one entry per recipient instead of the last-write-wins single
	// receipt above (which GetReceipt preserves for compatibility).
	if r.MessageID != "" && r.FromNodeID != "" {
		h.storeDeliveryReceiptLocked(r.MessageID, r.FromNodeID, r)
	}
}

// receiptStatusRank orders the statuses a receipt moves through. The
// sender-local dispositions (#5727) rank below any recipient ACK; the ACK
// path then goes delivered -> pending -> approved -> processing ->
// completed, with rejected as the other terminal state.
func receiptStatusRank(status string) int {
	switch status {
	case StatusSent, StatusQueued, StatusSkipped:
		return 1
	case StatusFailed:
		return 2
	case StatusDelivered:
		return 3
	case StatusPending:
		return 4
	case StatusApproved:
		return 5
	case StatusProcessing:
		return 6
	case StatusCompleted, StatusRejected:
		return 7
	}
	return 0
}

// receiptAdvances reports whether a new status may replace the stored one: a
// record never regresses to a lower rank. The loopback and inbound paths
// write delivered / approved / processing / completed from separate
// goroutines, so without this the final state was whichever write landed
// last (a CI run of TestSendAsAgentIdentityLoopsBackToASeat saw "delivered"
// outlive them all). Equal ranks and unknown statuses keep last-write-wins.
func receiptAdvances(stored, next string) bool {
	if stored == "" || stored == next {
		return true
	}
	return receiptStatusRank(next) >= receiptStatusRank(stored)
}

// storeDeliveryReceiptLocked files one per-recipient receipt under
// (messageID, recipientNodeID), creating and capping the message-id order.
func (h *Hub) storeDeliveryReceiptLocked(messageID, recipientNodeID string, r Receipt) {
	if h.nackFinal[messageID][recipientNodeID] {
		return // a NACK settled this DM for this recipient: its failed record is final
	}
	if !receiptAdvances(h.deliveryReceipts[messageID][recipientNodeID].Status, r.Status) {
		return
	}
	h.putDeliveryReceiptLocked(messageID, recipientNodeID, r)
}

// putDeliveryReceiptLocked files one per-recipient receipt without the
// no-regress rule: the record a NACK writes for the DM it settles
// (noteNACKLocked), which replaces whatever ACK the DM collected.
func (h *Hub) putDeliveryReceiptLocked(messageID, recipientNodeID string, r Receipt) {
	if h.deliveryReceipts == nil {
		h.deliveryReceipts = make(map[string]map[string]Receipt)
	}
	if h.deliveryReceipts[messageID] == nil {
		h.deliveryReceipts[messageID] = make(map[string]Receipt)
		h.deliveryOrder = append(h.deliveryOrder, messageID)
	}
	h.deliveryReceipts[messageID][recipientNodeID] = r
	if len(h.deliveryOrder) > receiptCap {
		evict := h.deliveryOrder[0]
		h.deliveryOrder = h.deliveryOrder[1:]
		delete(h.deliveryReceipts, evict)
		delete(h.nackFinal, evict)
	}
}

// recordSendDispositions writes the sender-local view of a send for each
// targeted recipient (#5727). The disposition is a Receipt shaped like an
// inbound one - FromNodeID names the seat the entry is about - but it never
// leaves this process. A later real ACK for the same (messageID, recipient)
// overwrites it.
func (h *Hub) recordSendDispositions(msg Message, recipients []Participant, status, reason string) {
	now := time.Now().UnixMilli()
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range recipients {
		r := Receipt{
			MessageID:  msg.ID,
			Status:     status,
			FromNodeID: p.NodeID,
			FromNick:   p.HumanNick,
			ToNodeID:   msg.FromNodeID,
			ToRole:     msg.FromRole,
			Timestamp:  now,
			Reason:     reason,
		}
		h.storeDeliveryReceiptLocked(msg.ID, p.NodeID, r)
	}
}

func (h *Hub) markSeenLocked(msgID string) {
	if h.seenMsgIDs == nil {
		h.seenMsgIDs = make(map[string]bool)
	}
	if h.seenMsgIDs[msgID] {
		return
	}
	h.seenMsgIDs[msgID] = true
	h.seenMsgOrder = append(h.seenMsgOrder, msgID)
	if len(h.seenMsgOrder) > seenMsgCap {
		evict := h.seenMsgOrder[0]
		h.seenMsgOrder = h.seenMsgOrder[1:]
		delete(h.seenMsgIDs, evict)
	}
}

func (h *Hub) recordAgentMsgLocked(msg Message) {
	if h.recentAgentMsgs == nil {
		h.recentAgentMsgs = make(map[string]Message)
	}
	if _, exists := h.recentAgentMsgs[msg.ID]; exists {
		return
	}
	h.recentAgentMsgs[msg.ID] = msg
	h.recentAgentMsgOrder = append(h.recentAgentMsgOrder, msg.ID)
	if len(h.recentAgentMsgOrder) > recentAgentMsgCap {
		evict := h.recentAgentMsgOrder[0]
		h.recentAgentMsgOrder = h.recentAgentMsgOrder[1:]
		delete(h.recentAgentMsgs, evict)
	}
}

type evictedPending struct {
	msg    Message
	reason string
}

// expirePendingApprovalsLocked drops requests older than pendingApprovalTTL
// and returns them for the rejection receipts. It does not touch the capacity
// cap, so a full queue stays full until the next inbound message makes room.
func (h *Hub) expirePendingApprovalsLocked() []evictedPending {
	now := time.Now()
	kept := h.pendingApproval[:0]
	var removed []evictedPending
	for _, p := range h.pendingApproval {
		if now.Sub(p.Received) > pendingApprovalTTL {
			debug.Log("lanchat", "pending approval %s from %s expired after %s", p.Message.ID, p.Message.FromNick, pendingApprovalTTL)
			removed = append(removed, evictedPending{
				msg:    p.Message,
				reason: fmt.Sprintf("pending approval expired after %s", pendingApprovalTTL),
			})
			continue
		}
		kept = append(kept, p)
	}
	h.pendingApproval = kept
	return removed
}

// prunePendingApprovalsLocked expires old requests and then makes room for
// the next one by dropping the oldest while the queue is at capacity.
func (h *Hub) prunePendingApprovalsLocked() []evictedPending {
	removed := h.expirePendingApprovalsLocked()
	for len(h.pendingApproval) >= maxPendingApprovals {
		oldest := h.pendingApproval[0]
		h.pendingApproval = h.pendingApproval[1:]
		debug.Log("lanchat", "pending approval queue full (cap %d), dropping oldest %s from %s", maxPendingApprovals, oldest.Message.ID, oldest.Message.FromNick)
		removed = append(removed, evictedPending{
			msg:    oldest.Message,
			reason: fmt.Sprintf("pending approval queue full (cap %d), oldest dropped", maxPendingApprovals),
		})
	}
	return removed
}

func (h *Hub) hasMessageLocked(msgID string) bool {
	for _, m := range h.messages {
		if m.ID == msgID {
			return true
		}
	}
	return false
}

func (h *Hub) Close() {
	h.closeOnce.Do(func() {
		h.closed.Store(true)
		// Let in-flight pin saves finish before callers remove the store dir.
		waitHubPersist(&h.persistWG, hubPersistWait)

		h.mu.Lock()
		pending := append([]PendingAgentMsg(nil), h.pendingApproval...)
		h.pendingApproval = nil
		h.mu.Unlock()
		for _, p := range pending {
			pm := p
			safego.Go("lanchat.sendReceipt", func() { h.sendReceipt(pm.Message, StatusRejected, "node shutting down") })
		}

		h.mu.Lock()
		if h.probeCancel != nil {
			h.probeCancel()
			h.probeCancel = nil
		}
		h.mu.Unlock()

		h.mu.RLock()
		transport := h.udpTransport
		h.mu.RUnlock()

		if transport == nil {
			return
		}

		self := h.SelfParticipant()
		if payload, err := json.Marshal(self); err == nil {
			env := h.leaveEnvelope(payload)
			_ = transport.SendMulticast(env)
			debug.Log("lanchat", "broadcast leave to all peers")
		}

		transport.Stop()
	})
}

// leaveEnvelope builds the goodbye frame peers receive on Close. It must
// carry the same api_key / from_node every other frame carries: the
// receiving transport drops any envelope whose api_key does not match
// before the hub ever sees it, so an unauthenticated leave is silently
// discarded and the departing seat lingers as a ghost until it ages out.
func (h *Hub) leaveEnvelope(payload json.RawMessage) udpEnvelope {
	return udpEnvelope{
		Type:     "leave",
		APIKey:   h.APIKey(),
		FromNode: h.NodeID(),
		Payload:  payload,
	}
}
