package peers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

// Questions and replies (peer-agents tasks.md #15, the peer_ask tool). A
// question is a Room post that carries its own message id as the reply token,
// so an answer can be matched to its asker even when it arrives after the
// asker stopped waiting:
//
//	alice: @bob does the build pass? [reply_to=57]     <- Ask (the id is the token)
//	bob:   @alice yes, go test ./... is green           <- Reply (in_reply_to = 57)
//
// Ask posts the question and waits; Reply (room_say with reply_to) posts the
// answer. The routing lives in Room.appendWith / routeLocked: a reply goes to
// the waiter of its token, and a reply whose token nobody waits for any more
// goes to Room.OnLateReply - the Fleet installs lateReply there, which posts
// "@asker 迟到的回复：..." so the asker still hears it.

// Bounds of an Ask wait (the peer_ask tool applies the same defaults).
const (
	DefaultAskTimeout = 120 * time.Second
	MaxAskTimeout     = 600 * time.Second
)

// replyTokenFormat is appended to a question so the peer can answer with
// room_say(reply_to = id). routeLocked recognises it to tell a question from
// a plain reply (the fallback path).
const replyTokenFormat = " [reply_to=%d]"

// AskOutcome is the result of Ask: the question as posted (its ID is the reply
// token every path returns it), the reply when one arrived in time, and how
// long Ask waited.
type AskOutcome struct {
	Question Message
	Reply    *Message
	Waited   time.Duration
}

// replyWaiter is one pending question.
type replyWaiter struct {
	id          int64 // the question's message id - the reply token
	asker, peer string
	ch          chan Message
	// gone carries why the awaited peer left the Room (MemberLeft): the Ask
	// returns it as an error instead of waiting for an answer nobody can give.
	gone chan string
}

// PostReply posts a reply from the given member to the message with id
// inReplyTo: the message carries that id as in_reply_to, so a waiting Ask
// receives it and a client can thread it under its question. An unknown id is
// refused.
func (r *Room) PostReply(from, text string, inReplyTo int64) (Message, error) {
	if !r.hasMessage(inReplyTo) {
		return Message{}, fmt.Errorf("peers: no message %d to reply to", inReplyTo)
	}
	return r.Append(Message{From: from, Kind: KindPost, Text: text, InReplyTo: inReplyTo})
}

// PostCard appends a post from the member that carries a card for the human
// (room_say with `card`, card.go). inReplyTo threads it under that message
// like PostReply (0 = a plain post); an unknown id is refused the same way.
func (r *Room) PostCard(from, text string, card *RoomCard, inReplyTo int64) (Message, error) {
	if inReplyTo != 0 && !r.hasMessage(inReplyTo) {
		return Message{}, fmt.Errorf("peers: no message %d to reply to", inReplyTo)
	}
	return r.Append(Message{From: from, Kind: KindPost, Text: text, Card: card, InReplyTo: inReplyTo})
}

// hasMessage reports whether the log holds a message with that id.
func (r *Room) hasMessage(id int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.msgs) - 1; i >= 0; i-- {
		if r.msgs[i].ID == id {
			return true
		}
	}
	return false
}

// SetOnLateReply installs the hook that receives a reply nobody waits for
// (nil removes it).
func (r *Room) SetOnLateReply(fn func(asker string, reply Message)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.OnLateReply = fn
}

