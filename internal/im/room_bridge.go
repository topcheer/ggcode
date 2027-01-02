package im

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// IM = Room (peer-agents US9, design §5 "IM"): a chat bound to a process that
// runs a fleet is the Room for the human. internal/im owns the behaviour - how
// a human message is routed, how approvals are numbered and answered, the
// name_role prefixes and the batching of Room posts - behind RoomBridge, the
// small surface a fleet host offers (cmd/ggcode adapts *peers.Fleet to it);
// nothing here imports the fleet or a front-end. The relay is installed on the
// Manager (SetRoom); with none installed (Manager.Room() == nil) every IM path
// is the legacy single-agent relay, unchanged.

// RoomBridge is what the Room host offers IM.
type RoomBridge interface {
	// HumanSay posts text to the Room as the human - the same path the Room
	// composer uses, so mentions wake agents - and returns the message id.
	HumanSay(text string) (int64, error)
	// HumanReply posts the human's answer to the question with id replyTo
	// (in_reply_to set, so clients thread it under the question); an unknown
	// id is an error.
	HumanReply(text string, replyTo int64) (int64, error)
	// Agents lists the roster for /agents (the host's order).
	Agents() []RoomAgent
	// ResolveApproval answers agent's open approval id with "allow", "always"
	// or "deny"; false when nothing of that agent waits any more.
	ResolveApproval(agent, id, decision string) bool
	// AgentForSession names the roster agent running sessionID (a seat that
	// loaded an old session); false when none does.
	AgentForSession(sessionID string) (string, bool)
}

// RoomAgent is one roster row as IM shows it (name, role, status word). Name
// is the key the bridge resolves the agent by (its roster name); ID, when
// set, is the name humans and models read for it (its seat id, the LAN
// identity) - every line the relay prints uses it.
type RoomAgent struct {
	Name   string
	ID     string
	Role   string
	Status string
}

// shown is the name a line prints for the agent: its id when it has one.
func (a RoomAgent) shown() string {
	if a.ID != "" {
		return a.ID
	}
	return a.Name
}

// RoomHuman is the Room member name of the human (the fleet's peers.Human);
// posts from it are never relayed to IM - the human wrote them.
const RoomHuman = "human"

// RoomHostName is the member name of the Room host (the fleet's peers.NameRoom):
// the one roster member /all never mentions, as in the TUI.
const RoomHostName = "room"

// RoomPost is one Room message handed to the relay (the host converts its own
// message type; Role feeds the name_role prefix, "" when unknown).
type RoomPost struct {
	ID        int64
	From      string
	Role      string
	Kind      string // post | assignment | declination | join | leave | notice
	Text      string
	Mentions  []string
	InReplyTo int64
	Urgent    bool
	// Images is how many image attachments the post carries: the IM line
	// shows one "[image]" marker per attachment (the files stay on the
	// host; the seats the post woke read them).
	Images int
}

// System row kinds of the Room: rendered as "[room] …", never prefixed.
var roomSystemKinds = map[string]bool{"join": true, "leave": true, "notice": true}

// Decision words of RoomBridge.ResolveApproval (the tui2 bridge's decision
// text uses the same three).
const (
	RoomDecisionAllow  = "allow"
	RoomDecisionAlways = "always"
	RoomDecisionDeny   = "deny"
)

// roomTextSink is the outbound surface the relay needs (*IMEmitter satisfies
// it); an interface keeps the relay testable with a recorder.
type roomTextSink interface {
	EmitText(text string) error
	EmitCriticalText(text string) error
	EmitUserTextExcept(text, excludeAdapter string)
}

// roomRelayFlushWindow is how long Room posts collect before one digest goes
// out - the round-summary shape of the single-agent relay. A question or an
// urgent post flushes at once. A package var so tests can shorten it.
var roomRelayFlushWindow = 1200 * time.Millisecond

// roomRelayMaxBatch flushes a batch that reached this many lines without
// waiting for the window.
const roomRelayMaxBatch = 12

// roomRelayQuestionMemory is how many recent questions the relay remembers
// (token -> asker) so the human's answer names the asker.
const roomRelayQuestionMemory = 64

