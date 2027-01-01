package peers

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/lanchat"
)

// LAN relay of the Room (design §3.7, tasks.md #22 - addressed only).
//
// The LAN identity belongs to the process: one nick per process, as lanchat
// has today; the Room belongs to the process too and never leaves it - no
// Room post is broadcast. What crosses the LAN is what the hub already gates:
// a message ADDRESSED to this process's agent (a human's DM, after the
// human's approval; another process's agent, auto-approved once verified)
// enters the Room as a post of the remote member, and the Room's answer goes
// back to that member only, as a direct message to its node:
//
//	inbound human DM (approved) -> a post of "nick/human": bare -> the Room
//	                               agent routes it, "@name" wakes that agent
//	inbound agent DM            -> "<agent> text" posts as "nick/agent"; only
//	                               "@<nick>-<agent>" (ours) addresses us
//	Room reply to that member   -> DM to its node: its human's inbox for a
//	                               human ("<agent> text" from our agent
//	                               identity), its agent role for an agent
//	cross-machine ask           -> the question is DM'd to the asked member
//	                               with "[reply_to=<nick>#N]", the answer DM'd
//	                               back with the same token
//
// Remote members appear in the Room as "nick/agent" (humans: "nick/role");
// the @mention of a remote agent is its slash-free alias "nick-agent". A
// peer's agents are discovered from its presence (lanchat Participant.Agents,
// published by its host): the relay resolves an alias against the members it
// has seen and the sender may name the agent outright (Message.ToAgent).
//
// Only local posts are relayed (a post that came from the LAN is not sent
// back out), so the relay cannot loop; a remote peer's post reaches this
// process only (one hop).

// RemoteSep joins nick and agent / role in a remote member's name.
const RemoteSep = "/"

// remoteAgentRE matches an inbound agent post: "<agent> text". The agent is
// the sender's seat id on a current build (its LAN identity: letters, digits,
// "-" and "_"), a roster name on an older one.
var remoteAgentRE = regexp.MustCompile(`^<([A-Za-z0-9][A-Za-z0-9_-]{0,63})> (.*)$`)

// remoteTokenRE finds the cross-process reply token in a LAN text.
var remoteTokenRE = regexp.MustCompile(`\[reply_to=([^\]\s]+)#(\d+)\]`)

// LANTarget is where a relayed item goes: the recipient node, the role on
// it ("human": the human's inbox; "agent": the recipient process's agent -
// its Room when it runs one) and, when known, the agent within that process
// the item is for (rides as Message.ToAgent).
type LANTarget struct {
	Node  string
	Role  string
	Agent string
	// FromAgent is the local agent whose words go out (its Room name): a seat
	// answers under its own LAN identity, the home agent under the process's
	// (the host's sender decides, "" for none).
	FromAgent string
}

// LANSender is the hub face the relay needs (lanchat.Hub satisfies it): one
// direct message per relayed item, as the process human or the process agent.
type LANSender interface {
	SendTo(ctx context.Context, target LANTarget, content string, asAgent bool) error
}