// Ask posts text from from as a question to peer - a @mention that wakes it,
// followed by the reply token - and waits up to timeout for its reply: a
// message from peer whose in_reply_to is the question's id, or, from a peer
// that has not adopted reply_to, a plain post of peer that addresses the
// asker. The question is returned in every case; a ctx cancellation returns
// the ctx error with no reply, a timeout returns Reply nil (a reply that
// comes later reaches the asker through OnLateReply), and the peer leaving
// the Room (MemberLeft) returns an error naming it at once.
func (r *Room) Ask(ctx context.Context, from, peer, text string, timeout time.Duration) (AskOutcome, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	from, peer, text = strings.TrimSpace(from), strings.TrimSpace(peer), strings.TrimSpace(text)
	switch {
	case from == "" || peer == "":
		return AskOutcome{}, errors.New("peers: ask needs an asker and a peer")
	case text == "":
		return AskOutcome{}, errors.New("peers: ask needs a question")
	case peer == from:
		return AskOutcome{}, fmt.Errorf("peers: agent %q cannot ask itself", from)
	}
	if timeout <= 0 {
		timeout = DefaultAskTimeout
	}
	if timeout > MaxAskTimeout {
		timeout = MaxAskTimeout
	}
	w := &replyWaiter{asker: from, peer: peer, ch: make(chan Message, 1), gone: make(chan string, 1)}
	start := time.Now()
	// The mention the Room reads is the peer's seat id (what humans and models
	// see for it); a text that already addresses the peer - by any of its ids -
	// is left alone, routing resolves the mention back (ResolveSeat).
	mention := peer
	if r.SeatID != nil {
		mention = r.SeatID(peer)
	}
	q, err := r.appendWith(func(id int64) Message {
		w.id = id
		r.waiters = append(r.waiters, w)
		body := text
		if !r.addressed(Message{Text: text}, peer) {
			body = "@" + mention + " " + text
		}
		return Message{From: from, Kind: KindPost, Text: body + fmt.Sprintf(replyTokenFormat, id)}
	})
	if err != nil {
		r.dropWaiter(w.id)
		return AskOutcome{}, err
	}
	out := AskOutcome{Question: q}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case m := <-w.ch:
		out.Reply = &m
	case reason := <-w.gone:
		r.dropWaiter(q.ID)
		if out.Reply = drainReply(w); out.Reply == nil {
			return out, fmt.Errorf("peers: %s left the Room before answering (%s)", peer, reason)
		}
	case <-ctx.Done():
		r.dropWaiter(q.ID)
		if out.Reply = drainReply(w); out.Reply == nil {
			return out, ctx.Err()
		}
	case <-timer.C:
		r.dropWaiter(q.ID)
		out.Reply = drainReply(w)
	}
	out.Waited = time.Since(start)
	return out, nil
}

// routeLocked finds the waiter a message answers and removes it: an explicit
// reply (the message carries a question's id as in_reply_to) from the awaited
// peer, or - for a peer that has not adopted reply_to yet - a plain post of
// that peer which addresses its asker and is not a question itself. Without a
// waiter, a message carrying a token returns the asker of that token for the
// late-reply hook ("" when the token is unknown or the reply is the asker's
// own). System rows are never routed. A human's token reply is an answer
// whoever was asked (the human can answer on a peer's behalf): it resolves
// the pending ask, or, when nobody waits any more, reaches the asker through
// the late-reply hook. Other human messages are never routed.
func (r *Room) routeLocked(m Message) (w *replyWaiter, late string) {
	if IsSystem(m) {
		return nil, ""
	}
	if m.InReplyTo != 0 {
		for i, w := range r.waiters {
			if w.id != m.InReplyTo {
				continue
			}
			if w.peer == m.From || m.From == Human {
				r.waiters = append(r.waiters[:i], r.waiters[i+1:]...)
				return w, ""
			}
			break
		}
		if m.From == Human {
			// Only a reply to a question is routed: one threaded under a plain
			// post is an ordinary human message.
			if asker, ok := r.questionAskerLocked(m.InReplyTo); ok {
				return nil, asker
			}
			return nil, ""
		}
		return nil, r.askerOfLocked(m.InReplyTo, m.From)
	}
	if m.From == Human {
		return nil, ""
	}
	if strings.Contains(m.Text, "[reply_to=") {
		return nil, "" // a question is never the answer to another question
	}
	for i, w := range r.waiters {
		if w.peer == m.From && r.addressed(m, w.asker) {
			r.waiters = append(r.waiters[:i], r.waiters[i+1:]...)
			return w, ""
		}
	}
	return nil, ""
}

// QuestionAsker reports whether the message with id is a question (a post
// carrying its own reply token) and names its asker. The fleet routes a human's
// token reply by it: the ask delivers the answer (or the late-reply hook
// does), so it must not also wake the asker as a mention.
func (r *Room) QuestionAsker(id int64) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.questionAskerLocked(id)
}