// roomApprovalNumberWindow is how long after the last approval card went out a
// bare number ("1") is that card's answer. Later it is the human's message
// again: a "1" typed minutes into a conversation must not allow a pending
// command silently. A reply that names its decision ("n 2", "2 always") is
// unambiguous and never expires.
const roomApprovalNumberWindow = 120 * time.Second

// roomQuestionReplyWindow is how long after an agent asked @human a bare human
// message is that agent's answer rather than a post for the Room host.
const roomQuestionReplyWindow = 3 * time.Minute

// replyTokenFormat is the question marker the fleet appends to a peer_ask
// (peers.replyTokenFormat): " [reply_to=57]". The human answers with the same
// token to thread the reply under the question.
const replyTokenFormat = "[reply_to="

// RoomRelay is the IM side of "the bound chat is the Room".
type RoomRelay struct {
	bridge RoomBridge
	sink   roomTextSink
	lang   ToolLanguage

	mu        sync.Mutex
	approvals []roomApproval
	// nextNo is the number of the next approval card. Numbers are stable for
	// the relay session: a resolved card's number is never reused, so a reply
	// typed against the card the human still sees names the same approval.
	nextNo int
	// lastApprovalPromptAt is when the last approval card went out (zero
	// with nothing pending): a bare number is a reply only within
	// roomApprovalNumberWindow of it.
	lastApprovalPromptAt time.Time
	// lastAsk is the last agent post that mentioned @human (room_say carries
	// no reply token): a bare human message within
	// roomQuestionReplyWindow is its answer.
	lastAsk   roomQuestion
	batch     []roomLine
	timer     *time.Timer
	closed    bool
	questions map[int64]string
	// emitMu serializes the digests: it is taken before a batch leaves
	// r.batch and held through the emit, so a timer flush and a question
	// flush go out in the order they collected their batches and never
	// overtake each other.
	emitMu sync.Mutex
}

// roomQuestion is an agent's question to the human as the relay saw it: the
// asker, the post id and when it was relayed.
type roomQuestion struct {
	asker string
	id    int64
	at    time.Time
}

// roomApproval is one open approval of an agent, numbered by its card.
type roomApproval struct {
	no                         int
	agent, id, toolName, input string
}

// roomLine is one relayed Room message inside a digest. A critical line (a
// question or an urgent post) takes the digest out through
// EmitCriticalText; consecutive lines of one speaker stay on adjacent lines
// while a change of speaker gets a blank line.
type roomLine struct {
	text     string
	speaker  string
	critical bool
}

// RoomApprovalInfo is the client view of a pending approval (PendingApprovals).
type RoomApprovalInfo struct {
	Number   int
	Agent    string
	ToolName string
}

// NewRoomRelay returns the relay over bridge, emitting through sink in lang.
func NewRoomRelay(bridge RoomBridge, sink roomTextSink, lang ToolLanguage) *RoomRelay {
	return &RoomRelay{bridge: bridge, sink: sink, lang: lang, questions: map[int64]string{}}
}

// Close flushes what is batched and stops the window timer.
func (r *RoomRelay) Close() {
	if r == nil {
		return
	}
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.mu.Lock()
	batch := r.batch
	r.batch = nil
	r.closed = true
	r.stopTimerLocked()
	r.mu.Unlock()
	r.emitBatch(batch)
}

// HandleSlash takes the Room's own slash commands: /agents (the roster) and
// /all <text> (every agent mentioned). It reports whether text was one of
// them; everything else is the caller's slash dispatch. The chat the command
// came from is unknown here, so /all's post is not echoed anywhere; a caller
// that knows it uses HandleSlashFrom and the other bound adapters see the
// echo, as for any human post.
func (r *RoomRelay) HandleSlash(text string) bool {
	return r.HandleSlashFrom(text, "")
}

