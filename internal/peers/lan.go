package peers

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// LAN relay of the Room (design §3.7, tasks.md #22).
//
// The LAN identity belongs to the process: one nick_role per process, as
// lanchat has today. The relay mirrors the Room to and from LAN chat with a
// plain-text wire format every existing chat client can read:
//
//	outbound human post   -> the text verbatim (the hub signs it as the
//	                         process human, "<nick> <role>")
//	outbound agent post   -> "<agent> text" (the hub sends it as the process
//	                         agent identity)
//	inbound agent message -> "<agent> text" names the remote agent; anything
//	                         else is a remote human's post
//
// Remote members appear in the Room as "nick/agent" (humans: "nick/role");
// the @mention of a remote agent is its slash-free alias "nick-agent".
// Replies ride the Room's reply token: a question sent out carries
// "[reply_to=<nick>#N]" (the asker's nick and its local question id) and the
// answer carries the same token back, so the asker's waiting peer_ask receives
// it exactly like a local answer.
//
// Only local posts are relayed (a post that came from the LAN is not sent
// back out), so the relay cannot loop; a remote peer's post reaches this
// process only (one hop).

// RemoteSep joins nick and agent / role in a remote member's name.
const RemoteSep = "/"

// remoteAgentRE matches an inbound agent post: "<agent> text".
var remoteAgentRE = regexp.MustCompile(`^<([a-z0-9][a-z0-9-]{0,31})> (.*)$`)

// remoteTokenRE finds the cross-process reply token in a LAN text.
var remoteTokenRE = regexp.MustCompile(`\[reply_to=([^\]\s]+)#(\d+)\]`)

// LANSender is the hub face the relay needs (lanchat.Hub satisfies it): one
// broadcast per Room item, as the process human or the process agent.
type LANSender interface {
	SendBroadcast(ctx context.Context, content string) error
	BroadcastAsAgent(ctx context.Context, content string) error
}

// LANRelay mirrors one fleet's Room to LAN chat and routes inbound LAN
// messages into the Room.
type LANRelay struct {
	fleet *Fleet
	mu    sync.Mutex
	// nick is this process's LAN nick (the asker half of a reply token).
	nick string
	// humans are the remote human members ("nick/role"): their posts route
	// like the local human's (bare -> Room agent, resets the guard).
	humans map[string]bool
	// members are every remote member ("nick/agent" and "nick/role") seen.
	members map[string]bool
	// injected are the Room ids of posts the relay itself made (not relayed).
	injected map[int64]bool
	// origins maps a local question id to the LAN token it came with (the
	// answering side): the answer carries that token back.
	origins map[int64]string
	// pending maps a LAN token ("nick#N") to the local question id it
	// answers (the asking side).
	pending map[string]int64
	// sent counts outbound items (tests).
	sent int
	// Send, when set, receives every outbound item: content and whether it
	// is an agent's post. nil disables the outbound side.
	Send func(ctx context.Context, content string, agent bool) error
	// Self is this process's nick (set by the host); empty keeps the
	// asker's half of a token empty (tests may set it).
	self string
}