// LANRelay mirrors one fleet's Room to and from LAN chat (addressed items
// only, see the package note).
type LANRelay struct {
	fleet *Fleet
	mu    sync.Mutex
	// nick is this process's LAN nick (the asker half of a reply token).
	nick string
	// humans are the remote human members ("nick/role"): their posts route
	// like the local human's (bare -> Room agent, resets the guard).
	humans map[string]bool
	// members maps every remote member seen ("nick/agent", "nick/role") to
	// its node id ("" until a message carried one): the relay answers there.
	members map[string]string
	// injected are the Room ids of posts the relay itself made (not relayed).
	injected map[int64]bool
	// origins maps a local question id to the LAN token it came with (the
	// answering side): the answer carries that token back.
	origins map[int64]string
	// askers maps a LAN token to who asked it (answering side): the answer
	// is DM'd to that node.
	askers map[string]lanAsk
	// pending maps a LAN token ("nick#N") to the local question id it
	// answers (the asking side).
	pending map[string]int64
	// sent counts outbound items (tests).
	sent int
	// ResolveAgent, when set by SetSender, maps a LAN nick a sender named in
	// to_agent to the seat carrying it (canonicalAgent); nil keeps names as is.
	resolveAgent func(string) string
	// Send, when set, receives every outbound item: where, the content and
	// whether it is an agent's post. nil disables the outbound side.
	Send func(ctx context.Context, target LANTarget, content string, asAgent bool) error
	// Self is this process's nick (set by the host); empty keeps the
	// asker's half of a token empty (tests may set it).
	self string
	// agentIDs remembers, per remote agent member, the agent name within its
	// process that a reply must name (Message.ToAgent): the roster name when
	// the sender announced one, the "<agent> " prefix otherwise.
	agentIDs map[string]string
	// explicit remembers, per local agent, the node it wrote to itself during
	// the current wake (NoteExplicitReply): its Room words then stay in the
	// Room instead of repeating the DM to that node.
	explicit map[string]string
	// localDM marks the post being appended as a seat's DM to a local seat
	// (InboundLocal): it is not relayed, whatever wake context its sender has.
	localDM bool
}

// lanAsk is who asked a cross-process question: the node, the role to answer
// to and the agent within it ("" for a human).
type lanAsk struct {
	node, role, agent string
}

// LAN returns the fleet's relay, creating it on first use and chaining it
// into the Room's post hook. The host sets Send and Nick afterwards.
func (f *Fleet) LAN() *LANRelay {
	f.mu.Lock()
	r := f.lan.Load()
	if r == nil {
		r = &LANRelay{fleet: f, humans: map[string]bool{}, members: map[string]string{},
			injected: map[int64]bool{}, origins: map[int64]string{}, askers: map[string]lanAsk{}, pending: map[string]int64{},
			agentIDs: map[string]string{}, explicit: map[string]string{}}
		f.lan.Store(r)
	}
	f.mu.Unlock()
	r.chainOnce()
	return r
}

// chainOnce hooks the relay behind the fleet's own post routing (under the
// room lock, like SetEventSink does). Safe to call again.
func (r *LANRelay) chainOnce() {
	room := r.fleet.room
	room.mu.Lock()
	defer room.mu.Unlock()
	if room.lanChained {
		return
	}
	prev := room.OnPost
	room.OnPost = func(m Message) {
		if prev != nil {
			prev(m)
		}
		r.posted(m)
	}
	room.lanChained = true
}

// SetSender wires the outbound side: the hub and this process's nick (the
// asker half of a reply token). A nil hub disables the outbound side. A hub
// that also resolves LAN nicks (LocalSeatNameByNick) lets an inbound to_agent
// name a seat by its nick_role, the way a peer reads it in the roster, instead
// of only by its roster name (owner 2027-01-01: seat id and lanchat id are
// to converge; a sender may use either).
func (r *LANRelay) SetSender(hub LANSender, nick string) {
	r.mu.Lock()
	r.self = nick
	if hub == nil {
		r.Send = nil
		r.resolveAgent = nil
	} else {
		r.Send = hub.SendTo
		if res, ok := hub.(interface{ LocalSeatNameByNick(string) string }); ok {
			r.resolveAgent = res.LocalSeatNameByNick
		} else {
			r.resolveAgent = nil
		}
	}
	r.mu.Unlock()
}

// canonicalAgent maps a to_agent to the roster name of the seat it addresses:
// the fleet's resolver (seat_id.go - the roster name, the nick_role composite
// or the LAN agent nick, case-insensitively), else the hub's own nick lookup
// for a seat the fleet does not know yet. An unknown name is returned as is.
func (r *LANRelay) canonicalAgent(name string) string {
	if name = strings.TrimSpace(name); name == "" {
		return ""
	}
	if seat, ok := r.fleet.ResolveSeat(name); ok {
		return seat
	}
	r.mu.Lock()
	resolve := r.resolveAgent
	r.mu.Unlock()
	if resolve == nil {
		return name
	}
	if seat := resolve(name); seat != "" {
		return seat
	}
	return name
}