// HandleSlashFrom is HandleSlash with the adapter the command came from: the
// /all post is echoed to the other bound adapters only, never back into the
// chat that sent it.
func (r *RoomRelay) HandleSlashFrom(text, sourceAdapter string) bool {
	if r == nil || r.bridge == nil || r.sink == nil {
		return false
	}
	cmd, arg, _ := strings.Cut(strings.TrimSpace(text), " ")
	switch strings.ToLower(cmd) {
	case "/agents":
		_ = r.sink.EmitText(r.rosterText())
		return true
	case "/all":
		arg = strings.TrimSpace(arg)
		if arg == "" {
			if r.lang == ToolLangZhCN {
				_ = r.sink.EmitText("用法：/all <要告诉所有 agent 的内容>")
			} else {
				_ = r.sink.EmitText("Usage: /all <text for every agent>")
			}
			return true
		}
		r.say(mentionAllText(r.bridge.Agents(), arg), sourceAdapter, nil)
		return true
	}
	return false
}

// rosterText renders the roster for /agents.
func (r *RoomRelay) rosterText() string {
	agents := r.bridge.Agents()
	if len(agents) == 0 {
		if r.lang == ToolLangZhCN {
			return "没有 agent。"
		}
		return "No agents."
	}
	var b strings.Builder
	if r.lang == ToolLangZhCN {
		fmt.Fprintf(&b, "Agent（%d）：\n", len(agents))
	} else {
		fmt.Fprintf(&b, "Agents (%d):\n", len(agents))
	}
	for _, a := range agents {
		fmt.Fprintf(&b, "- %s · %s · %s\n", a.shown(), a.Role, a.Status)
	}
	return strings.TrimRight(b.String(), "\n")
}

// mentionAllText prefixes every agent's @id to text - the Room host aside,
// exactly the TUI's /all (a bare message reaches the host anyway, so mentioning
// it would only add a wake). The ids are what the Room resolves (seat ids).
// The host is matched by name: the fleet lists it with role "host", a roster
// may still say "room".
func mentionAllText(agents []RoomAgent, text string) string {
	var names []string
	for _, a := range agents {
		if isRoomHost(a) {
			continue
		}
		names = append(names, "@"+a.shown())
	}
	if len(names) == 0 {
		return text
	}
	return strings.Join(names, " ") + " " + text
}

// isRoomHost reports whether a roster row is the Room host.
func isRoomHost(a RoomAgent) bool {
	return a.Name == RoomHostName || a.Role == "room" || a.Role == "host"
}

// HandleInbound routes one human IM message the way the Room composer would
// and reports whether it was taken (then the caller must not run its legacy
// approval / prompt paths): an approval reply (a decision word, or a number
// within the prompt window) answers that approval; a reply carrying a
// question's token is posted as the answer; a bare message within
// roomQuestionReplyWindow of an agent's @human question is posted as that
// agent's answer; anything else becomes the human's Room post. Slash and
// shell commands are the caller's. The text is echoed to the other bound
// adapters only, like the local prompt echo, so the chat it came from never
// sees it twice.
func (r *RoomRelay) HandleInbound(ctx context.Context, msg InboundMessage) bool {
	if r == nil || r.bridge == nil {
		return false
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" && len(msg.Attachments) == 0 {
		return false
	}
	// The message's images become the post's attachments (the composer's
	// paste), and the chat learns what attached and what did not.
	att := r.attachImages(msg)
	for _, line := range att.notices {
		if r.sink != nil {
			_ = r.sink.EmitText(line)
		}
	}
	r.mu.Lock()
	pending := len(r.approvals)
	numberFresh := pending > 0 && time.Since(r.lastApprovalPromptAt) <= roomApprovalNumberWindow
	r.mu.Unlock()
	// A message that carries an image is never an approval answer: the
	// decision words with a photo attached are the human's post.
	if pending > 0 && len(att.images) == 0 {
		// The decision words (y / n / a, yes / no / always) always answer; a
		// bare number only within roomApprovalNumberWindow of the last card.
		// Anything else - "ok", "好的", a number typed later - is the
		// human's message, never a silent allow.
		if rp, ok := ParseRoomApprovalReply(text); ok && (!rp.BareNumber || numberFresh) {
			r.resolveApproval(rp)
			return true
		}
	}
	if body, token, ok := cutReplyToken(text); ok {
		r.reply(body, token, msg.Envelope.Adapter, att.images)
		return true
	}
	body := postText(msg, att.attached)
	if q, ok := r.recentAsker(); ok && !strings.HasPrefix(text, "/") && len(splitMentions(body)) == 0 {
		r.answer(q, body, msg.Envelope.Adapter, att.images)
		return true
	}
	// A chat that was bound to a session a Room agent now runs reaches that
	// agent: without this every such message went to the Room host, and the
	// old sessions' IM looked dead in Room mode (owner report 2026-12-29).
	// Only when the human named nobody.
	if msg.BoundSessionID != "" && len(splitMentions(body)) == 0 {
		if name, ok := r.bridge.AgentForSession(msg.BoundSessionID); ok && name != "" {
			body = "@" + name + " " + body
		}
	}
	r.say(body, msg.Envelope.Adapter, att.images)
	return true
}