// LAN returns the fleet's relay, creating it on first use and chaining it
// into the Room's post hook. The host sets Send and Nick afterwards.
func (f *Fleet) LAN() *LANRelay {
	f.mu.Lock()
	r := f.lan.Load()
	if r == nil {
		r = &LANRelay{fleet: f, humans: map[string]bool{}, members: map[string]bool{},
			injected: map[int64]bool{}, origins: map[int64]string{}, pending: map[string]int64{}}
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
// asker half of a reply token). A nil hub disables the outbound side.
func (r *LANRelay) SetSender(hub LANSender, nick string) {
	r.mu.Lock()
	r.self = nick
	if hub == nil {
		r.Send = nil
	} else {
		r.Send = func(c context.Context, content string, agent bool) error {
			if agent {
				return hub.BroadcastAsAgent(c, content)
			}
			return hub.SendBroadcast(c, content)
		}
	}
	r.mu.Unlock()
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
	if r.members[name] {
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
		if r.members[alias[:i]+RemoteSep+alias[i+1:]] {
			return alias[:i] + RemoteSep + alias[i+1:]
		}
	}
	return ""
}

// RemoteName is the Room name of a remote member.
func RemoteName(nick, who string) string { return nick + RemoteSep + who }

// MentionAlias is the @mention of a remote agent ("nick-agent").
func MentionAlias(member string) string { return strings.Replace(member, RemoteSep, "-", 1) }

// Inbound routes one LAN message into the Room. role is the sender's LAN role
// ("agent" for another process's agent), nick its nick. An agent message
// ("<agent> text") is posted as "nick/agent"; anything else is a remote
// human's post. The message is posted as the remote member (never relayed
// back out); the Room routes it like any post - a bare human post reaches
// the Room agent, an @mention wakes that agent (local names and remote
// aliases both).
func (r *LANRelay) Inbound(ctx context.Context, nick, role, content string) (Message, error) {
	nick = strings.TrimSpace(nick)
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
	// Other processes address our agents as "@<nick>-<agent>": the Room
	// routes the bare "@<agent>".
	text = r.rewriteOwnAliases(text)
	from := RemoteName(nick, "human")
	if role == "agent" {
		if m := remoteAgentRE.FindStringSubmatch(text); m != nil {
			from = RemoteName(nick, m[1])
			text = m[2]
		}
	}
	// Our own question relayed back (a peer that echoes): do not loop.
	if r.self != "" && strings.HasPrefix(from, r.self+RemoteSep) {
		return Message{}, nil
	}
	r.mu.Lock()
	r.members[from] = true
	if role != "agent" || strings.HasSuffix(from, RemoteSep+"human") {
		r.humans[from] = true
	}
	r.mu.Unlock()
	msg, err := r.fleet.room.Append(Message{From: from, Kind: KindPost, Text: text, InReplyTo: inReplyTo})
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
	return msg, nil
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

// posted is the chained Room hook: every local post (not injected, not
// remote) goes out once. Agent posts carry the agent's name; a question
// (a text with "[reply_to=N]") carries the cross-process token instead of
// the local id; an answer to a LAN question carries that question's token.
func (r *LANRelay) posted(m Message) {
	if IsSystem(m) || r.Send == nil {
		return
	}
	r.mu.Lock()
	if r.injected[m.ID] {
		r.mu.Unlock()
		return
	}
	if r.members[m.From] {
		// A remote member's post reached us through the LAN: one hop only.
		r.mu.Unlock()
		return
	}
	agent := m.From != Human && !r.humans[m.From]
	text := m.Text
	if agent {
		text = "<" + m.From + "> " + text
	}
	// A remote member is addressed on the wire by its slash-free alias
	// ("@nick-agent"): the Room's mention parser stops at "/".
	for member := range r.members {
		text = strings.ReplaceAll(text, "@"+member, "@"+MentionAlias(member))
	}
	if m.InReplyTo != 0 {
		if origin, ok := r.origins[m.InReplyTo]; ok {
			delete(r.origins, m.InReplyTo)
			text += " [reply_to=" + origin + "]"
		}
	} else if token := localTokenRE.FindStringSubmatch(text); token != nil && r.self != "" {
		// Our agent's question to a remote peer: the token names us, and an
		// answer carrying it is routed to the local question it answers.
		text = strings.Replace(text, token[0], "[reply_to="+r.self+"#"+token[1]+"]", 1)
		if n, err := strconv.ParseInt(token[1], 10, 64); err == nil {
			r.pending[r.self+"#"+token[1]] = n
		}
	}
	send := r.Send
	r.sent++
	r.mu.Unlock()
	_ = send(context.Background(), text, agent)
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
	if r.members[mention] {
		return mention
	}
	return r.memberOfAlias(mention)
}