// questionAskerLocked is QuestionAsker with r.mu held.
func (r *Room) questionAskerLocked(id int64) (string, bool) {
	for i := len(r.msgs) - 1; i >= 0; i-- {
		if m := r.msgs[i]; m.ID == id {
			return m.From, m.Kind == KindPost && strings.Contains(m.Text, "[reply_to=")
		}
	}
	return "", false
}

// askerOfLocked names the member who posted the message with id, "" when
// there is none or it is except (nobody needs a notice about their own reply).
func (r *Room) askerOfLocked(id int64, except string) string {
	for i := len(r.msgs) - 1; i >= 0; i-- {
		if m := r.msgs[i]; m.ID == id {
			if m.From != except {
				return m.From
			}
			return ""
		}
	}
	return ""
}

func (r *Room) dropWaiter(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, w := range r.waiters {
		if w.id == id {
			r.waiters = append(r.waiters[:i], r.waiters[i+1:]...)
			return
		}
	}
}

// MemberLeft ends every pending question whose awaited peer is member: the
// waiter receives the reason (the Ask returns it as an error) instead of
// sitting until its timeout with the peer gone. It returns how many asks
// ended. A reply that was already in flight still reaches its asker through
// OnLateReply: the question carries its token in the log.
func (r *Room) MemberLeft(member, reason string) int {
	r.mu.Lock()
	kept := r.waiters[:0]
	ended := 0
	for _, w := range r.waiters {
		if w.peer != member {
			kept = append(kept, w)
			continue
		}
		select {
		case w.gone <- reason:
		default:
		}
		ended++
	}
	r.waiters = kept
	r.mu.Unlock()
	return ended
}

// drainReply returns a reply that reached the waiter right as it stopped
// waiting: the router removed the waiter and delivered before dropWaiter ran.
func drainReply(w *replyWaiter) *Message {
	select {
	case m := <-w.ch:
		return &m
	default:
		return nil
	}
}

// Ask implements FleetAPI: the question goes through the conversation guard
// like every agent post, the asker and the peer must be roster agents (either
// named by its roster name or its seat id - ResolveSeat), and the late-reply
// hook is installed (idempotent) so a reply that comes after the wait still
// reaches the asker.
func (f *Fleet) Ask(ctx context.Context, agent, peer, text string, timeout time.Duration) (AskOutcome, error) {
	agent, peer = f.resolveName(agent), f.resolveName(peer)
	for _, name := range []string{agent, peer} {
		if _, ok := f.Agent(name); !ok {
			return AskOutcome{}, fmt.Errorf("peers: agent %q not found", name)
		}
	}
	if err := f.guardRefusal(agent); err != nil {
		return AskOutcome{}, err
	}
	f.room.SetOnLateReply(f.lateReply)
	return f.room.Ask(ctx, agent, peer, text, timeout)
}

// Reply implements FleetAPI: the agent's reply to the message inReplyTo goes
// through the conversation guard like every agent post.
func (f *Fleet) Reply(agent, text string, inReplyTo int64) (Message, error) {
	agent = f.resolveName(agent)
	if _, ok := f.Agent(agent); !ok {
		return Message{}, fmt.Errorf("peers: agent %q not found", agent)
	}
	if err := f.guardRefusal(agent); err != nil {
		return Message{}, err
	}
	f.markSaid(agent)
	return f.room.PostReply(agent, text, inReplyTo)
}

// guardRefusal is Say's refusal (fleet.go), shared by the question and reply
// paths so a tripped guard stops them the same way; the refused agent is
// remembered for /continue (Guard.NoteRefused).
func (f *Fleet) guardRefusal(agent string) error {
	if !f.guard.Tripped() {
		return nil
	}
	f.guard.NoteRefused(agent)
	return fmt.Errorf("%s", f.trf("guard: human input needed - the agents have been talking without doing anything for %d messages; post in the Room or /continue", f.guard.Streak()))
}

// lateReply is the Room's OnLateReply hook: it posts, as the replying agent,
// the notice that carries a reply nobody waits for to its asker - the asker
// is mentioned (woken) and the text says the reply is late.
func (f *Fleet) lateReply(asker string, reply Message) {
	if _, err := f.Say(reply.From, f.trf("@%s late reply: %s", f.SeatID(asker), reply.Text)); err != nil {
		debug.Log("peers", "late reply notice to %s from %s not posted: %v", asker, reply.From, err)
	}
}