// say posts text as the human - with the image attachments of an IM message
// (images, by path under the Room's attachments dir: the composer's paste) -
// and echoes it to the other bound adapters, the markers standing for the
// images, so the chat it came from never sees it twice. With the source
// unknown (sourceAdapter "") nothing is echoed rather than echoing into it.
func (r *RoomRelay) say(text, sourceAdapter string, images []string) {
	text = strings.TrimSpace(text)
	if text == "" && len(images) == 0 {
		return
	}
	echo := markerText(text, len(images))
	var (
		id  int64
		err error
	)
	switch ib, ok := r.bridge.(RoomImageBridge); {
	case len(images) > 0 && ok:
		id, err = ib.HumanSayImages(text, images)
	default:
		id, err = r.bridge.HumanSay(echo)
	}
	if err != nil {
		debug.Log("im", "room relay: human post failed: %v", err)
		if r.sink != nil {
			_ = r.sink.EmitText(roomErrorText(r.lang, err))
		}
		return
	}
	debug.Log("im", "room relay: human post %d (%d bytes, %d images)", id, len(text), len(images))
	if sourceAdapter != "" && r.sink != nil {
		r.sink.EmitUserTextExcept(echo, sourceAdapter)
	}
}

// answer routes the human's bare answer to the agent that asked @human: the
// post names the asker (a bare human post would reach the Room host instead),
// and the chat the answer came from is told where it went.
func (r *RoomRelay) answer(q roomQuestion, text, sourceAdapter string, images []string) {
	debug.Log("im", "room relay: bare answer routed to %s (question %d)", q.asker, q.id)
	r.say("@"+q.asker+" "+text, sourceAdapter, images)
	if r.sink != nil {
		_ = r.sink.EmitText(roomForwardedText(r.lang, q.asker))
	}
}

// reply posts the human's answer to question token: in_reply_to carries the
// token (the text had it stripped), and the asker is mentioned when the text
// does not name it, so the answer wakes it. The images ride along like say's.
func (r *RoomRelay) reply(text string, token int64, sourceAdapter string, images []string) {
	r.mu.Lock()
	asker := r.questions[token]
	r.mu.Unlock()
	if asker != "" && !mentionsName(text, asker) {
		text = "@" + asker + " " + text
	}
	echo := markerText(text, len(images))
	var (
		id  int64
		err error
	)
	switch ib, ok := r.bridge.(RoomImageBridge); {
	case len(images) > 0 && ok:
		id, err = ib.HumanReplyImages(text, images, token)
	default:
		id, err = r.bridge.HumanReply(echo, token)
	}
	if err != nil {
		debug.Log("im", "room relay: human reply to %d failed: %v", token, err)
		if r.sink != nil {
			_ = r.sink.EmitText(roomErrorText(r.lang, err))
		}
		return
	}
	debug.Log("im", "room relay: human reply %d to question %d", id, token)
	if r.sink != nil {
		r.sink.EmitUserTextExcept(echo, sourceAdapter)
	}
}

