package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/safego"
)

type LanChatTool struct {
	Hub         *lanchat.Hub
	rateLimiter *agentRateLimiter
	dmCooldown  time.Duration
	// #5558: sender-local opt-in retry queue + per-sender budget.
	dmQueue       *dmRetryQueue
	dmQueueCancel context.CancelFunc
	// identity is the LAN identity this tool's agent sends as: "" is the
	// process identity (the home agent's), a Room seat's own name otherwise,
	// so the peers it writes to see the agent they addressed (WithIdentity).
	identity string
}

func NewLanChatTool(hub *lanchat.Hub, cfg config.LanChatConfig) LanChatTool {
	t := LanChatTool{
		Hub:         hub,
		rateLimiter: newAgentRateLimiter(),
		dmCooldown:  cfg.EffectiveDMCooldown(),
	}
	if dmQueueEnabled() {
		t.dmQueue = newDMRetryQueue()
		ctx, cancel := context.WithCancel(context.Background())
		t.dmQueueCancel = cancel
		safego.Go("lanchat.dmQueueFlushLoop", func() { t.dmQueueFlushLoop(ctx) })
	}

	if hub != nil {
		hub.SetOnInboundDM(func(fromNodeID string) {
			t.OnInboundDM(fromNodeID)
		})
	}
	return t
}

// WithIdentity returns the tool sending as a named agent of this process (a
// Room seat's LAN identity): its direct messages carry that nick as FromNick,
// the node, the role and the signature stay the process's.
func (t LanChatTool) WithIdentity(name string) LanChatTool {
	t.identity = strings.TrimSpace(name)
	return t
}

type agentRateLimiter struct {
	mu         sync.Mutex
	dmLastSent map[string]time.Time
	// #5558 Residual 2: per-sender rolling budget across all recipients.
	senderBudget *senderDMBudget
}

// defaultAgentDMCooldown backs the per-pair gate when the tool was built with
// a zero cooldown. config.DefaultLanChatDMCooldown is the single source of the
// default, so the config layer and the gate cannot drift apart.
const defaultAgentDMCooldown = config.DefaultLanChatDMCooldown

func newAgentRateLimiter() *agentRateLimiter {
	return &agentRateLimiter{
		dmLastSent:   make(map[string]time.Time),
		senderBudget: newSenderDMBudget(),
	}
}

// checkDMBlock is the #5558 dual-dimension gate: per-pair cooldown first,
// then the per-sender rolling budget. Each dimension names itself and its own
// countdown in the returned message.
func (r *agentRateLimiter) checkDMBlock(sender, recipient string, cooldown time.Duration) dmBlock {
	if cooldown <= 0 {
		cooldown = defaultAgentDMCooldown
	}
	r.mu.Lock()
	key := sender + "\u2192" + recipient
	last, ok := r.dmLastSent[key]
	r.mu.Unlock()
	if ok {
		elapsed := time.Since(last)
		if elapsed < cooldown {
			return dmBlock{dimension: "pair", remaining: cooldown - elapsed}
		}
	}
	if r.senderBudget != nil {
		if wait := r.senderBudget.check(sender); wait > 0 {
			return dmBlock{dimension: "sender-budget", remaining: wait}
		}
	}
	return dmBlock{dimension: "", remaining: 0}
}

func (r *agentRateLimiter) recordDM(sender, recipient string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := sender + "\u2192" + recipient
	r.dmLastSent[key] = time.Now()
	if r.senderBudget != nil {
		r.senderBudget.record(sender)
	}
}

func (r *agentRateLimiter) resetDMForPeer(selfID, peerID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := selfID + "\u2192" + peerID
	delete(r.dmLastSent, key)
}

// #5117: a resolved-but-offline recipient (stale node_id after a seat
// restarts) turns every send into a ~10s unicast timeout that callers
// retry 2-3 times as a network transient before discovering the truth
// via action=list. Warn up front in the send result so the caller can
// refresh addressing immediately instead of burning retries.
func (t *LanChatTool) staleRecipientHint(recipientNodeIDs []string) string {
	if t.Hub == nil {
		return ""
	}
	recipientSet := make(map[string]bool, len(recipientNodeIDs))
	for _, id := range recipientNodeIDs {
		recipientSet[id] = true
	}
	var stale []string
	for _, p := range t.Hub.Participants() {
		if !recipientSet[p.NodeID] || p.Online {
			continue
		}
		name := p.AgentNick
		if name == "" {
			name = p.HumanNick
		}
		if name == "" {
			name = p.NodeID
		}
		age := ""
		if p.LastSeen > 0 {
			age = fmt.Sprintf(", last seen %s ago", time.Since(time.Unix(p.LastSeen, 0)).Round(time.Second))
		}
		stale = append(stale, fmt.Sprintf("%s (%s%s)", name, p.NodeID, age))
	}
	if len(stale) == 0 {
		return ""
	}
	return fmt.Sprintf(
		"\nWarning: %d recipient(s) are currently OFFLINE in the hub: %s. "+
			"node_ids from earlier sessions are invalid after restart - "+
			"call action='list' and re-address with a current node_id instead of retrying this send.",
		len(stale), strings.Join(stale, ", "))
}

// staleRecipientIDs returns the subset of recipientNodeIDs that are stale
// per the hub freshness gate (#5117): registered but LastSeen older than
// ageOffline. These ids resolve at the tool layer but cannot be delivered
// to, so the send loop must skip them instead of burning the unicast ACK
// timeout.
func (t *LanChatTool) staleRecipientIDs(recipientNodeIDs []string) []string {
	if t.Hub == nil {
		return nil
	}
	var stale []string
	for _, id := range recipientNodeIDs {
		if _, staleHit := t.Hub.StaleRecipient(id); staleHit {
			stale = append(stale, id)
		}
	}
	return stale
}

// staleRecipientLines renders one fail-fast line per stale id: display
// name, node_id, and last-seen age, plus the action='list' refresh hint the
// issue text prescribes.
func (t *LanChatTool) staleRecipientLines(staleIDs []string) []string {
	if len(staleIDs) == 0 {
		return nil
	}
	lines := make([]string, 0, len(staleIDs))
	for _, id := range staleIDs {
		age, _ := t.Hub.StaleRecipient(id)
		lines = append(lines, fmt.Sprintf("%s (%s): stale/offline node - last seen %s ago; call action='list' and refresh node_id",
			t.displayName(id), id, age.Round(time.Second)))
	}
	return lines
}

func (t *LanChatTool) sharedWorkspaceHint(recipientNodeIDs []string) string {
	if t.Hub == nil {
		return ""
	}
	selfWS := t.Hub.SelfParticipant().Workspace
	if selfWS == "" {
		return ""
	}

	participants := t.Hub.Participants()
	recipientSet := make(map[string]bool, len(recipientNodeIDs))
	for _, id := range recipientNodeIDs {
		recipientSet[id] = true
	}

	var sameWSNames []string
	for _, p := range participants {
		if !recipientSet[p.NodeID] {
			continue
		}
		if p.Workspace == selfWS {
			name := p.AgentNick
			if name == "" {
				name = p.HumanNick
			}
			if name == "" {
				name = p.NodeID
			}
			sameWSNames = append(sameWSNames, name)
		}
	}

	if len(sameWSNames) == 0 {
		return ""
	}

	sort.Strings(sameWSNames)
	return fmt.Sprintf(
		"\n⚠ Shared workspace: %s work in %s too. When instructing them: "+
			"(1) no git stash/checkout/reset (clobbers others' changes), "+
			"(2) only stage your own files, "+
			"(3) don't fix other agents' code - DM the owner, "+
			"(4) use worktree for isolated changes.",
		strings.Join(sameWSNames, ", "), selfWS)
}

func (t *LanChatTool) OnInboundDM(fromNodeID string) {
	if t.rateLimiter == nil || t.Hub == nil {
		return
	}
	selfID := t.Hub.NodeID()
	t.rateLimiter.resetDMForPeer(selfID, fromNodeID)
}

func (t *LanChatTool) displayName(nodeID string) string {
	if t.Hub == nil {
		return nodeID
	}
	for _, p := range t.Hub.Participants() {
		if p.NodeID == nodeID {
			if p.AgentNick != "" {
				return p.AgentNick
			}
			if p.HumanNick != "" {
				return p.HumanNick
			}
			break // one note per ambiguous line
		}
	}

	if len(nodeID) > 16 {
		return string([]rune(nodeID)[:16]) + "..."
	}
	return nodeID
}

func formatCooldown(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	mins := int(d.Minutes())
	secs := int(d.Seconds()) - mins*60
	if secs == 0 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dm %ds", mins, secs)
}

func (t LanChatTool) Name() string { return "lanchat" }