// reset forgets every remote member, origin and pending question: the Room
// was closed (Fleet.CloseRoom) and starts empty. The sender and the nick
// stay.
func (r *LANRelay) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.humans = map[string]bool{}
	r.members = map[string]string{}
	r.injected = map[int64]bool{}
	r.origins = map[int64]string{}
	r.askers = map[string]lanAsk{}
	r.pending = map[string]int64{}
	r.agentIDs = map[string]string{}
	r.explicit = map[string]string{}
	r.localDM = false
}

// humanLike reports whether a Room member's posts route like the human's.
func (r *LANRelay) humanLike(from string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.humans[from]
}

// IsRemote reports whether name is a remote member ("nick/agent", "nick/role"
// or a mention alias "nick-agent" of a known remote agent).
func (r *LANRelay) IsRemote(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.members[name]; ok {
		return true
	}
	_, ok := r.members[r.memberOfAlias(name)]
	return ok
}

// memberOfAlias maps a slash-free mention alias ("nick-agent") back to the
// member name ("nick/agent"); the longest nick wins when both split.
func (r *LANRelay) memberOfAlias(alias string) string {
	// The alias is the member name with "/" replaced by "-": try every split.
	for i := 1; i < len(alias); i++ {
		if alias[i] != '-' {
			continue
		}
		if _, ok := r.members[alias[:i]+RemoteSep+alias[i+1:]]; ok {
			return alias[:i] + RemoteSep + alias[i+1:]
		}
	}
	return ""
}

// RemoteName is the Room name of a remote member.
func RemoteName(nick, who string) string { return nick + RemoteSep + who }

// MentionAlias is the @mention of a remote agent ("nick-agent").
func MentionAlias(member string) string { return strings.Replace(member, RemoteSep, "-", 1) }

// LANInbound is one LAN message the hub delivered to this process's agent,
// as the relay takes it: the sender's nick and node (where the answer goes
// back), its LAN role ("agent" for another process's agent), the content and
// the agent of ours the sender named (Message.ToAgent, "" for none).
type LANInbound struct {
	Nick    string
	NodeID  string
	Role    string
	Content string
	ToAgent string
	// Agent is the sending agent's name within ITS process (its roster name)
	// when the LAN role is agent and the text carries no "<agent> " prefix: a
	// standalone agent's DM, or a Room seat's. The reply goes back with
	// ToAgent = that name, so the sender - not its process's human inbox, not
	// another agent - receives it.
	Agent string
	// MsgID is the LAN message's id on the sender's hub: rides back in the NACK
	// when the agent it names is not one of ours (lanchat.NACK), so the
	// sender's delivery receipt for this DM records the refusal.
	MsgID string
}