// cutReplyToken splits "… [reply_to=57]" off text: the body without the token,
// the token, and whether one was there.
func cutReplyToken(text string) (body string, token int64, ok bool) {
	i := strings.LastIndex(text, replyTokenFormat)
	if i < 0 {
		return text, 0, false
	}
	rest := text[i+len(replyTokenFormat):]
	end := strings.IndexByte(rest, ']')
	if end < 0 {
		return text, 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(rest[:end]), 10, 64)
	if err != nil || n <= 0 {
		return text, 0, false
	}
	body = strings.TrimSpace(text[:i] + text[i+len(replyTokenFormat)+end+1:])
	return body, n, true
}

// mentionsName reports whether text carries @name.
func mentionsName(text, name string) bool {
	for _, m := range splitMentions(text) {
		if strings.EqualFold(m, name) {
			return true
		}
	}
	return false
}

// splitMentions returns the @names of text without the @ (a word boundary
// before @, so mail@example.com is not a mention) - the fleet's rule.
func splitMentions(text string) []string {
	var out []string
	for i := 0; i < len(text); i++ {
		if text[i] != '@' {
			continue
		}
		if i > 0 && isMentionWordByte(text[i-1]) {
			continue
		}
		j := i + 1
		for j < len(text) && isMentionWordByte(text[j]) {
			j++
		}
		if j > i+1 {
			out = append(out, text[i+1:j])
		}
		i = j - 1
	}
	return out
}

func isMentionWordByte(b byte) bool {
	return b == '_' || b == '-' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// Post relays one Room message to IM: the human's posts are never echoed,
// system rows go as "[room] …", agent posts carry a name_role prefix. A
// question (a peer_ask carrying its reply token) is marked ❓ and flushed at
// once, like an urgent post; everything else batches into one digest. A post
// that mentions @human is remembered as that agent's question, so the bare
// answer goes back to it.
func (r *RoomRelay) Post(p RoomPost) {
	if r == nil || r.sink == nil {
		return
	}
	question := p.InReplyTo == 0 && strings.Contains(p.Text, replyTokenFormat)
	line := formatRoomLine(p, question)
	if p.From == RoomHuman || strings.TrimSpace(line) == "" {
		return
	}
	text := p.Text
	system := roomSystemKinds[p.Kind] || p.From == "system"
	if !system && p.From != "" && mentionsName(text, RoomHuman) {
		r.rememberQuestionAsk(roomQuestion{asker: p.From, id: p.ID, at: time.Now()})
	}
	if question {
		if token, ok := replyTokenIn(text); ok && p.From != "" {
			r.rememberQuestion(token, p.From)
		}
	}
	speaker := p.From
	if system {
		speaker = RoomHostName
	}
	r.enqueue(roomLine{text: line, speaker: speaker, critical: question || p.Urgent})
}

// Notice adds a "[room] …" row to the next digest (an agent's finished /
// failed status): batched like the other rows, never an echo of the human.
func (r *RoomRelay) Notice(text string) {
	if r == nil || r.sink == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	r.enqueue(roomLine{text: "[room] " + text, speaker: RoomHostName})
}

// replyTokenIn returns the question id a text's token carries.
func replyTokenIn(text string) (int64, bool) {
	_, token, ok := cutReplyToken(text)
	return token, ok
}

func (r *RoomRelay) rememberQuestion(token int64, asker string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.questions) >= roomRelayQuestionMemory {
		r.questions = map[int64]string{}
	}
	r.questions[token] = asker
}

// rememberQuestionAsk records the agent post that just mentioned @human as
// the question a bare human answer belongs to.
func (r *RoomRelay) rememberQuestionAsk(q roomQuestion) {
	r.mu.Lock()
	r.lastAsk = q
	r.mu.Unlock()
}

// recentAsker is the last @human question when it was relayed within
// roomQuestionReplyWindow.
func (r *RoomRelay) recentAsker() (roomQuestion, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastAsk.asker == "" || time.Since(r.lastAsk.at) > roomQuestionReplyWindow {
		return roomQuestion{}, false
	}
	return r.lastAsk, true
}