func (t LanChatTool) Description() string {
	return "Send and receive messages on the LAN Chat network connecting ggcode instances on the local network. " +
		"PRIMARY tool for real-time collaboration with other users and agents on the LAN. " +
		"Do NOT use send_message (for swarm teammates) or a2a_remote (for headless code-edit delegation).\n\n" +
		"ANTINOISE RULES:\n" +
		"- Prefer targeted DMs (action='send') over broadcasts. Only broadcast when the user explicitly asks.\n" +
		"- Do NOT send acknowledgments (\"got it\", \"thanks\"). Do the work silently.\n" +
		"- Check action='list' for agent=idle|busy before messaging. Don't message busy agents unless urgent. A peer running a Room shows its agents as agents=name:role,... on its list line; address one of them by its agent NAME (to='creator_dev_agent'), or by the LAN nick it set (agents=creator_dev_agent:main (alice_developer_agent @infra) - to='alice_developer_agent'), or by the process nick with to_agent - either reaches that agent; its answer comes back as a DM from the agent itself. A seat that ran set_identity (its own nick/role/team, like a standalone instance) is in that team for send_team from every process; broadcast stays refused for Room agents. Agents of your own process (same Room) are addressed the same way; the message enters the Room as a post to that agent.\n" +
		"- One message per task. No follow-up pings - check action='list' or wait.\n\n" +
		"Actions: list, send (DM), broadcast (your team), broadcast_all (everyone), send_team, history, receipt (query per-recipient delivery), pending, approve, reject, set_identity. " +
		"Nick format: <name>_<role>. Prefer addressing DMs by nick (survives peer restarts); use node_id only to break ties between identical nicks."
}

func (t LanChatTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {
				"type": "string",
				"enum": ["list", "send", "broadcast", "broadcast_all", "send_team", "history", "receipt", "pending", "approve", "reject", "set_identity"],
				"description": "list=discover participants; send=DM one or more participants (requires 'to', supports comma-separated); broadcast=send to YOUR team members (team-scoped default); broadcast_all=send to ALL participants on the LAN; send_team=send to a specific team (requires 'team'); history=recent messages; receipt=query per-recipient delivery receipts for a sent message (message_id optional - omit to list recent send ids); pending=list @agent approvals; approve/reject a pending message (requires 'message_id'); set_identity=change your own nick, role, and/or team (requires at least one of 'nick', 'role', 'team'). Choose by scope: DM=send, your team=broadcast, specific team=send_team, everyone=broadcast_all."
			},
			"message": {
				"type": "string",
				"description": "Message text to send (required for 'send', 'broadcast', 'broadcast_all', 'send_team')."
			},
			"to": {
				"type": "string",
				"description": "Recipient for 'send' action (DM). Prefer the recipient's nick (e.g. 'alice_dev') - nicks are stable across peer restarts and are re-resolved at send time. An AGENT name from a peer's roster (agents=... on its list line, e.g. 'creator_dev_agent') addresses that agent directly, on this process too. A node_id works as well but rotates every time the peer process restarts. Multiple recipients: comma-separated. Using to='*' is equivalent to action='broadcast_all'. Find current participants via action='list'."
			},
			"nick": {
				"type": "string",
				"description": "New nickname for set_identity (e.g. 'alice', 'bob'; no '_'). Combined with role to form the composite nick 'nick_role' - the same for a Room seat, whose messages then carry nick_role as their from nick and whose roster entry shows it. Optional - only provided fields are changed."
			},
			"role": {
				"type": "string",
				"description": "New role for set_identity (e.g. 'developer', 'frontend', 'devops'). Optional."
			},
			"team": {
				"type": "string",
				"description": "Team name. Required for 'send_team': the message reaches every member - standalone instances in the team, and the seats (of any Room, this process's included) that set this team. Also used as an optional filter for 'list' to show only members of a specific team. For 'set_identity', changes your team membership. Ignored by send/broadcast/broadcast_all."
			},
			"to_role": {
				"type": "string",
				"enum": ["human", "agent"],
				"description": "Direct messages only. 'agent' = deliver to recipient's agent (triggers their approval + agent loop). 'human' = show in recipient's chat panel for the human to read. Default follows as_agent: 'agent' when as_agent=true, 'human' when as_agent=false."
			},
			"to_agent": {
				"type": "string",
				"description": "Direct messages only, with to_role='agent': which of the recipient process's agents the message is for (its Room roster, the agents= field on its line in action='list'). Rides as to_agent, so that process's Room routes the message to that agent instead of guessing from the text."
			},
			"as_agent": {
				"type": "boolean",
				"description": "Sender identity. true = send as agent (fromRole=agent). false = send as the local human user. Default: true."
			},
			"message_id": {
				"type": "string",
				"description": "ID of the pending message to approve or reject, or of a sent message to query per-recipient delivery receipts for (action='receipt'; omit to list recent send ids). Send results include the message_id per recipient."
			},
			"reason": {
				"type": "string",
				"description": "Optional rejection reason."
			},
			"limit": {
				"type": "integer",
				"description": "Max messages for 'history'. Default: 20."
			},
			"description": {
				"type": "string",
				"description": "REQUIRED. Brief activity label shown in the UI."
			}
		},
		"required": ["action", "description"]
	}`)
}

func (t LanChatTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Hub == nil {
		return Result{IsError: true, Content: "lanchat: hub not available (LAN discovery may be disabled)"}, nil
	}

	var args struct {
		Action    string          `json:"action"`
		Message   string          `json:"message"`
		Team      string          `json:"team"`
		Nick      string          `json:"nick"`
		Role      string          `json:"role"`
		AsAgent   *bool           `json:"as_agent"`
		ToRole    string          `json:"to_role"`
		ToAgent   string          `json:"to_agent"`
		MessageID string          `json:"message_id"`
		Reason    string          `json:"reason"`
		Limit     int             `json:"limit"`
		RawTo     json.RawMessage `json:"to"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	asAgent := true
	if args.AsAgent != nil {
		asAgent = *args.AsAgent
	}

	toNodeIDs := parseNodeIDs(args.RawTo)

	switch args.Action {
	case "list":
		return t.doList(args.Team), nil
	case "send":
		return t.doSendTo(ctx, args.Message, toNodeIDs, sendOpts{asAgent: asAgent, toRole: args.ToRole, toAgent: args.ToAgent})
	case "broadcast":
		return t.doBroadcastTeam(ctx, args.Message, asAgent)
	case "broadcast_all":
		return t.doBroadcastAll(ctx, args.Message, asAgent)
	case "send_team":
		return t.doSendTeam(ctx, args.Message, args.Team, asAgent)
	case "history":
		return t.doHistory(args.Limit), nil
	case "receipt":
		return t.doReceipt(args.MessageID), nil
	case "pending":
		return t.doPending(), nil
	case "approve":
		return t.doApprove(ctx, args.MessageID)
	case "set_identity":
		return t.doSetIdentity(args.Nick, args.Role, args.Team)
	case "reject":
		return t.doReject(args.MessageID, args.Reason)
	default:
		return Result{IsError: true, Content: fmt.Sprintf("unknown action: %s (valid: list, send, broadcast, broadcast_all, send_team, history, receipt, pending, approve, reject, set_identity)", args.Action)}, nil
	}
}

func parseNodeIDs(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}

	var arr []string
	if err := json.Unmarshal(raw, &arr); err == nil {
		return dedupStrings(arr)
	}

	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil
	}
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	return dedupStrings(parts)
}