// Inbound routes one LAN message into the Room. The hub delivers a message
// here only when it is addressed to this process's agent (a human's DM after
// approval, another process's agent once verified). An agent message
// ("<agent> text") is posted as "nick/agent"; anything else is a remote
// human's post. The message is posted as the remote member (never relayed
// back out); the Room routes it like any post - a bare human post reaches the
// Room agent, an @mention wakes that agent (local names and remote aliases
// both).
func (r *LANRelay) Inbound(ctx context.Context, in LANInbound) (Message, error) {
	nick, nodeID, role, content, toAgent := strings.TrimSpace(in.Nick), strings.TrimSpace(in.NodeID), in.Role, in.Content, strings.TrimSpace(r.canonicalAgent(in.ToAgent))
	if nick == "" {
		return Message{}, fmt.Errorf("peers: LAN message without a nick")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return Message{}, fmt.Errorf("peers: LAN message without text")
	}
	// A reply from a remote agent to one of our questions: the token names
	// the local question, so the waiting Ask receives it.
	text, token := stripRemoteToken(content)
	var inReplyTo int64
	if token != "" {
		r.mu.Lock()
		id, known := r.pending[token]
		if known {
			delete(r.pending, token)
		}
		r.mu.Unlock()
		if known {
			inReplyTo = id
		} else {
			text = content // not ours: keep the token visible
		}
	}
	raw := text
	// Other processes address our agents as "@<nick>-<agent>": the Room
	// routes the bare "@<agent>".
	text = r.rewriteOwnAliases(text)
	from := RemoteName(nick, "human")
	agentPost := false
	agentName := ""
	if role == RoleAgent {
		// The LAN role decides, not the text: a standalone agent's DM carries
		// no "<agent> " prefix (only a Room's relayed words do) and must still
		// reach an agent and be answered at the agent role - classifying it as
		// a human's post sent the answer to its process's human inbox.
		agentPost = true
		agentName = strings.TrimSpace(in.Agent)
		if m := remoteAgentRE.FindStringSubmatch(text); m != nil {
			agentName, text = m[1], m[2]
		}
		if agentName == "" {
			agentName = "agent"
		}
		from = RemoteName(nick, agentName)
	}
	// Our own message echoed back (a peer that relays it): do not loop.
	if r.self != "" && strings.HasPrefix(from, r.self+RemoteSep) {
		return Message{}, nil
	}
	mentions := r.localMentions(raw, agentPost, toAgent)
	r.mu.Lock()
	if nodeID != "" {
		r.members[from] = nodeID
	} else if _, seen := r.members[from]; !seen {
		r.members[from] = ""
	}
	if !agentPost {
		r.humans[from] = true
	} else {
		r.agentIDs[from] = agentName
	}
	// A new LAN message starts a new wake: an agent's own earlier DM no
	// longer suppresses the relay of its words to the member asking now.
	r.explicit = map[string]string{}
	if token != "" && inReplyTo == 0 {
		ask := lanAsk{node: nodeID, role: RoleHuman}
		if agentPost {
			ask.role, ask.agent = RoleAgent, strings.TrimPrefix(from, nick+RemoteSep)
		}
		r.askers[token] = ask
	}
	r.mu.Unlock()
	msg, err := r.fleet.room.Append(Message{From: from, Kind: KindPost, Text: text, Mentions: mentions, InReplyTo: inReplyTo})
	if err != nil {
		return Message{}, err
	}
	r.mu.Lock()
	r.injected[msg.ID] = true
	// A question from the LAN that our agent will answer: remember the
	// token so the answer carries it back.
	if token != "" {
		r.origins[msg.ID] = token
	}
	r.mu.Unlock()
	if toAgent != "" && !r.HasAgent(toAgent) {
		// The sender named an agent this process does not have (a seat that
		// left, a rename, a typo): the post above wakes nobody. Answer the
		// sender - owner ruling 2027-01-01, a DM to a departed seat must not
		// end in silence - at its node and role.
		to := LANTarget{Node: nodeID, Role: RoleHuman}
		if agentPost {
			to = LANTarget{Node: nodeID, Role: RoleAgent, Agent: agentName}
		}
		r.nack(ctx, to, in, toAgent)
	}
	return msg, nil
}