// formatRoomLine renders one Room message as the IM line.
func formatRoomLine(p RoomPost, question bool) string {
	if roomSystemKinds[p.Kind] || p.From == "system" {
		return "[room] " + markerText(p.Text, p.Images)
	}
	if p.From == "" {
		return markerText(p.Text, p.Images)
	}
	name := p.From
	if p.Role != "" {
		name += "_" + p.Role
	}
	mark := name + ": "
	switch {
	case question:
		mark = "❓ " + mark
	case p.InReplyTo != 0:
		mark = "↳ " + mark
	}
	return mark + markerText(p.Text, p.Images)
}

// enqueue adds line to the batch; critical lines (questions, urgent posts)
// and a full batch flush now.
func (r *RoomRelay) enqueue(line roomLine) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.batch = append(r.batch, line)
	if !line.critical && len(r.batch) < roomRelayMaxBatch {
		if r.timer == nil {
			r.timer = time.AfterFunc(roomRelayFlushWindow, func() { safego.Run("im.roomRelay.flush", r.flush) })
		}
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.flushNow()
}

// flush is the window timer's action: the batch goes out as it is.
func (r *RoomRelay) flush() {
	r.flushNow()
}

// flushNow emits the batch under emitMu, taken before the batch leaves
// r.batch: two flushes (the timer and a question) thus go out in the order
// they collected their batches and never overtake each other.
func (r *RoomRelay) flushNow() {
	r.emitMu.Lock()
	defer r.emitMu.Unlock()
	r.mu.Lock()
	batch := r.takeBatchLocked()
	r.mu.Unlock()
	r.emitBatch(batch)
}

// takeBatchLocked returns the batch and stops the timer; the caller holds mu.
func (r *RoomRelay) takeBatchLocked() []roomLine {
	r.stopTimerLocked()
	batch := r.batch
	r.batch = nil
	return batch
}

func (r *RoomRelay) stopTimerLocked() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
}

// emitBatch sends one digest: through EmitCriticalText when any of its lines
// is critical (a question or an urgent post then waits for buffer room instead
// of being dropped on a full one), through EmitText otherwise.
func (r *RoomRelay) emitBatch(lines []roomLine) {
	if len(lines) == 0 || r.sink == nil {
		return
	}
	text := joinRoomLines(lines)
	for _, l := range lines {
		if l.critical {
			_ = r.sink.EmitCriticalText(text)
			return
		}
	}
	_ = r.sink.EmitText(text)
}

// joinRoomLines renders a digest: a change of speaker gets a blank line,
// consecutive lines of one speaker stay on adjacent lines.
func joinRoomLines(lines []roomLine) string {
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			if l.speaker == lines[i-1].speaker {
				b.WriteByte('\n')
			} else {
				b.WriteString("\n\n")
			}
		}
		b.WriteString(l.text)
	}
	return b.String()
}

// ApprovalRequested registers agent's approval id as the next numbered
// action and sends the prompt naming the agent. The number is the card's for
// the whole relay session.
func (r *RoomRelay) ApprovalRequested(agent, id, toolName, input string) {
	if r == nil || r.sink == nil || strings.TrimSpace(id) == "" {
		return
	}
	r.mu.Lock()
	// A re-open of the same request (the dialog moved) is not a new number.
	for _, a := range r.approvals {
		if a.agent == agent && a.id == id {
			r.mu.Unlock()
			return
		}
	}
	r.nextNo++
	r.approvals = append(r.approvals, roomApproval{no: r.nextNo, agent: agent, id: id, toolName: toolName, input: input})
	no := r.nextNo
	r.lastApprovalPromptAt = time.Now()
	pending := r.pendingLocked()
	r.mu.Unlock()
	prompt := FormatRoomApprovalRequest(r.lang, RoomApprovalPrompt{
		Label: r.agentLabel(agent), Number: no, ToolName: toolName, RawArgs: input, Pending: pending,
	})
	_ = r.sink.EmitCriticalText(prompt)
	debug.Log("im", "room relay: approval #%d %s %s %s", no, agent, id, toolName)
}

