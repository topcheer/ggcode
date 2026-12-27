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
}

// RoomAgent is one roster row as IM shows it (name, role, status word).
type RoomAgent struct {
	Name   string
	Role   string
	Status string
}

// RoomHuman is the Room member name of the human (the fleet's peers.Human);
// posts from it are never relayed to IM - the human wrote them.
const RoomHuman = "human"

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
	batch     []string
	timer     *time.Timer
	closed    bool
	// questions maps a relayed question's reply token to the agent that
	// asked it, so a token reply without a mention still reaches the asker.
	questions map[int64]string
}

// roomApproval is one open approval of an agent, numbered by its position.
type roomApproval struct {
	agent, id, toolName, input string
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
// them; everything else is the caller's slash dispatch.
func (r *RoomRelay) HandleSlash(text string) bool {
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
		r.say(mentionAllText(r.bridge.Agents(), arg), "")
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
		fmt.Fprintf(&b, "- %s · %s · %s\n", a.Name, a.Role, a.Status)
	}
	return strings.TrimRight(b.String(), "\n")
}

// mentionAllText prefixes every non-Room agent's @name to text.
func mentionAllText(agents []RoomAgent, text string) string {
	var names []string
	for _, a := range agents {
		if a.Role == "room" {
			continue
		}
		names = append(names, "@"+a.Name)
	}
	if len(names) == 0 {
		return text
	}
	return strings.Join(names, " ") + " " + text
}

// HandleInbound routes one human IM message the way the Room composer would
// and reports whether it was taken (then the caller must not run its legacy
// approval / prompt paths): a numbered approval reply answers that agent's
// approval; a reply carrying a question's token is posted as the answer;
// anything else becomes the human's Room post. Slash and shell commands are
// the caller's. The text is echoed to the other bound adapters only, like the
// local prompt echo, so the chat it came from never sees it twice.
func (r *RoomRelay) HandleInbound(ctx context.Context, msg InboundMessage) bool {
	if r == nil || r.bridge == nil {
		return false
	}
	text := strings.TrimSpace(msg.Text)
	if text == "" && len(msg.Attachments) == 0 {
		return false
	}
	r.mu.Lock()
	pending := len(r.approvals)
	r.mu.Unlock()
	if pending > 0 {
		if rp, ok := ParseRoomApprovalReply(text, pending); ok {
			r.resolveApproval(rp)
			return true
		}
	}
	if body, token, ok := cutReplyToken(text); ok {
		r.reply(body, token, msg.Envelope.Adapter)
		return true
	}
	r.say(BuildInboundText(msg), msg.Envelope.Adapter)
	return true
}

// say posts text as the human and echoes it to the other adapters.
func (r *RoomRelay) say(text, sourceAdapter string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	id, err := r.bridge.HumanSay(text)
	if err != nil {
		debug.Log("im", "room relay: human post failed: %v", err)
		_ = r.sink.EmitText(roomErrorText(r.lang, err))
		return
	}
	debug.Log("im", "room relay: human post %d (%d bytes)", id, len(text))
	r.sink.EmitUserTextExcept(text, sourceAdapter)
}