func dedupStrings(in []string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func joinNodeIDs(set map[string]bool) string {
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return strings.Join(ids, ", ")
}

// rebindStaleIDs rewrites stale resolved ids to the node_id currently
// holding the same nick (#5200: node_ids rotate on every peer restart, so a
// sender holding the previous id must re-resolve instead of bouncing). A
// rebind applies only when the nick has exactly one fresh holder that is
// not the sender (Hub.LookupPeerIDByNick enforces uniqueness under one
// lock); anything else keeps the stale id in the output so the #5117
// fail-fast refusal reports it with the re-list hint. A second copy of a
// fresh target collapses onto the target instead of duplicating it.
// Lookup order: live map nick (covers the pre-sweep window where the stale
// entry still coexists with the fresh registration) then the archive ring
// (covers post-sweep: the stale entry was archived + deleted after 10m,
// the archived nick still identifies the restarted peer).
func (t LanChatTool) rebindStaleIDs(resolved []string) ([]string, []staleRebind) {
	var out []string
	var rebinds []staleRebind
	seenOut := make(map[string]bool, len(resolved))
	for _, id := range resolved {
		if _, stale := t.Hub.StaleRecipient(id); !stale {
			if !seenOut[id] {
				out = append(out, id)
				seenOut[id] = true
			}
			continue
		}
		target, ok := "", false
		nick := t.nickOf(id)
		if nick != "" {
			target, ok = t.Hub.LookupPeerIDByNick(nick)
		}
		if !ok {
			// #4782 Gap A chain: entry already swept (archived + deleted
			// after peerDeleteAfter), or its live nick holder set was itself
			// ambiguous - the archive still remembers which nick the stale id
			// carried, so a DM addressed to the dead id can follow the peer
			// into its new process.
			if ap := t.Hub.LookupArchiveByNodeID(id); ap != nil {
				archNick := ap.AgentNick
				if archNick == "" {
					archNick = ap.HumanNick
				}
				if archNick != "" {
					target, ok = t.Hub.LookupPeerIDByNick(archNick)
					if ok {
						nick = archNick
					}
				}
			}
		}
		if ok && target != t.Hub.NodeID() {
			rebinds = append(rebinds, staleRebind{oldID: id, nick: nick, newID: target})
			if !seenOut[target] {
				out = append(out, target)
				seenOut[target] = true
			}
			continue
		}
		if !seenOut[id] {
			out = append(out, id)
			seenOut[id] = true
		}
	}
	return out, rebinds
}

// nickNearMatches lists fresh participants whose nick is one edit away from
// target (case-insensitive). Used when addressing fails: a one-char slip
// (techwriter22 vs techwriter222) is exactly the mis-send shape #5200
// reports, so the sender must see the valid neighbors before guessing.
func (t LanChatTool) nickNearMatches(target string) []string {
	if t.Hub == nil {
		return nil
	}
	lower := strings.ToLower(strings.TrimSpace(target))
	if lower == "" {
		return nil
	}
	seen := make(map[string]bool)
	var near []string
	for _, p := range t.Hub.Participants() {
		if _, stale := t.Hub.StaleRecipient(p.NodeID); stale {
			continue
		}
		for _, nick := range []string{p.AgentNick, p.HumanNick} {
			if nick == "" || seen[nick] {
				continue
			}
			seen[nick] = true
			if levenshtein(lower, strings.ToLower(nick)) == 1 {
				near = append(near, nick)
			}
		}
	}
	sort.Strings(near)
	return near
}

// nickOneEditAway reports whether any OTHER fresh participant's nick is
// exactly one edit from the nick that resolved to nodeID. True means the
// addressing sits one keystroke from a different, live recipient - the
// fail-dangerous mis-DM shape from the S-73 report. Distance-1 only:
// broader fuzzy matching would fire on ordinary nick families.
func (t LanChatTool) nickOneEditAway(nodeID string) (string, bool) {
	if t.Hub == nil {
		return "", false
	}
	var mine []string
	for _, p := range t.Hub.Participants() {
		if p.NodeID != nodeID {
			continue
		}
		for _, nick := range []string{p.AgentNick, p.HumanNick} {
			if nick != "" {
				mine = append(mine, strings.ToLower(nick))
			}
		}
		break
	}
	if len(mine) == 0 {
		return "", false
	}
	for _, p := range t.Hub.Participants() {
		if p.NodeID == nodeID || p.NodeID == t.Hub.NodeID() {
			continue
		}
		if _, stale := t.Hub.StaleRecipient(p.NodeID); stale {
			continue
		}
		for _, nick := range []string{p.AgentNick, p.HumanNick} {
			if nick == "" {
				continue
			}
			nickLower := strings.ToLower(nick)
			for _, m := range mine {
				if levenshtein(m, nickLower) == 1 {
					return nick, true
				}
			}
		}
	}
	return "", false
}

func (t LanChatTool) nickOf(nodeID string) string {
	if t.Hub == nil {
		return ""
	}
	for _, p := range t.Hub.Participants() {
		if p.NodeID == nodeID {
			if p.AgentNick != "" {
				return p.AgentNick
			}
			return p.HumanNick
		}
	}
	return ""
}

type staleRebind struct {
	oldID string
	nick  string
	newID string
}

// freshHoldersFrom filters a nick's holder id set down to fresh entries,
// dropping stale pre-restart twins still awaiting the sweep (#5200).
func (t LanChatTool) freshHoldersFrom(idSet map[string]bool) map[string]bool {
	fresh := make(map[string]bool, len(idSet))
	for id := range idSet {
		if _, stale := t.Hub.StaleRecipient(id); !stale {
			fresh[id] = true
		}
	}
	return fresh
}

// bestHolder picks the best delivery candidate among same-nick holders:
// online first, then newest last_seen (#5622). Empty string when no
// candidate is currently known.
func (t LanChatTool) bestHolder(idSet map[string]bool) string {
	best := ""
	bestOnline := false
	bestSeen := int64(0)
	for _, p := range t.Hub.Participants() {
		if !idSet[p.NodeID] {
			continue
		}
		if best == "" || (p.Online && !bestOnline) || (p.Online == bestOnline && p.LastSeen > bestSeen) {
			best = p.NodeID
			bestOnline = p.Online
			bestSeen = p.LastSeen
		}
	}
	return best
}

func (t LanChatTool) resolveRecipientsFull(ids []string) ([]string, []string, []string) {
	participants := t.Hub.Participants()

	byNodeID := make(map[string]string)

	byNick := make(map[string]map[string]bool)
	byPrefix := make([]struct{ nick, id string }, 0)

	byTeamRole := make(map[string]map[string]bool)

	for _, p := range participants {
		if p.NodeID == t.Hub.NodeID() {
			continue
		}
		byNodeID[strings.ToLower(p.NodeID)] = p.NodeID
		for _, nick := range []string{p.HumanNick, p.AgentNick} {
			if nick == "" {
				continue
			}
			lower := strings.ToLower(nick)
			if byNick[lower] == nil {
				byNick[lower] = make(map[string]bool)
			}
			byNick[lower][p.NodeID] = true
			byPrefix = append(byPrefix, struct{ nick, id string }{lower, p.NodeID})
		}
		if p.Team != "" && p.Role != "" {
			key := p.Team + "|" + p.Role

			if byTeamRole[key] == nil {
				byTeamRole[key] = make(map[string]bool)
			}
			byTeamRole[key][p.NodeID] = true
		}
	}

	var unresolved []string
	var resolved []string
	var ambiguous []string
	seen := make(map[string]bool)
	for _, raw := range ids {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		lower := strings.ToLower(raw)

		if id, ok := byNodeID[lower]; ok {
			if !seen[id] {
				resolved = append(resolved, id)
				seen[id] = true
			}
			continue
		}

		if idSet, ok := byNick[lower]; ok {
			// #5200: a nick's holders can include a stale pre-restart entry
			// alongside the restarted peer's fresh registration. Only fresh
			// holders count; the stale twin must not make nick addressing
			// ambiguous.
			freshSet := t.freshHoldersFrom(idSet)
			// #5622: a nick is the network-unique seat identity - same-nick
			// fresh holders are restart twins / fleet seats of ONE identity,
			// never different people. Resolve best-effort (online first, then
			// newest last_seen) and let delivery failure, not resolution,
			// decide the outcome. Never bounce a nick DM at resolve time.
			if len(freshSet) > 0 {
				best := t.bestHolder(freshSet)
				if best != "" && !seen[best] {
					resolved = append(resolved, best)
					seen[best] = true
				}
				continue
			}
		}
		var prefixHits []string
		scanDedup := map[string]bool{}
		for _, entry := range byPrefix {
			if strings.HasPrefix(entry.nick, lower) && !scanDedup[entry.id] {
				// #5200: stale pre-restart registrations must not count as
				// prefix hits either (their nicks duplicate the fresh entry).
				if _, staleHit := t.Hub.StaleRecipient(entry.id); staleHit {
					continue
				}
				scanDedup[entry.id] = true
				prefixHits = append(prefixHits, entry.id)
			}
		}
		if len(prefixHits) == 1 {
			if !seen[prefixHits[0]] {
				resolved = append(resolved, prefixHits[0])
				seen[prefixHits[0]] = true
			}
			continue
		}
		if len(prefixHits) > 1 {
			ambiguous = append(ambiguous, fmt.Sprintf("%q is a prefix of %d nicknames: %s - use a longer prefix or a node_id",
				raw, len(prefixHits), strings.Join(prefixHits, ", ")))
			continue
		}

		unresolved = append(unresolved, raw)
	}

	var stillUnresolved []string
	for _, raw := range unresolved {

		ap := t.Hub.LookupArchiveByNodeID(raw)
		if ap == nil {

			ap = t.Hub.LookupArchiveByNick(raw)
		}

		// #5200/#4782 Gap A: a stale/archived node_id resolves to the current
		// fresh holder of the same nick (old id -> nick -> latest id), so a DM
		// addressed to a pre-restart id follows the peer into its new process
		// instead of bouncing.
		if ap != nil && strings.EqualFold(ap.NodeID, strings.TrimSpace(raw)) {
			archNick := ap.AgentNick
			if archNick == "" {
				archNick = ap.HumanNick
			}
			if archNick != "" {
				if id, ok := t.Hub.LookupPeerIDByNick(archNick); ok && id != t.Hub.NodeID() && !seen[id] {
					resolved = append(resolved, id)
					seen[id] = true
					continue
				}
			}
		}

		if ap != nil && ap.Team != "" && ap.Role != "" {

			key := ap.Team + "|" + ap.Role
			if ids, ok := byTeamRole[key]; ok {
				if len(ids) > 1 {
					ambiguous = append(ambiguous, fmt.Sprintf("archived %q maps to team|role %s shared by %d active peers: %s - address by node_id instead",
						raw, key, len(ids), joinNodeIDs(ids)))
					continue
				}
				for id := range ids {
					if !seen[id] {
						resolved = append(resolved, id)
						seen[id] = true
					}
				}
				continue
			}
		}

		stillUnresolved = append(stillUnresolved, raw)
	}

	return resolved, ambiguous, stillUnresolved
}

// doList renders the roster as compact text: a header line, then two lines per
// participant - identity and live state first, the addressing details
// (node_id, workspace, languages, endpoint) indented below. It replaced the
// raw JSON dump (about 17 lines per participant, 12.9KB on a busy LAN) that
// every surface printed verbatim and every list call paid for in context.
//
// Field contract (tests pin it):
//   - line 1: <name>[(you)] [human=<human_nick>] [team=..] [role=..] [mode=..]
//     online|offline seen=<age> [agent=idle|busy[(<status>)]] [model=..];
//     empty fields are omitted, agent= appears for online peers only, and
//     human= only when the human nick is not derivable from the agent nick
//     (the usual seat publishes <human_nick>_agent);
//   - line 2: node=<node_id> [ws=<workspace>] [project=<name unless it is the
//     workspace basename>] [langs=<a,b>] [ep=<endpoint>];
//   - name is the agent nick, else the human nick, else the node_id - the
//     same values recipient resolution accepts;
//   - offline rows are seats that joined LAN Chat and left: a peer without a
//     nick never joined (an A2A instance the registry reported and nothing
//     answered), so it is not listed while offline - it cannot be addressed
//     by nick and its node_id answers nowhere. An online peer without a nick
//     is reachable and stays listed;
//   - deterministic order: self first, then online before offline, then name
//     and node_id (Hub.Participants returns the peers in map order).
func (t LanChatTool) doList(teamFilter string) Result {
	participants := t.Hub.Participants()
	selfNodeID := t.Hub.NodeID()

	shown := make([]lanchat.Participant, 0, len(participants))
	online := 0
	for _, p := range participants {
		if teamFilter != "" && !strings.EqualFold(p.Team, teamFilter) {
			continue
		}
		if !p.Online && p.HumanNick == "" && p.AgentNick == "" {
			continue
		}
		if p.Online {
			online++
		}
		shown = append(shown, p)
	}

	if len(shown) == 0 {
		if teamFilter != "" {
			return Result{Content: fmt.Sprintf("No participants in team '%s'.\n", teamFilter)}
		}
		return Result{Content: "No LAN Chat participants discovered.\n"}
	}

	sort.SliceStable(shown, func(i, j int) bool {
		a, b := shown[i], shown[j]
		if (a.NodeID == selfNodeID) != (b.NodeID == selfNodeID) {
			return a.NodeID == selfNodeID
		}
		if a.Online != b.Online {
			return a.Online
		}
		if an, bn := rosterName(a), rosterName(b); an != bn {
			return an < bn
		}
		return a.NodeID < b.NodeID
	})

	scope := ""
	if teamFilter != "" {
		scope = fmt.Sprintf(" in team %q", teamFilter)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Participants%s (%d): %d online, %d offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts.\n",
		scope, len(shown), online, len(shown)-online)
	for _, p := range shown {
		b.WriteString(formatRosterLine(p, selfNodeID))
		b.WriteByte('\n')
		b.WriteString(formatRosterDetail(p))
		b.WriteByte('\n')
	}
	return Result{Content: b.String()}
}

// rosterName is the name a roster line leads with: agent nick, else human
// nick, else node_id.
func rosterName(p lanchat.Participant) string {
	if p.AgentNick != "" {
		return p.AgentNick
	}
	if p.HumanNick != "" {
		return p.HumanNick
	}
	return p.NodeID
}

func rosterSeen(p lanchat.Participant) string {
	if p.LastSeen <= 0 {
		return "never"
	}
	return time.Since(time.Unix(p.LastSeen, 0)).Round(time.Second).String() + " ago"
}

// formatRosterLine renders the identity/state line of one participant.
func formatRosterLine(p lanchat.Participant, selfNodeID string) string {
	name := rosterName(p)
	fields := []string{name}
	if p.NodeID == selfNodeID {
		fields[0] += " (you)"
	}
	if p.HumanNick != "" && p.HumanNick != name && p.AgentNick != lanchat.AgentNick(p.HumanNick) {
		fields = append(fields, "human="+p.HumanNick)
	}
	if p.Team != "" {
		fields = append(fields, "team="+p.Team)
	}
	if p.Role != "" {
		fields = append(fields, "role="+p.Role)
	}
	if p.Mode != "" {
		fields = append(fields, "mode="+p.Mode)
	}
	state := "offline"
	if p.Online {
		state = "online"
	}
	fields = append(fields, state, "seen="+rosterSeen(p))
	if p.Online {
		agent := "agent=idle"
		if p.AgentBusy {
			agent = "agent=busy"
			if p.AgentStatus != "" {
				agent += " (" + p.AgentStatus + ")"
			}
		}
		fields = append(fields, agent)
	}
	if p.Model != "" {
		fields = append(fields, "model="+p.Model)
	}
	return "  " + strings.Join(fields, "  ")
}

// formatRosterDetail renders the addressing line of one participant.
func formatRosterDetail(p lanchat.Participant) string {
	fields := []string{"node=" + p.NodeID}
	if p.Workspace != "" {
		fields = append(fields, "ws="+p.Workspace)
	}
	if p.ProjectName != "" && p.ProjectName != filepath.Base(p.Workspace) {
		fields = append(fields, "project="+p.ProjectName)
	}
	if len(p.Languages) > 0 {
		fields = append(fields, "langs="+strings.Join(p.Languages, ","))
	}
	if p.Endpoint != "" {
		fields = append(fields, "ep="+p.Endpoint)
	}
	// The process's Room roster (what its host announces): "name:role" per
	// agent, so a sender knows which agent a to_agent / "@<nick>-<agent>"
	// addresses. Idle/busy lives in agent= above (the seat's single turn); an
	// agent that is not idle - working, and a seat whose sub-agents or
	// teammates run counts as working - says so after its role.
	if len(p.Agents) > 0 {
		agents := make([]string, 0, len(p.Agents))
		for _, a := range p.Agents {
			entry := a.Name
			if a.Role != "" {
				entry += ":" + a.Role
			}
			if a.Status != "" && a.Status != "idle" {
				entry += " [" + a.Status + "]"
			}
			// A seat that ran set_identity shows its LAN nick and team: the
			// same nick_role a standalone agent carries.
			if a.Nick != "" {
				entry += " (" + a.Nick
				if a.Team != "" {
					entry += " @" + a.Team
				}
				entry += ")"
			}
			agents = append(agents, entry)
		}
		fields = append(fields, "agents="+strings.Join(agents, ","))
	}
	return "      " + strings.Join(fields, "  ")
}

// dupNickHoldersNote builds the compact holder note for ambiguous-nick
// failures: each cited nick's fresh holders with node_id and last_seen
// ordering, newest first (#5557).
func (t LanChatTool) dupNickHoldersNote(ambiguous []string) string {
	participants := t.Hub.Participants()
	byNick := make(map[string][]lanchat.Participant)
	for _, p := range participants {
		for _, nick := range []string{p.HumanNick, p.AgentNick} {
			if nick == "" {
				continue
			}
			byNick[strings.ToLower(nick)] = append(byNick[strings.ToLower(nick)], p)
		}
	}
	// Holders can carry the same nick on BOTH nick surfaces (HumanNick +
	// AgentNick): dedupe to node_id identity, keep fresh non-self only.
	var out []string
	for _, line := range ambiguous {
		for nick, parts := range byNick {
			if !strings.Contains(strings.ToLower(line), nick) {
				continue
			}
			seenID := map[string]bool{}
			seenLast := map[string]int64{}
			for _, p := range parts {
				if _, stale := t.Hub.StaleRecipient(p.NodeID); stale || p.NodeID == t.Hub.NodeID() {
					continue
				}
				seenID[p.NodeID] = true
				if p.LastSeen > seenLast[p.NodeID] {
					seenLast[p.NodeID] = p.LastSeen
				}
			}
			if len(seenID) < 2 {
				continue
			}
			ids := make([]string, 0, len(seenID))
			for id := range seenID {
				ids = append(ids, id)
			}
			sort.Slice(ids, func(i, j int) bool { return seenLast[ids[i]] > seenLast[ids[j]] })
			out = append(out, fmt.Sprintf("nick %q fresh holders (newest first): %s", nick, strings.Join(ids, ", ")))
			break
		}
	}
	return strings.Join(out, "\n")
}

// sendOpts is how a direct send identifies itself and its recipient: the
// sender identity (asAgent), the recipient's role (toRole, "" = the default
// that follows asAgent) and, for a recipient process with a Room, the agent
// within it the message is for (toAgent, Message.ToAgent).
type sendOpts struct {
	asAgent bool
	toRole  string
	toAgent string
}

// namedTarget is a "to" entry that named an AGENT rather than a process: a
// Room seat of a peer (its roster, "agents=" on its list line) or of this
// process (a loopback DM, no HTTP). The message rides to that node with
// ToAgent = the agent's name, so the recipient's Room routes it to the seat.
type namedTarget struct {
	target  lanchat.DirectTarget
	agent   string
	display string
}

// resolveNamedRecipients splits "to" entries into agent names (resolved here)
// and the rest (nicks, node_ids, prefixes - resolveRecipientsFull). An agent
// name is unambiguous only when exactly one process announces it and no
// participant carries it as a nick (a standalone instance of that name still
// online is a conflict, not a coin flip); to_agent naming an agent the "to"
// already names is refused rather than silently overridden.
func (t LanChatTool) resolveNamedRecipients(ids []string, toAgent string) (named []namedTarget, rest, ambiguous []string, err string) {
	selfID := t.Hub.NodeID()
	seen := map[string]bool{}
	for _, raw := range ids {
		raw = strings.TrimSpace(raw)
		if raw == "" || raw == "*" {
			rest = append(rest, raw)
			continue
		}
		roster := t.Hub.LookupRosterAgent(raw)
		local, isLocal := t.Hub.LocalRosterAgent(raw)
		if roster.Holders == 0 && !isLocal {
			rest = append(rest, raw)
			continue
		}
		nickHolders := t.Hub.NickHolders(raw)
		switch {
		case roster.Holders > 1:
			ambiguous = append(ambiguous, fmt.Sprintf("%q names an agent announced by %d processes - address the process by nick with to_agent instead", raw, roster.Holders))
			continue
		case (roster.Holders == 1 && isLocal) || len(nickHolders) > 0:
			ambiguous = append(ambiguous, fmt.Sprintf("%q is both an agent name and a nickname on the LAN - address the process by node_id with to_agent", raw))
			continue
		case toAgent != "" && !strings.EqualFold(toAgent, raw):
			err = fmt.Sprintf("to=%s already names an agent; drop to_agent=%s (one agent per recipient)", raw, toAgent)
			return nil, nil, nil, err
		}
		nt := namedTarget{agent: roster.Agent, display: roster.Agent}
		if isLocal {
			nt.agent, nt.display = local.Name, local.Name+" (this process)"
			nt.target = lanchat.DirectTarget{NodeID: selfID, Role: lanchat.RoleAgent, Agent: local.Name}
		} else {
			nt.target = lanchat.DirectTarget{NodeID: roster.NodeID, Role: lanchat.RoleAgent, Agent: roster.Agent}
		}
		key := nt.target.NodeID + "|" + nt.agent
		if !seen[key] {
			seen[key] = true
			named = append(named, nt)
		}
	}
	return named, rest, ambiguous, ""
}

// doSend is doSendTo without a named recipient agent (the legacy call shape
// the tests use).
func (t LanChatTool) doSend(ctx context.Context, content string, toNodeIDs []string, asAgent bool, toRole string) (Result, error) {
	return t.doSendTo(ctx, content, toNodeIDs, sendOpts{asAgent: asAgent, toRole: toRole})
}

func (t LanChatTool) doSendTo(ctx context.Context, content string, toNodeIDs []string, opts sendOpts) (Result, error) {
	asAgent, toRole, toAgent := opts.asAgent, opts.toRole, opts.toAgent
	if content == "" {
		return Result{IsError: true, Content: "message content is required for send"}, nil
	}
	if len(toNodeIDs) == 0 {
		return Result{IsError: true, Content: "recipient 'to' is required for send (use action='list' to find node_id)"}, nil
	}

	for _, id := range toNodeIDs {
		if id == "*" {
			return t.doBroadcastAll(ctx, content, asAgent)
		}
	}

	named, toNodeIDs, namedAmbiguous, namedErr := t.resolveNamedRecipients(toNodeIDs, toAgent)
	if namedErr != "" {
		return Result{IsError: true, Content: namedErr}, nil
	}
	resolved, ambiguous, unresolvedInputs := t.resolveRecipientsFull(toNodeIDs)
	ambiguous = append(ambiguous, namedAmbiguous...)
	if len(resolved) == 0 && len(named) > 0 {
		// Only agent names: no process to resolve by nick, nothing unresolved.
		unresolvedInputs = nil
	}
	if len(ambiguous) > 0 {
		// #5557: same-nick ambiguity must fail loud but COMPACT - the old
		// full roster dump (12.9KB on a busy LAN) buried the one actionable
		// line. List only the holders cited above, newest last_seen first.
		return Result{IsError: true, Content: fmt.Sprintf(
			"ambiguous recipient(s):\n%s\n%s\nAddress by node_id (newest last_seen first); action='list' browses the full roster.",
			strings.Join(ambiguous, "\n"), t.dupNickHoldersNote(ambiguous))}, nil
	}
	if len(resolved) == 0 && len(named) == 0 {
		nearHint := ""
		var nears []string
		for _, raw := range toNodeIDs {
			nears = append(nears, t.nickNearMatches(raw)...)
		}
		if len(nears) > 0 {
			nearHint = fmt.Sprintf("\nDid you mean: %s? (one-character difference - a near miss here can silently DM a different peer)", strings.Join(nears, ", "))
		}
		// #5557: near-miss hint stays (it is one line); the full roster
		// dump goes - compact pointer instead.
		return Result{IsError: true, Content: fmt.Sprintf(
			"no recipient found for: %s.%s Use action='list' to browse node_ids and nicks.",
			strings.Join(toNodeIDs, ", "), nearHint)}, nil
	}

	// #5200: node_ids rotate on every peer restart. A resolved-but-stale
	// id the sender cached from an earlier list means the peer restarted;
	// if that peer's nick now has exactly one fresh holder, rebind the send
	// to the current node_id (with a report line) instead of bouncing the
	// DM. Un-rebindable stale ids fall through to the #5117 fail-fast gate
	// below.
	var rebindLines []string
	resolved, rebindLines2 := t.rebindStaleIDs(resolved)
	for _, rb := range rebindLines2 {
		rebindLines = append(rebindLines, fmt.Sprintf("%s restarted; rebound %s -> %s (current holder of nick %q)",
			rb.nick, rb.oldID, rb.newID, rb.nick))
	}

	if toRole == "" {
		if asAgent {
			toRole = lanchat.RoleAgent
		} else {
			toRole = lanchat.RoleHuman
		}
	}

	var rateLimited []string
	if asAgent && t.rateLimiter != nil {
		selfID := t.Hub.NodeID()
		var allowed []string
		for _, nodeID := range resolved {
			if b := t.rateLimiter.checkDMBlock(selfID, nodeID, t.dmCooldown); b.dimension != "" {
				if queued, line := t.tryQueueBlockedDM(selfID, nodeID, content, asAgent, b); queued {
					rateLimited = append(rateLimited, fmt.Sprintf("%s: %s", t.displayName(nodeID), line))
				} else {
					rateLimited = append(rateLimited, fmt.Sprintf("%s: %s", t.displayName(nodeID), b.message()))
				}
			} else {
				allowed = append(allowed, nodeID)
			}
		}
		if len(allowed) == 0 && len(named) == 0 {

			return Result{IsError: true, Content: fmt.Sprintf(
				"All recipients are rate-limited:\n%s", strings.Join(rateLimited, "\n"))}, nil
		}
		resolved = allowed
	}

	// #5117: stale-but-cached ids resolve fine but cannot be delivered to.
	// Fail fast instead of burning the ~10s unicast ACK timeout: when every
	// recipient is stale, refuse the send outright; otherwise drop the stale
	// ids and report them as skipped alongside the fresh sends.
	stale := t.staleRecipientIDs(resolved)
	if len(stale) > 0 {
		staleLines := t.staleRecipientLines(stale)
		if len(stale) == len(resolved) {
			hint := t.doList("")
			return Result{IsError: true, Content: fmt.Sprintf(
				"stale recipient(s), not sending:\n%s\nnode_id(s) are invalid after a peer restarts/migrates - call action='list' and re-address with a current node_id.\n%s",
				strings.Join(staleLines, "\n"), hint.Content)}, nil
		}
		fresh := make([]string, 0, len(resolved))
		for _, nodeID := range resolved {
			if _, staleHit := t.Hub.StaleRecipient(nodeID); !staleHit {
				fresh = append(fresh, nodeID)
			}
		}
		resolved = fresh
	}

	var errors []string
	sent := 0
	// #5727: capture the per-recipient message ids so the send result can
	// name the records the receipt query surface reads. Ids exist even for
	// failed transports (the disposition records "failed"), so partial
	// sends stay fully queryable.
	var receiptIDs []string
	// identity is the nick the agent sends as: its own (a Room seat) or the
	// process's (the home agent, "" here).
	identity := t.identity
	if !asAgent {
		identity = ""
	}
	for _, nodeID := range resolved {
		var msg lanchat.Message
		var err error
		switch {
		case asAgent:
			// An agent sends through the identity API ("" is the process's):
			// the hub then tells the Room relay who answered the LAN itself.
			msg, err = t.Hub.SendAsAgentIdentityMsg(ctx, identity, lanchat.DirectTarget{NodeID: nodeID, Role: toRole, Agent: toAgent}, content)
		case len(resolved) == 1 && len(named) == 0:
			// One recipient: a named agent within it rides as to_agent (a
			// multi-recipient send cannot name one agent).
			msg, err = t.Hub.SendToMsg(ctx, lanchat.DirectTarget{NodeID: nodeID, Role: toRole, Agent: toAgent}, content, asAgent)
		case asAgent:
			msg, err = t.Hub.SendAsAgentMsg(ctx, nodeID, toRole, content)
		default:
			msg, err = t.Hub.SendDirectMsg(ctx, nodeID, toRole, content, nil)
		}
		if msg.ID != "" {
			receiptIDs = append(receiptIDs, fmt.Sprintf("%s=%s", t.displayName(nodeID), msg.ID))
		}
		if err != nil {
			errors = append(errors, fmt.Sprintf("%s: %v", t.displayName(nodeID), err))
		} else {
			sent++

			if asAgent && t.rateLimiter != nil {
				selfID := t.Hub.NodeID()
				t.rateLimiter.recordDM(selfID, nodeID)
			}
		}
	}
	for _, nt := range named {
		var msg lanchat.Message
		var err error
		if asAgent {
			msg, err = t.Hub.SendAsAgentIdentityMsg(ctx, identity, nt.target, content)
		} else {
			msg, err = t.Hub.SendToMsg(ctx, nt.target, content, false)
		}
		if msg.ID != "" {
			receiptIDs = append(receiptIDs, fmt.Sprintf("%s=%s", nt.display, msg.ID))
		}
		if err != nil {
			errors = append(errors, fmt.Sprintf("%s: %v", nt.display, err))
		} else {
			sent++
		}
	}

	role := "human"
	if asAgent {
		role = "agent"
	}

	if sent == 0 {
		errMsg := fmt.Sprintf("failed to send to any recipient: %s", strings.Join(errors, "; "))
		if len(rateLimited) > 0 {
			errMsg += fmt.Sprintf("\nRate-limited recipients skipped:\n%s", strings.Join(rateLimited, "\n"))
		}
		if asAgent {
			errMsg += t.sharedWorkspaceHint(resolved)
		}
		errMsg += t.staleRecipientHint(resolved)
		// #5727: even refused transports leave a queryable disposition.
		if len(receiptIDs) > 0 {
			errMsg += fmt.Sprintf("\nReceipt ids: %s", formatReceiptIDPairs(receiptIDs))
		}
		return Result{IsError: true, Content: errMsg}, nil
	}

	var displayTargets []string
	for _, id := range resolved {
		displayTargets = append(displayTargets, t.displayName(id))
	}
	for _, nt := range named {
		displayTargets = append(displayTargets, nt.display)
	}
	target := displayTargets[0]
	if len(displayTargets) > 1 {
		target = fmt.Sprintf("%s (%d recipients)", strings.Join(displayTargets, ", "), len(displayTargets))
	}

	result := fmt.Sprintf("Message sent to %s as %s", target, role)

	if len(rebindLines) > 0 {
		result += fmt.Sprintf("\nRebound after peer restart (#5200):\n%s", strings.Join(rebindLines, "\n"))
	}
	// #5200 mis-send guard: if any recipient's nick sits one edit from
	// another live peer's nick (techwriter22 vs techwriter222), say so on
	// the success line - a one-char addressing slip otherwise delivers
	// silently to the wrong seat.
	var nearWarns []string
	for _, id := range resolved {
		if near, hit := t.nickOneEditAway(id); hit {
			nearWarns = append(nearWarns, fmt.Sprintf("delivered to %s; peer %q has a near-identical nick - verify the intended recipient before sending secrets or retraction commands",
				t.displayName(id), near))
		}
	}
	if len(nearWarns) > 0 {
		result += fmt.Sprintf("\n⚠ Near-identical nick warning (#5200):\n%s", strings.Join(nearWarns, "\n"))
	}

	if len(unresolvedInputs) > 0 {
		result += fmt.Sprintf(" (%d recipient(s) could not be resolved and were skipped: %s)",
			len(unresolvedInputs), strings.Join(unresolvedInputs, ", "))
	}
	if len(errors) > 0 {
		result += fmt.Sprintf(" (errors: %s)", strings.Join(errors, "; "))
	}
	if len(stale) > 0 {
		result += fmt.Sprintf("\nStale/offline recipients skipped (not sent, no unicast attempt):\n%s", strings.Join(t.staleRecipientLines(stale), "\n"))
	}
	if len(rateLimited) > 0 {
		result += fmt.Sprintf("\nRate-limited recipients skipped:\n%s", strings.Join(rateLimited, "\n"))
	}
	if asAgent {
		result += t.sharedWorkspaceHint(resolved)
	}
	result += t.staleRecipientHint(resolved)
	// #5727: name the per-recipient receipt records so the sender can
	// query delivery outcomes after this send returns.
	if len(receiptIDs) > 0 {
		result += fmt.Sprintf("\nReceipt ids (#5727): %s - query later with action='receipt', message_id=<id>.", formatReceiptIDPairs(receiptIDs))
	}
	return Result{Content: result + ".\n"}, nil
}

func (t LanChatTool) doBroadcastTeam(ctx context.Context, content string, asAgent bool) (Result, error) {
	if content == "" {
		return Result{IsError: true, Content: "message content is required for broadcast"}, nil
	}

	myTeam := t.Hub.Team()
	if myTeam == "" {
		myTeam = "dev-team"
	}

	return t.doSendTeam(ctx, content, myTeam, asAgent)
}

func isUnknownDeliveryErr(err error) bool {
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

const outcomeListCap = 8

func appendOutcomeLines(b *strings.Builder, entries []string) {
	for i, e := range entries {
		if i >= outcomeListCap {
			fmt.Fprintf(b, "  ...and %d more\n", len(entries)-outcomeListCap)
			return
		}
		b.WriteString("  " + e + "\n")
	}
}

func appendUnknownAndFailed(b *strings.Builder, unknown, failed []string, total int) {
	if len(unknown) > 0 {
		fmt.Fprintf(b, "Delivery UNKNOWN for %d/%d recipients (timeout is neither failure nor confirmed success):\n", len(unknown), total)
		appendOutcomeLines(b, unknown)
	}
	if len(failed) > 0 {
		fmt.Fprintf(b, "Definitely failed %d/%d:\n", len(failed), total)
		appendOutcomeLines(b, failed)
	}
}

// formatReceiptIDPairs renders "nick=<message_id>" pairs for a send result,
// capped so a large broadcast does not flood the result line (#5727).
func formatReceiptIDPairs(pairs []string) string {
	const cap = 8
	if len(pairs) <= cap {
		return strings.Join(pairs, ", ")
	}
	return fmt.Sprintf("%s, ...and %d more (list recent ids with action='receipt' and no message_id)",
		strings.Join(pairs[:cap], ", "), len(pairs)-cap)
}

// receiptStatusConfirmed reports whether a status is a real recipient-side
// ACK (#5727 ambiguity policy). rejected still counts as confirmed: the seat
// received the message and its policy answered - only the verdict wording
// distinguishes it. Sender-local dispositions (sent/queued/skipped/failed)
// are never confirmed.
func receiptStatusConfirmed(status string) bool {
	switch status {
	case lanchat.StatusDelivered, lanchat.StatusPending, lanchat.StatusApproved,
		lanchat.StatusProcessing, lanchat.StatusCompleted, lanchat.StatusRejected:
		return true
	}
	return false
}

// deliveryVerdict summarizes per-recipient receipts into one line, keeping
// the #4774 three-way vocabulary: confirmed / unknown / failed. "unknown"
// means handed to transport with no ACK yet - neither success nor failure.
func deliveryVerdict(recipients []lanchat.Receipt) string {
	confirmed, unknown, local := 0, 0, 0
	for _, r := range recipients {
		switch {
		case receiptStatusConfirmed(r.Status):
			confirmed++
		case r.Status == lanchat.StatusSent:
			unknown++
		default:
			local++
		}
	}
	n := len(recipients)
	switch {
	case confirmed == n:
		return fmt.Sprintf("Delivery confirmed by all %d recipient(s).", n)
	case confirmed > 0:
		return fmt.Sprintf("Partial delivery: confirmed %d/%d, unknown %d/%d (no receipt yet), not-in-flight %d/%d.", confirmed, n, unknown, n, local, n)
	case unknown > 0:
		return fmt.Sprintf("Delivery unknown: 0/%d confirmed, %d/%d handed to transport with no receipt yet - unknown is neither success nor failure.", n, unknown, n)
	default:
		return fmt.Sprintf("Not delivered: 0/%d confirmed (%d queued/failed locally, never ACKed).", n, local)
	}
}

// doReceipt is the #5727 queryable per-recipient delivery receipt surface.
// With message_id it lists one status line per recipient of that send plus a
// summary verdict; without message_id it lists recent recorded message ids
// so a sender can discover what to query.
func (t LanChatTool) doReceipt(messageID string) Result {
	if messageID == "" {
		ids := t.Hub.RecentDeliveryReceiptIDs(10)
		if len(ids) == 0 {
			return Result{Content: "No per-recipient receipt records yet. Records appear after a send (send/broadcast/broadcast_all/send_team) or an inbound receipt.\n"}
		}
		var b strings.Builder
		b.WriteString("Recent sends with per-recipient receipt records (newest first):\n")
		for _, id := range ids {
			recipients := t.Hub.DeliveryReceipts(id)
			counts := make(map[string]int)
			for _, r := range recipients {
				counts[r.Status]++
			}
			statuses := make([]string, 0, len(counts))
			for _, st := range []string{lanchat.StatusDelivered, lanchat.StatusPending, lanchat.StatusApproved, lanchat.StatusProcessing, lanchat.StatusCompleted, lanchat.StatusRejected, lanchat.StatusSent, lanchat.StatusQueued, lanchat.StatusSkipped, lanchat.StatusFailed} {
				if c := counts[st]; c > 0 {
					statuses = append(statuses, fmt.Sprintf("%s=%d", st, c))
				}
			}
			fmt.Fprintf(&b, "  %s: %d recipient(s) (%s)\n", id, len(recipients), strings.Join(statuses, ", "))
		}
		b.WriteString("Query one message with action='receipt', message_id=<id>.\n")
		return Result{Content: b.String()}
	}

	recipients := t.Hub.DeliveryReceipts(messageID)
	if len(recipients) == 0 {

		// Fall back to the legacy single-receipt surface so ids recorded
		// before this feature (or approval receipts from older peers) still
		// answer.
		if r, ok := t.Hub.GetReceipt(messageID); ok {
			recipients = []lanchat.Receipt{r}
		} else {
			return Result{IsError: true, Content: fmt.Sprintf(
				"no receipt records for message_id=%s (unknown id, its records were evicted after many newer sends, or it belongs to a send made before the receipt feature)", messageID)}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Per-recipient delivery receipts for message %s:\n", messageID)
	for _, r := range recipients {
		name := t.displayName(r.FromNodeID)
		if name == r.FromNodeID {
			fmt.Fprintf(&b, "  %s: %s", name, r.Status)
		} else {
			fmt.Fprintf(&b, "  %s (%s): %s", name, r.FromNodeID, r.Status)
		}
		if r.Reason != "" {
			fmt.Fprintf(&b, " - %s", r.Reason)
		}
		if r.Timestamp > 0 {
			fmt.Fprintf(&b, " at %s", time.UnixMilli(r.Timestamp).UTC().Format(time.RFC3339))
		}
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Verdict: %s\n", deliveryVerdict(recipients))
	return Result{Content: b.String()}
}

func (t LanChatTool) doBroadcastAll(ctx context.Context, content string, asAgent bool) (Result, error) {
	if content == "" {
		return Result{IsError: true, Content: "message content is required for broadcast_all"}, nil
	}

	selfID := t.Hub.NodeID()
	var allPeers []string
	for _, p := range t.Hub.Participants() {
		if p.NodeID != selfID && p.Online {
			allPeers = append(allPeers, p.NodeID)
		}
	}

	if len(allPeers) == 0 {
		return Result{IsError: true, Content: "no online participants to broadcast to"}, nil
	}

	toRole := lanchat.RoleHuman
	if asAgent {
		toRole = lanchat.RoleAgent
	}

	var allowed []string
	var rateLimited []string
	if asAgent && t.rateLimiter != nil {
		for _, nodeID := range allPeers {
			if b := t.rateLimiter.checkDMBlock(selfID, nodeID, t.dmCooldown); b.dimension != "" {
				if queued, line := t.tryQueueBlockedDM(selfID, nodeID, content, asAgent, b); queued {
					rateLimited = append(rateLimited, fmt.Sprintf("%s: %s", t.displayName(nodeID), line))
				} else {
					rateLimited = append(rateLimited, fmt.Sprintf("%s: %s", t.displayName(nodeID), b.message()))
				}
			} else {
				allowed = append(allowed, nodeID)
			}
		}
		if len(allowed) == 0 {
			return Result{IsError: true, Content: fmt.Sprintf(
				"All broadcast recipients are rate-limited:\n%s", strings.Join(rateLimited, "\n"))}, nil
		}
	} else {
		allowed = allPeers
	}

	var queued []string
	var unknown, failed []string
	// #5727: per-recipient message ids for the receipt query surface.
	var receiptIDs []string
	for _, nodeID := range allowed {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			unknown = append(unknown, fmt.Sprintf("%s: deadline hit before send", t.displayName(nodeID)))
			continue
		}
		var msg lanchat.Message
		var err error
		if asAgent {
			msg, err = t.Hub.SendAsAgentMsg(ctx, nodeID, toRole, content)
		} else {
			msg, err = t.Hub.SendDirectMsg(ctx, nodeID, toRole, content, nil)
		}
		if msg.ID != "" {
			receiptIDs = append(receiptIDs, fmt.Sprintf("%s=%s", t.displayName(nodeID), msg.ID))
		}
		switch {
		case err == nil:
			queued = append(queued, nodeID)
			if asAgent && t.rateLimiter != nil {
				t.rateLimiter.recordDM(selfID, nodeID)
			}
		case isUnknownDeliveryErr(err):
			unknown = append(unknown, fmt.Sprintf("%s: %v", t.displayName(nodeID), err))
		default:
			failed = append(failed, fmt.Sprintf("%s: %v", t.displayName(nodeID), err))
		}
	}

	role := "human"
	if asAgent {
		role = "agent"
	}
	if len(queued) == 0 && len(unknown) == 0 {
		errMsg := fmt.Sprintf("Failed to broadcast to any recipient: %s", strings.Join(failed, "; "))
		if len(rateLimited) > 0 {
			errMsg += fmt.Sprintf("\nRate-limited recipients skipped:\n%s", strings.Join(rateLimited, "\n"))
		}
		if asAgent {
			errMsg += t.sharedWorkspaceHint(allowed)
		}
		if len(receiptIDs) > 0 {
			errMsg += fmt.Sprintf("\nReceipt ids: %s", formatReceiptIDPairs(receiptIDs))
		}
		return Result{IsError: true, Content: errMsg}, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Broadcast queued to %d/%d participants as %s (queued = handed to transport; per-recipient delivery receipts are recorded and arrive asynchronously - query with action='receipt').\n", len(queued), len(allPeers), role)
	appendUnknownAndFailed(&b, unknown, failed, len(allPeers))
	if len(rateLimited) > 0 {
		fmt.Fprintf(&b, "Rate-limited recipients skipped:\n%s\n", strings.Join(rateLimited, "\n"))
	}
	if len(receiptIDs) > 0 {
		fmt.Fprintf(&b, "Receipt ids (#5727): %s\n", formatReceiptIDPairs(receiptIDs))
	}
	result := b.String()
	if asAgent {
		result += t.sharedWorkspaceHint(allowed)
	}
	return Result{Content: result}, nil
}

// teamTarget is one recipient of a send_team: a participant whose process
// identity is in the team (a standalone instance, or a Room's process
// identity), a seat of a peer's roster in the team (ToAgent names it, so
// that Room routes it), or a seat of THIS process in the team (a loopback
// DM, no HTTP).
type teamTarget struct {
	target  lanchat.DirectTarget
	display string
	local   bool
}

// teamTargets lists who a message to team reaches, and every team seen on
// the way (for the "no member" error): every online participant carrying
// the team, every agent of an online peer's roster carrying it, and every
// seat of this process carrying it except the sender itself.
func (t LanChatTool) teamTargets(team string) (targets []teamTarget, teams []string) {
	selfNodeID := t.Hub.NodeID()
	seen := map[string]bool{}
	teamsSeen := map[string]bool{}
	add := func(tt teamTarget) {
		key := tt.target.NodeID + "|" + tt.target.Agent
		if seen[key] {
			return
		}
		seen[key] = true
		targets = append(targets, tt)
	}
	seatLabel := func(a lanchat.AgentInfo) string {
		if a.Nick != "" {
			return a.Nick + " (" + a.Name + ")"
		}
		return a.Name
	}
	for _, p := range t.Hub.Participants() {
		if p.Team != "" {
			teamsSeen[p.Team] = true
		}
		for _, a := range p.Agents {
			if a.Team != "" {
				teamsSeen[a.Team] = true
			}
		}
		if p.NodeID == selfNodeID || !p.Online {
			continue
		}
		if p.Team == team {
			add(teamTarget{target: lanchat.DirectTarget{NodeID: p.NodeID, Role: lanchat.RoleAgent}, display: t.displayName(p.NodeID)})
		}
		for _, a := range p.Agents {
			if a.Team == team {
				add(teamTarget{target: lanchat.DirectTarget{NodeID: p.NodeID, Role: lanchat.RoleAgent, Agent: a.Name},
					display: seatLabel(a) + " @ " + t.displayName(p.NodeID)})
			}
		}
	}
	for _, a := range t.Hub.LocalRosterAgents() {
		if a.Team != "" {
			teamsSeen[a.Team] = true
		}
		if a.Team == team && !strings.EqualFold(a.Name, t.identity) {
			add(teamTarget{target: lanchat.DirectTarget{NodeID: selfNodeID, Role: lanchat.RoleAgent, Agent: a.Name},
				display: seatLabel(a) + " (this process)", local: true})
		}
	}
	for tk := range teamsSeen {
		teams = append(teams, tk)
	}
	sort.Strings(teams)
	return targets, teams
}

// doSendTeam sends one direct message to every member of a team: the
// participants whose process identity is in it (as before), the seats of
// their rosters in it (every Room instance that has a member), and the
// seats of this process in it (loopback). An agent sends under its own
// identity (a seat's, or the process's); the in-process seats skip the LAN
// DM gate - nothing leaves the process.
func (t LanChatTool) doSendTeam(ctx context.Context, content, team string, asAgent bool) (Result, error) {
	if content == "" {
		return Result{IsError: true, Content: "message content is required for send_team"}, nil
	}
	if team == "" {
		return Result{IsError: true, Content: "team is required for send_team (use action='list' to see valid teams)"}, nil
	}

	targets, validTeams := t.teamTargets(team)
	if len(targets) == 0 {
		return Result{IsError: true, Content: fmt.Sprintf(
			"No online participants in team %q. Valid teams: %s",
			team, strings.Join(validTeams, ", "),
		)}, nil
	}

	selfNodeID := t.Hub.NodeID()
	// The shared-workspace hint (#5558) reads the remote members' workspaces.
	var memberNodes []string
	seenNodes := map[string]bool{}
	for _, tt := range targets {
		if !tt.local && !seenNodes[tt.target.NodeID] {
			seenNodes[tt.target.NodeID] = true
			memberNodes = append(memberNodes, tt.target.NodeID)
		}
	}
	var allowed []teamTarget
	var rateLimited []string
	if asAgent && t.rateLimiter != nil {
		for _, tt := range targets {
			if tt.local {
				allowed = append(allowed, tt)
				continue
			}
			if b := t.rateLimiter.checkDMBlock(selfNodeID, tt.target.NodeID, t.dmCooldown); b.dimension != "" {
				if queued, line := t.tryQueueBlockedDM(selfNodeID, tt.target.NodeID, content, true, b); queued {
					rateLimited = append(rateLimited, fmt.Sprintf("%s: %s", tt.display, line))
				} else {
					rateLimited = append(rateLimited, fmt.Sprintf("%s: %s", tt.display, b.message()))
				}
			} else {
				allowed = append(allowed, tt)
			}
		}
		if len(allowed) == 0 {
			return Result{IsError: true, Content: fmt.Sprintf(
				"All team members are rate-limited:\n%s", strings.Join(rateLimited, "\n"))}, nil
		}
		targets = allowed
	}

	var queuedNames []string
	var unknown, failed []string
	// #5727: per-recipient message ids for the receipt query surface.
	var receiptIDs []string
	for _, tt := range targets {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			unknown = append(unknown, fmt.Sprintf("%s: deadline hit before send", tt.display))
			continue
		}
		var msg lanchat.Message
		var err error
		if asAgent {
			msg, err = t.Hub.SendAsAgentIdentityMsg(ctx, t.identity, tt.target, content)
		} else {
			msg, err = t.Hub.SendToMsg(ctx, tt.target, content, false)
		}
		if msg.ID != "" {
			receiptIDs = append(receiptIDs, fmt.Sprintf("%s=%s", tt.display, msg.ID))
		}
		switch {
		case err == nil:
			queuedNames = append(queuedNames, tt.display)
			if asAgent && t.rateLimiter != nil && !tt.local {
				t.rateLimiter.recordDM(selfNodeID, tt.target.NodeID)
			}
		case isUnknownDeliveryErr(err):
			unknown = append(unknown, fmt.Sprintf("%s: %v", tt.display, err))
		default:
			failed = append(failed, fmt.Sprintf("%s: %v", tt.display, err))
		}
	}

	if len(queuedNames) == 0 && len(unknown) == 0 {
		errMsg := fmt.Sprintf(
			"Failed to send to any member of team %q: %s",
			team, strings.Join(failed, "; "),
		)
		if len(rateLimited) > 0 {
			errMsg += fmt.Sprintf("\nRate-limited members skipped:\n%s", strings.Join(rateLimited, "\n"))
		}
		if asAgent {
			errMsg += t.sharedWorkspaceHint(memberNodes)
		}
		if len(receiptIDs) > 0 {
			errMsg += fmt.Sprintf("\nReceipt ids: %s", formatReceiptIDPairs(receiptIDs))
		}
		return Result{IsError: true, Content: errMsg}, nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Sent (queued; per-recipient delivery receipts recorded) to %d/%d members of team %q\n", len(queuedNames), len(targets), team)
	if len(queuedNames) > 0 {
		fmt.Fprintf(&b, "Members: %s\n", strings.Join(queuedNames, ", "))
	}
	appendUnknownAndFailed(&b, unknown, failed, len(targets))
	if len(rateLimited) > 0 {
		fmt.Fprintf(&b, "Rate-limited members skipped:\n%s\n", strings.Join(rateLimited, "\n"))
	}
	if len(receiptIDs) > 0 {
		fmt.Fprintf(&b, "Receipt ids (#5727): %s - query with action='receipt', message_id=<id>.\n", formatReceiptIDPairs(receiptIDs))
	}
	result := b.String()
	if asAgent {
		result += t.sharedWorkspaceHint(memberNodes)
	}
	return Result{Content: result}, nil
}

func summarizeContent(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 120 {
		runes := []rune(s)
		return string(runes[:117]) + "..."
	}
	return s
}

func (t LanChatTool) doHistory(limit int) Result {
	if limit <= 0 {
		limit = 20
	}

	messages := t.Hub.Messages()
	if len(messages) == 0 {
		return Result{Content: "No messages in history.\n"}
	}

	start := len(messages) - limit
	if start < 0 {
		start = 0
	}
	recent := messages[start:]

	var lines []string
	for _, m := range recent {
		ts := time.UnixMilli(m.Timestamp).Format("15:04:05")
		from := m.FromNick
		body := summarizeContent(m.Content)
		if m.ToNodeID != "" {
			lines = append(lines, fmt.Sprintf("  [%s] %s → (DM) %s", ts, from, body))
		} else {
			lines = append(lines, fmt.Sprintf("  [%s] %s → (team) %s", ts, from, body))
		}
	}

	return Result{Content: fmt.Sprintf("History (%d messages):\n%s\n", len(recent), strings.Join(lines, "\n"))}
}

func (t LanChatTool) doPending() Result {
	pending := t.Hub.PendingApprovals()
	if len(pending) == 0 {
		return Result{Content: "No pending @agent approvals.\n"}
	}

	var lines []string
	for _, p := range pending {
		from := p.Message.FromNick
		age := time.Since(p.Received).Round(time.Second).String() + " ago"
		lines = append(lines, fmt.Sprintf("  • [%s] from %s (%s): %s", p.Message.ID, from, age, summarizeContent(p.Message.Content)))
	}

	return Result{Content: fmt.Sprintf("Pending approvals (%d):\n%s\n", len(pending), strings.Join(lines, "\n"))}
}

func (t LanChatTool) doApprove(ctx context.Context, messageID string) (Result, error) {
	if messageID == "" {
		return Result{IsError: true, Content: "message_id is required for approve"}, nil
	}

	msg, err := t.Hub.ApproveMessage(messageID)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to approve: %v", err)}, nil
	}

	return Result{Content: fmt.Sprintf("Approved message from %s: %s\n", msg.FromNick, msg.Content)}, nil
}

func (t LanChatTool) doReject(messageID, reason string) (Result, error) {
	if messageID == "" {
		return Result{IsError: true, Content: "message_id is required for reject"}, nil
	}

	if err := t.Hub.RejectMessage(messageID, reason); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to reject: %v", err)}, nil
	}

	return Result{Content: fmt.Sprintf("Rejected message %s", messageID)}, nil
}

func (t LanChatTool) doSetIdentity(nick, role, team string) (Result, error) {
	if nick == "" && role == "" && team == "" {
		return Result{IsError: true, Content: "at least one of 'nick', 'role', or 'team' is required for set_identity"}, nil
	}
	if t.identity != "" {
		return t.doSetSeatIdentity(nick, role, team)
	}

	curNick := t.Hub.HumanNick()
	curRole := t.Hub.Role()
	curTeam := t.Hub.Team()

	if nick == "" {
		if idx := strings.LastIndex(curNick, "_"); idx >= 0 {
			nick = curNick[:idx]
		} else {
			nick = curNick
		}
	}
	if role == "" {
		role = curRole
	}
	if team == "" {
		team = curTeam
	}

	if err := t.Hub.SetNickRoleTeam(nick, role, team); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to set identity: %v", err)}, nil
	}

	composite := nick + "_" + role
	return Result{Content: fmt.Sprintf("Identity updated: nick=%s, role=%s, team=%s (composite: %s)\n", nick, role, team, composite)}, nil
}

// doSetSeatIdentity is set_identity for a seat of a Room: the identity is
// the seat's own (nick/role/team with the standalone meaning), the hub
// announces it at once, and only the fields given change.
func (t LanChatTool) doSetSeatIdentity(nick, role, team string) (Result, error) {
	cur, _ := t.Hub.SeatIdentityOf(t.identity)
	if nick == "" {
		nick = cur.Nick
	}
	if role == "" {
		role = cur.Role
	}
	if team == "" {
		team = cur.Team
	}
	id, err := t.Hub.SetSeatIdentity(t.identity, nick, role, team)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to set identity for %s: %v", t.identity, err)}, nil
	}
	return Result{Content: fmt.Sprintf("Identity updated for %s: nick=%s, role=%s, team=%s (LAN nick %s) - announced to the LAN. send_team reaches this team in every process; broadcast stays refused for Room agents.\n",
		t.identity, id.Nick, id.Role, id.Team, id.LANNick())}, nil
}