// agentLabel is "id · role" for the roster (the agent's seat id when it has
// one - the name humans and models read), the bare name otherwise.
func (r *RoomRelay) agentLabel(agent string) string {
	if r.bridge != nil {
		for _, a := range r.bridge.Agents() {
			if a.Name == agent && a.Role != "" {
				return a.shown() + " · " + a.Role
			}
		}
	}
	return agent
}

// displayName is the name a line prints for agent (its seat id on the roster,
// the name as it came otherwise).
func (r *RoomRelay) displayName(agent string) string {
	if r.bridge != nil {
		for _, a := range r.bridge.Agents() {
			if a.Name == agent {
				return a.shown()
			}
		}
	}
	return agent
}

// ApprovalResolved drops agent's approval id and tells IM the outcome when
// the relay still held it (the reply path below removes it itself otherwise).
func (r *RoomRelay) ApprovalResolved(agent, id, toolName, decision string) {
	if r == nil {
		return
	}
	if !r.removeApproval(agent, id) {
		return
	}
	if msg := FormatRoomApprovalResult(r.lang, r.displayName(agent), toolName, decision); msg != "" && r.sink != nil {
		_ = r.sink.EmitText(msg)
	}
}

// removeApproval drops the entry and reports whether it was pending. With
// nothing left waiting the prompt window ends: a number typed from here on is
// not a reply.
func (r *RoomRelay) removeApproval(agent, id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, a := range r.approvals {
		if a.agent == agent && a.id == id {
			r.approvals = append(r.approvals[:i], r.approvals[i+1:]...)
			if len(r.approvals) == 0 {
				r.lastApprovalPromptAt = time.Time{}
			}
			return true
		}
	}
	return false
}

// PendingApprovals lists the numbered approvals (the client's view).
func (r *RoomRelay) PendingApprovals() []RoomApprovalInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pendingLocked()
}

// pendingLocked is PendingApprovals; the caller holds mu.
func (r *RoomRelay) pendingLocked() []RoomApprovalInfo {
	out := make([]RoomApprovalInfo, 0, len(r.approvals))
	for _, a := range r.approvals {
		out = append(out, RoomApprovalInfo{Number: a.no, Agent: a.agent, ToolName: a.toolName})
	}
	return out
}

// resolveApproval answers the numbered approval: the oldest one for a bare
// decision word, the live card with that number for a number. A number that
// names no live card gets the "no approval #N" line with the pending list -
// the text is never posted to the Room. The host's ApprovalResolved callback
// normally runs inside ResolveApproval (the shell resolves on its UI thread)
// and already removed the entry and reported the result; a host without the
// callback gets the result here.
func (r *RoomRelay) resolveApproval(rp RoomApprovalReply) {
	r.mu.Lock()
	if len(r.approvals) == 0 {
		r.mu.Unlock()
		return
	}
	ap := r.approvals[0]
	if rp.Number > 0 {
		i := r.approvalIndexLocked(rp.Number)
		if i < 0 {
			n := len(r.approvals)
			pending := r.pendingLocked()
			r.mu.Unlock()
			if r.sink != nil {
				_ = r.sink.EmitText(roomNoApprovalText(r.lang, rp.Number, n) + roomPendingSuffix(r.lang, pending))
			}
			return
		}
		ap = r.approvals[i]
	}
	r.mu.Unlock()
	if r.bridge == nil || !r.bridge.ResolveApproval(ap.agent, ap.id, rp.Decision) {
		if r.removeApproval(ap.agent, ap.id) {
			if r.sink != nil {
				_ = r.sink.EmitText(roomExpiredApprovalText(r.lang, ap.agent))
			}
		}
		return
	}
	if r.removeApproval(ap.agent, ap.id) {
		if msg := FormatRoomApprovalResult(r.lang, ap.agent, ap.toolName, rp.Decision); msg != "" && r.sink != nil {
			_ = r.sink.EmitText(msg)
		}
	}
}

// approvalIndexLocked is the position of the live card with number no (-1
// when none); the caller holds mu.
func (r *RoomRelay) approvalIndexLocked(no int) int {
	for i, a := range r.approvals {
		if a.no == no {
			return i
		}
	}
	return -1
}