// reply posts the human's answer to question token: in_reply_to carries the
// token (the text had it stripped), and the asker is mentioned when the text
// does not name it, so the answer wakes it.
func (r *RoomRelay) reply(text string, token int64, sourceAdapter string) {
	r.mu.Lock()
	asker := r.questions[token]
	r.mu.Unlock()
	if asker != "" && !mentionsName(text, asker) {
		text = "@" + asker + " " + text
	}
	id, err := r.bridge.HumanReply(text, token)
	if err != nil {
		debug.Log("im", "room relay: human reply to %d failed: %v", token, err)
		_ = r.sink.EmitText(roomErrorText(r.lang, err))
		return
	}
	debug.Log("im", "room relay: human reply %d to question %d", id, token)
	r.sink.EmitUserTextExcept(text, sourceAdapter)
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
// once, like an urgent post; everything else batches into one digest.
func (r *RoomRelay) Post(p RoomPost) {
	if r == nil || r.sink == nil {
		return
	}
	text := strings.TrimSpace(p.Text)
	if p.From == RoomHuman || text == "" {
		return
	}
	question := p.InReplyTo == 0 && strings.Contains(text, replyTokenFormat)
	if question {
		if token, ok := replyTokenIn(text); ok && p.From != "" {
			r.rememberQuestion(token, p.From)
		}
	}
	r.enqueue(formatRoomLine(p, question), question || p.Urgent)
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

// formatRoomLine renders one Room message as the IM line.
func formatRoomLine(p RoomPost, question bool) string {
	if roomSystemKinds[p.Kind] || p.From == "system" {
		return "[room] " + p.Text
	}
	if p.From == "" {
		return p.Text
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
	return mark + p.Text
}

// enqueue adds line to the batch; urgent lines (and a full batch) flush now.
func (r *RoomRelay) enqueue(line string, urgent bool) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.batch = append(r.batch, line)
	if !urgent && len(r.batch) < roomRelayMaxBatch {
		if r.timer == nil {
			r.timer = time.AfterFunc(roomRelayFlushWindow, func() { safego.Run("im.roomRelay.flush", r.flush) })
		}
		r.mu.Unlock()
		return
	}
	batch := r.takeBatchLocked()
	r.mu.Unlock()
	r.emitBatch(batch)
}

// flush is the window timer's action: the batch goes out as it is.
func (r *RoomRelay) flush() {
	r.mu.Lock()
	batch := r.takeBatchLocked()
	r.mu.Unlock()
	r.emitBatch(batch)
}

// takeBatchLocked returns the batch and stops the timer; the caller holds mu.
func (r *RoomRelay) takeBatchLocked() []string {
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

func (r *RoomRelay) emitBatch(lines []string) {
	if len(lines) == 0 {
		return
	}
	_ = r.sink.EmitText(strings.Join(lines, "\n"))
}

// ApprovalRequested registers agent's approval id as the next numbered
// action and sends the prompt naming the agent.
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
	r.approvals = append(r.approvals, roomApproval{agent: agent, id: id, toolName: toolName, input: input})
	n := len(r.approvals)
	r.mu.Unlock()
	prompt := FormatRoomApprovalRequest(r.lang, RoomApprovalPrompt{
		Label: r.agentLabel(agent), Number: n, ToolName: toolName, RawArgs: input, Pending: r.PendingApprovals(),
	})
	_ = r.sink.EmitCriticalText(prompt)
	debug.Log("im", "room relay: approval #%d %s %s %s", n, agent, id, toolName)
}

// agentLabel is "name · role" for the roster, the bare name otherwise.
func (r *RoomRelay) agentLabel(agent string) string {
	if r.bridge != nil {
		for _, a := range r.bridge.Agents() {
			if a.Name == agent && a.Role != "" {
				return agent + " · " + a.Role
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
	if msg := FormatRoomApprovalResult(r.lang, agent, toolName, decision); msg != "" && r.sink != nil {
		_ = r.sink.EmitText(msg)
	}
}

// removeApproval drops the entry and reports whether it was pending.
func (r *RoomRelay) removeApproval(agent, id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, a := range r.approvals {
		if a.agent == agent && a.id == id {
			r.approvals = append(r.approvals[:i], r.approvals[i+1:]...)
			return true
		}
	}
	return false
}

// PendingApprovals lists the numbered approvals (the client's view).
func (r *RoomRelay) PendingApprovals() []RoomApprovalInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RoomApprovalInfo, 0, len(r.approvals))
	for i, a := range r.approvals {
		out = append(out, RoomApprovalInfo{Number: i + 1, Agent: a.agent, ToolName: a.toolName})
	}
	return out
}

// resolveApproval answers the numbered approval: the oldest one for a bare
// y / n / a, the named one for a number. The host's ApprovalResolved callback
// normally runs inside ResolveApproval (the shell resolves on its UI thread)
// and already removed the entry and reported the result; a host without the
// callback gets the result here.
func (r *RoomRelay) resolveApproval(rp RoomApprovalReply) {
	r.mu.Lock()
	if len(r.approvals) == 0 {
		r.mu.Unlock()
		return
	}
	idx := rp.Index - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(r.approvals) {
		n := len(r.approvals)
		r.mu.Unlock()
		_ = r.sink.EmitText(roomNoApprovalText(r.lang, rp.Index, n))
		return
	}
	ap := r.approvals[idx]
	r.mu.Unlock()
	if r.bridge == nil || !r.bridge.ResolveApproval(ap.agent, ap.id, rp.Decision) {
		if r.removeApproval(ap.agent, ap.id) {
			_ = r.sink.EmitText(roomExpiredApprovalText(r.lang, ap.agent))
		}
		return
	}
	if r.removeApproval(ap.agent, ap.id) {
		if msg := FormatRoomApprovalResult(r.lang, ap.agent, ap.toolName, rp.Decision); msg != "" {
			_ = r.sink.EmitText(msg)
		}
	}
}

// RoomApprovalReply is a parsed numbered approval reply.
type RoomApprovalReply struct {
	Index    int    // 1-based number of the approval; 0 = the oldest pending one
	Decision string // RoomDecisionAllow | RoomDecisionAlways | RoomDecisionDeny
}

// ParseRoomApprovalReply reads a reply to the numbered approvals: a number
// allows that approval ("1"), a decision word answers the oldest one ("y",
// "n", "a" - today's tokens), and both together name the decision of one
// approval in either order ("n 2", "2 always"). Any other word makes the text
// a plain message. A number must be within 1..pending.
func ParseRoomApprovalReply(text string, pending int) (RoomApprovalReply, bool) {
	var rp RoomApprovalReply
	for _, tok := range strings.Fields(strings.ToLower(strings.TrimSpace(text))) {
		if n, err := strconv.Atoi(tok); err == nil && strconv.Itoa(n) == tok {
			if n < 1 || n > pending {
				return RoomApprovalReply{}, false
			}
			rp.Index = n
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
	if rp.Index == 0 && rp.Decision == "" {
		return RoomApprovalReply{}, false
	}
	if rp.Decision == "" {
		rp.Decision = RoomDecisionAllow
	}
	return rp, true
}

// roomDecisionWord maps a reply token to a decision word.
func roomDecisionWord(tok string) (string, bool) {
	switch tok {
	case "y", "yes", "ok", "allow", "好", "好的", "允许", "同意", "确认":
		return RoomDecisionAllow, true
	case "a", "always", "总是允许", "总是", "始终允许":
		return RoomDecisionAlways, true
	case "n", "no", "nope", "deny", "拒绝", "取消", "不要":
		return RoomDecisionDeny, true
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

func roomExpiredApprovalText(lang ToolLanguage, agent string) string {
	if lang == ToolLangZhCN {
		return "⚠ " + agent + " 的这条审批已经不在等待了"
	}
	return "⚠ " + agent + "'s approval is no longer waiting"
}