// HasAgent reports whether name is an agent of this process, the way the
// Room routes: by roster name or by seat id (ResolveSeat), case-insensitive.
func (r *LANRelay) HasAgent(name string) bool {
	if strings.TrimSpace(name) == "" {
		return false
	}
	_, ok := r.fleet.ResolveSeat(name)
	if ok {
		return true
	}
	for _, a := range r.fleet.Agents() {
		if a != nil && strings.EqualFold(a.Name, strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

// Roster is this process's agents in roster order, named the way humans and
// models address them (their seat ids - seat_id.go): the NACK's roster, so the
// sender reads the ids it may use.
func (r *LANRelay) Roster() []string {
	var out []string
	for _, a := range r.fleet.Agents() {
		if a != nil {
			out = append(out, r.fleet.SeatID(a.Name))
		}
	}
	return out
}

// nack answers a DM that named no agent of this process with a NACK
// (lanchat.NACK): to the sender's node and role (to: the agent role naming
// the sending seat when it is one, so the NACK lands in that seat's panel,
// #6382; the human's inbox for a human) as the process agent identity.
// Without an outbound side or the sender's node there is nothing to answer
// on; the post stays in the Room log as before, nobody woken.
func (r *LANRelay) nack(ctx context.Context, to LANTarget, in LANInbound, unknown string) {
	r.mu.Lock()
	send := r.Send
	r.mu.Unlock()
	if send == nil || to.Node == "" {
		debug.Log("peers", "LAN DM for unknown agent %q from %s: no NACK path (send wired: %v, node %q)", unknown, in.Nick, send != nil, to.Node)
		return
	}
	n := lanchat.NACK{ID: in.MsgID, Agent: unknown, At: r.self, Roster: r.Roster()}
	if err := send(ctx, to, r.NackContent(n), true); err != nil {
		debug.Log("peers", "LAN NACK for agent %q to %s: %v", unknown, to.Node, err)
	}
}

// NackContent is the LAN content of the NACK n: the machine head
// (lanchat.NACK) and the sentence in the host's language (lanchat.NACKRowKey,
// the ten catalogs) - the row the sender's panel shows in its own language
// through the head's fields.
func (r *LANRelay) NackContent(n lanchat.NACK) string {
	return n.Content(r.fleet.Trf(lanchat.NACKRowKey, n.Agent, n.At, strings.Join(n.Roster, ", ")))
}

// RoleHuman / RoleAgent name the LAN roles the relay answers to (lanchat's).
const (
	RoleHuman = "human"
	RoleAgent = "agent"
)

// localMentions is which of OUR agents a remote post addresses. A remote
// human's bare "@name" means one of ours (they are talking to this Room); a
// remote agent's bare "@name" names an agent of ITS OWN process ("@home"
// exists everywhere), so for an agent post only the aliases that name ours
// ("@<self>-<agent>") count. The agent the sender named outright (toAgent)
// always does. The result is never nil: an explicit empty list keeps the
// Room from re-parsing bare names out of the text.
func (r *LANRelay) localMentions(raw string, agentPost bool, toAgent string) []string {
	out := []string{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		for _, n := range out {
			if n == name {
				return
			}
		}
		out = append(out, name)
	}
	if agentPost {
		if r.self != "" {
			own := regexp.MustCompile(`(?:^|[^A-Za-z0-9_.-])@` + regexp.QuoteMeta(r.self) + `-([A-Za-z0-9_-]+)`)
			for _, m := range own.FindAllStringSubmatch(raw, -1) {
				add(m[1])
			}
		}
	} else {
		for _, n := range ParseMentions(r.rewriteOwnAliases(raw)) {
			add(n)
		}
	}
	add(toAgent)
	return out
}

// stripRemoteToken removes the "[reply_to=nick#N]" token from text and
// returns the token ("nick#N", "" when absent).
func stripRemoteToken(text string) (string, string) {
	m := remoteTokenRE.FindStringSubmatch(text)
	if m == nil {
		return text, ""
	}
	clean := strings.TrimSpace(remoteTokenRE.ReplaceAllString(text, ""))
	return clean, m[1] + "#" + m[2]
}

// rewriteOwnAliases turns "@<self>-<agent>" (how other processes address
// this process's agents) into "@<agent>" so the Room routes the mention.
func (r *LANRelay) rewriteOwnAliases(text string) string {
	if r.self == "" {
		return text
	}
	return strings.ReplaceAll(text, "@"+r.self+"-", "@")
}

// posted is the chained Room hook. Nothing is broadcast: a local post leaves
// the process only as the answer to a remote member - (1) the answer to a
// cross-process question (the token names the asker's node), (2) our agent's
// question to a remote member it addresses (the local token becomes ours),
// (3) an agent's words in a turn a remote member woke (back to that member).
// Anything else stays in the Room. Agent posts carry "<agent> "; the answer
// to a human goes to that human's inbox, the answer to an agent to its
// process's agent role (named with ToAgent).
func (r *LANRelay) posted(m Message) {
	if IsSystem(m) || r.Send == nil {
		return
	}
	// The wake context is read under the fleet lock only, before r.mu: the
	// fleet's own routing nests r.mu inside f.mu, never the other way round.
	target := r.fleet.remoteReplyTo(m.From)
	r.mu.Lock()
	if r.injected[m.ID] {
		r.mu.Unlock()
		return
	}
	if _, remote := r.members[m.From]; remote {
		// A remote member's post reached us through the LAN: one hop only.
		r.mu.Unlock()
		return
	}
	agent := m.From != Human && !r.humans[m.From]
	if r.localDM {
		// A seat's DM to a local seat is a Room post only (InboundLocal).
		r.localDM = false
		r.injected[m.ID] = true
		r.mu.Unlock()
		return
	}
	if agent && r.explicit[m.From] != "" && (target == "" || r.members[target] == "" || r.members[target] == r.explicit[m.From]) {
		// The agent already answered that member itself (a DM under its own
		// identity): its Room words are not repeated to it.
		delete(r.explicit, m.From)
		r.mu.Unlock()
		return
	}
	text := m.Text
	if m.Card != nil {
		// A text-only surface gets the card's one line after the post; the
		// structured card stays in the Room log (card.go).
		text = strings.TrimSpace(text + "\n" + m.Card.Flatten())
	}
	if agent {
		// The agent prefix is the speaker's seat id (its LAN identity): the
		// peer's Room names it back on the reply (ToAgent), which resolves
		// through the same ids, and its humans read the id they address.
		text = "<" + r.fleet.SeatID(m.From) + "> " + text
	}
	var to LANTarget
	switch {
	case m.InReplyTo != 0:
		if origin, ok := r.origins[m.InReplyTo]; ok {
			delete(r.origins, m.InReplyTo)
			text += " [reply_to=" + origin + "]"
			if ask, known := r.askers[origin]; known {
				to = LANTarget{Node: ask.node, Role: ask.role, Agent: ask.agent}
			}
		}
	case agent:
		// Our agent's question to a remote peer: the token names us, and an
		// answer carrying it is routed to the local question it answers.
		if member, ok := r.addressedMember(text); ok {
			if token := localTokenRE.FindStringSubmatch(text); token != nil && r.self != "" {
				text = strings.Replace(text, token[0], "[reply_to="+r.self+"#"+token[1]+"]", 1)
				if n, err := strconv.ParseInt(token[1], 10, 64); err == nil {
					r.pending[r.self+"#"+token[1]] = n
				}
			}
			to = LANTarget{Node: r.members[member], Role: r.roleOf(member), Agent: r.agentOf(member)}
		}
	}
	if to.Node == "" && target != "" {
		if node := r.members[target]; node != "" {
			to = LANTarget{Node: node, Role: r.roleOf(target), Agent: r.agentOf(target)}
		}
	}
	// A remote member is addressed on the wire by its slash-free alias
	// ("@nick-agent"): the Room's mention parser stops at "/".
	for member := range r.members {
		text = strings.ReplaceAll(text, "@"+member, "@"+MentionAlias(member))
	}
	if to.Node == "" {
		r.mu.Unlock() // nothing to send: the post stays in the Room
		return
	}
	if agent {
		to.FromAgent = m.From
	}
	send := r.Send
	r.sent++
	r.mu.Unlock()
	_ = send(context.Background(), to, text, agent)
}

// NoteExplicitReply records that local agent wrote a LAN DM itself to node
// during its current wake (the hub's onAgentSent hook): the relay then keeps
// its Room words from repeating the answer to that node.
func (r *LANRelay) NoteExplicitReply(agent, node string) {
	r.mu.Lock()
	r.explicit[agent] = node
	r.mu.Unlock()
}

// InboundLocal routes a seat's DM to another seat of THIS process into the
// Room: a post from the sender's Room name that addresses the target (the
// Room wakes it; its answer is a Room reply the sender, a member, sees). The
// post never leaves the process, whatever remote member woke the sender.
func (r *LANRelay) InboundLocal(from, toAgent, text string) (Message, error) {
	from, toAgent, text = strings.TrimSpace(from), strings.TrimSpace(toAgent), strings.TrimSpace(text)
	if from == "" || toAgent == "" || text == "" {
		return Message{}, fmt.Errorf("peers: local DM needs a sender, an agent and text")
	}
	r.mu.Lock()
	r.localDM = true
	r.mu.Unlock()
	msg, err := r.fleet.room.Append(Message{From: from, Kind: KindPost, Text: text, Mentions: []string{toAgent}})
	if err != nil {
		r.mu.Lock()
		r.localDM = false
		r.mu.Unlock()
		return Message{}, err
	}
	return msg, nil
}

// roleOf is the LAN role an answer to member goes to: a human's inbox for a
// remote human, the agent role (the peer's Room) for a remote agent.
func (r *LANRelay) roleOf(member string) string {
	if r.humans[member] {
		return RoleHuman
	}
	return RoleAgent
}

// agentOf is the agent within the remote process that member names ("" for a
// remote human): rides as Message.ToAgent so the peer's Room routes to it.
func (r *LANRelay) agentOf(member string) string {
	if r.humans[member] {
		return ""
	}
	if name := r.agentIDs[member]; name != "" {
		return name
	}
	if i := strings.Index(member, RemoteSep); i >= 0 {
		return member[i+len(RemoteSep):]
	}
	return ""
}

// addressedMember is the remote member a text addresses - "@nick/agent" or
// the alias "@nick-agent" - the first one. Callers hold r.mu.
func (r *LANRelay) addressedMember(text string) (string, bool) {
	for _, n := range ParseMentions(text) {
		if m := r.memberOfAlias(n); m != "" {
			return m, true
		}
	}
	for member := range r.members {
		if hasMention(text, "@"+member) {
			return member, true
		}
	}
	return "", false
}

// hasMention reports whether text carries "@"+name as a whole word (the
// Room's mention characters on either side would make it another name).
func hasMention(text, token string) bool {
	for i := 0; ; {
		j := strings.Index(text[i:], token)
		if j < 0 {
			return false
		}
		i += j
		if (i == 0 || !isMentionByte(text[i-1])) && (i+len(token) == len(text) || !isMentionByte(text[i+len(token)])) {
			return true
		}
		i += len(token)
	}
}

func isMentionByte(b byte) bool {
	return b == '-' || b == '_' || b == '.' || b == RemoteSep[0] ||
		(b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// localTokenRE finds the Room's own reply token in a question ("[reply_to=N]").
var localTokenRE = regexp.MustCompile(`\[reply_to=(\d+)\]`)

// RemoteMembers lists the remote members the Room has seen ("nick/agent",
// "nick/role"), for the roster after the local agents; nil without a relay.
func (f *Fleet) RemoteMembers() []string {
	if r := f.lan.Load(); r != nil {
		return r.Members()
	}
	return nil
}

// Members lists the remote members seen (sorted by first mention order is not
// kept; the host shows them after the local roster).
func (r *LANRelay) Members() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.members))
	for n := range r.members {
		out = append(out, n)
	}
	return out
}

// AddressOf maps a mention name to the member it addresses ("" for none).
func (r *LANRelay) AddressOf(mention string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.members[mention]; ok {
		return mention
	}
	return r.memberOfAlias(mention)
}