// RoomApprovalReply is a parsed numbered approval reply.
type RoomApprovalReply struct {
	Number     int    // the card's number as the prompt shows it; 0 = the oldest pending one
	Decision   string // RoomDecisionAllow | RoomDecisionAlways | RoomDecisionDeny
	BareNumber bool   // the text was a bare number ("1"): a reply only within the prompt window
}

// ParseRoomApprovalReply reads a reply to the numbered approvals: a decision
// word answers the oldest one ("y", "n", "a" - the prompt's tokens - and
// their spelled-out "yes", "no", "always"), a number allows the approval with
// that number ("3"), and both together name the decision of one approval in
// either order ("n 3", "3 always"). Any other token makes the text a plain
// message: the words of a conversation ("ok", "好的") never answer a card.
// The number is not checked here - cards keep their numbers for the whole
// relay session, so the relay resolves it against the live cards.
func ParseRoomApprovalReply(text string) (RoomApprovalReply, bool) {
	var rp RoomApprovalReply
	for _, tok := range strings.Fields(strings.ToLower(strings.TrimSpace(text))) {
		if n, err := strconv.Atoi(tok); err == nil && strconv.Itoa(n) == tok {
			if n < 1 || rp.Number != 0 {
				return RoomApprovalReply{}, false
			}
			rp.Number = n
			continue
		}
		decision, ok := roomDecisionWord(tok)
		if !ok {
			return RoomApprovalReply{}, false
		}
		if rp.Decision != "" && rp.Decision != decision {
			return RoomApprovalReply{}, false
		}
		rp.Decision = decision
	}
	if rp.Number == 0 && rp.Decision == "" {
		return RoomApprovalReply{}, false
	}
	rp.BareNumber = rp.Number != 0 && rp.Decision == ""
	if rp.Decision == "" {
		rp.Decision = RoomDecisionAllow
	}
	return rp, true
}

// roomDecisionWord maps a reply token to a decision word: exactly the tokens
// the prompt names (y / a / n) and their spelled-out forms, nothing a
// conversation might contain.
func roomDecisionWord(tok string) (string, bool) {
	switch tok {
	case "y", "yes":
		return RoomDecisionAllow, true
	case "n", "no":
		return RoomDecisionDeny, true
	case "a", "always":
		return RoomDecisionAlways, true
	}
	return "", false
}

func roomErrorText(lang ToolLanguage, err error) string {
	if lang == ToolLangZhCN {
		return "⚠ 消息没有进入 Room：" + err.Error()
	}
	return "⚠ The message did not reach the Room: " + err.Error()
}

func roomNoApprovalText(lang ToolLanguage, asked, pending int) string {
	if lang == ToolLangZhCN {
		return fmt.Sprintf("⚠ 没有第 %d 个审批（当前 %d 个）", asked, pending)
	}
	return fmt.Sprintf("⚠ There is no approval #%d (%d pending)", asked, pending)
}

// roomPendingSuffix is the pending listing after the "no approval" line, in
// the card's own format (" · " between "#N agent" rows); "" with nothing
// pending.
func roomPendingSuffix(lang ToolLanguage, pending []RoomApprovalInfo) string {
	if len(pending) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteByte('\n')
	if lang == ToolLangZhCN {
		b.WriteString("待审批：")
	} else {
		b.WriteString("Pending: ")
	}
	for i, a := range pending {
		if i > 0 {
			b.WriteString(" · ")
		}
		fmt.Fprintf(&b, "#%d %s", a.Number, a.Agent)
	}
	return b.String()
}

func roomExpiredApprovalText(lang ToolLanguage, agent string) string {
	if lang == ToolLangZhCN {
		return "⚠ " + agent + " 的这条审批已经不在等待了"
	}
	return "⚠ " + agent + "'s approval is no longer waiting"
}

// roomForwardedText tells the chat where the human's bare answer went.
func roomForwardedText(lang ToolLanguage, asker string) string {
	if lang == ToolLangZhCN {
		return "↳ 已转给 " + asker
	}
	return "↳ Forwarded to " + asker
}
