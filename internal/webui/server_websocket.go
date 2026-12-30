package webui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/debug"
	imagepkg "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/safego"
)

// CheckOrigin 收紧(CSWSH 防护):同源放行;无 Origin 头(非浏览器客户端)放行;
// 代理感知同源——etunnel 等反代经 X-Forwarded-Host 还原公网 Host 后,Origin
// 与转发头匹配即视为同源;携带有效 query token 的跨源放行(纵深防御,攻击页
// 无法伪造 token);其余跨源拒绝。
func (s *Server) wsUpgrader() websocket.Upgrader {
	return websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			u, err := url.Parse(origin)
			if err != nil || u.Host == "" {
				return false
			}
			if u.Host == r.Host {
				return true
			}
			// 反代链只透传 X-Forwarded-Host(不回写 Host)时,与其匹配即同源
			if u.Host == r.Header.Get("X-Forwarded-Host") {
				return true
			}
			return s.authToken != "" && authTokenMatches(r.URL.Query().Get("token"), s.authToken)
		},
	}
}

func (s *Server) handleChatHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var msgs []provider.Message
	switch {
	case s.chatBridge != nil:
		msgs = s.chatBridge.Messages()
	case s.agent != nil:
		s.agentMu.Lock()
		msgs = s.agent.Messages()
		s.agentMu.Unlock()
	default:
		writeJSON(w, []interface{}{})
		return
	}

	type contentBlock struct {
		Type        string          `json:"type"`
		Text        string          `json:"text,omitempty"`
		Reasoning   string          `json:"reasoning,omitempty"`
		ToolName    string          `json:"tool_name,omitempty"`
		ToolID      string          `json:"tool_id,omitempty"`
		Input       json.RawMessage `json:"input,omitempty"`
		DisplayName string          `json:"display_name,omitempty"`
		Detail      string          `json:"detail,omitempty"`
		Output      string          `json:"output,omitempty"`
		IsError     bool            `json:"is_error,omitempty"`
		Summary     string          `json:"summary,omitempty"`
		Payload     string          `json:"payload,omitempty"`
		PayloadMode string          `json:"payload_mode,omitempty"`
	}
	type message struct {
		Role    string         `json:"role"`
		Content []contentBlock `json:"content"`
	}
	// Tool results live in the message AFTER the one that issued the call
	// (user role in the provider format), so remember every call's input by
	// id first: the result presentation needs the args, the browser attaches
	// the result by id.
	inputByID := make(map[string]string)
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == "tool_use" && b.ToolID != "" {
				inputByID[b.ToolID] = string(b.Input)
			}
		}
	}
	result := make([]message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		blocks := make([]contentBlock, 0, len(m.Content))
		for _, b := range m.Content {
			blk := contentBlock{
				Type:     b.Type,
				Text:     b.Text,
				ToolName: b.ToolName,
				ToolID:   b.ToolID,
				Input:    b.Input,
				Output:   b.Output,
				IsError:  b.IsError,
			}
			if b.Type == "thinking" || b.Type == "redacted_thinking" {
				blk.Reasoning = b.ReasoningContent
			}
			switch b.Type {
			case "tool_use":
				blk.DisplayName, blk.Detail = toolCallDisplay(b.ToolName, string(b.Input)).nameAndDetail()
			case "tool_result":
				blk.Output = stripSpotlightWrapper(b.Output)
				blk.DisplayName, blk.Detail, blk.Summary, blk.Payload, blk.PayloadMode = toolResultDisplay(
					b.ToolName, inputByID[b.ToolID], blk.Output, b.IsError).resultFields()
			}
			blocks = append(blocks, blk)
		}
		result = append(result, message{Role: m.Role, Content: blocks})
	}
	writeJSON(w, result)
}

func (s *Server) handleChatWS(w http.ResponseWriter, r *http.Request) {
	if s.chatBridge == nil && s.agent == nil {
		http.Error(w, "agent not available", http.StatusServiceUnavailable)
		return
	}
	up := s.wsUpgrader()
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		debug.Log("webui", "ws upgrade error: %v", err)
		return
	}
	defer conn.Close()

	pingDone := s.startPingLoop(conn)
	defer close(pingDone)

	out := newWSOutbound(wsWriteBuffer)
	writeDone := s.startWriteLoop(conn, out)
	// 队列事件 sink 注册:断开时注销(快照在 send 定义后推送)
	unregisterQueue := s.registerQueueSink(out)
	defer unregisterQueue()
	// #11: fleet frames ride on this socket - live events through the
	// connection's sink (registered before the replay so nothing is missed
	// in between; the client dedupes by cursor), the (re)connect replay after
	// the client's cursor below. No fleet source: a no-op, as before.
	unregisterFleet := s.registerFleetSink(out)
	defer unregisterFleet()

	// 所有出站发送都经 out:send 非阻塞满则丢;sendTerminal/队列事件等待缓冲区。
	// 发布方(InteractionHub 回调、队列事件 goroutine)在断开后仍可能在途,
	// out 的数据通道永不关闭,所以迟到的发送只丢弃、不会 panic 在发布方 goroutine。
	send := out.send

	deltaDrops := int64(0)
	// 连接建立先推一次队列全量快照(重连/切会话后同步)
	send(s.queueSnapshotMsg())
	// 5b2b: 再回放一次 subagent/teammate 快照,重连/刷新后 agent 面板不丢失。
	// 复用现有 subagent_delta/done 契约;未注入快照面(其他宿主/测试)不发帧,
	// 实时事件仍走下面的订阅路径,行为不变。
	for _, frame := range s.connectAgentSnapshotFrames() {
		send(frame)
	}
	// #11: the fleet replay after the client's last cursor (`cursor` query
	// parameter). A page can be hundreds of frames, far beyond the write
	// buffer, so each one waits for space instead of being dropped.
	for _, frame := range s.connectFleetFrames(r.URL.Query().Get("cursor")) {
		if !out.sendWait(frame, 5*time.Second) {
			debug.Log("webui", "ws write channel unavailable (closed or full for 5s), fleet replay cut short")
			break
		}
	}
	sendTerminal := func(msg map[string]interface{}) {
		if msg["type"] == "done" && deltaDrops > 0 {
			msg["dropped_deltas"] = deltaDrops
			deltaDrops = 0
		}
		if !out.sendWait(msg, 5*time.Second) {
			debug.Log("webui", "ws write channel unavailable (closed or full for 5s), dropped TERMINAL message %v", msg["type"])
		}
	}
	routeEvent := func(event provider.StreamEvent) {
		m := streamEventToJSON(event)

		if m == nil {
			return
		}
		switch m["type"] {
		case "text_delta", "tool_call_chunk":
			if !out.trySend(m) {
				atomic.AddInt64(&deltaDrops, 1)
				debug.Log("webui", "ws write channel full, dropping delta")
			}
		default:
			sendTerminal(m)
		}
	}

	var unsub func()
	if s.chatBridge != nil {
		unsub = s.chatBridge.Subscribe(func(event provider.StreamEvent) {
			routeEvent(event)
		})

	}

	// #5865: ask-type gates must be answerable from the browser. Replay what
	// is already pending (a tab opened mid-approval) and stream the rest.
	var unsubInteractions func()
	if ib, ok := s.chatBridge.(InteractionBridge); ok {
		for _, ev := range ib.PendingInteractions() {
			send(ev)
		}
		unsubInteractions = ib.SubscribeInteractions(func(ev InteractionEvent) {
			send(ev)
		})
	}

	for {
		_, msgBytes, err := conn.ReadMessage()
		if err != nil {

			if unsub != nil {
				unsub()
			}
			if unsubInteractions != nil {
				unsubInteractions()
			}
			out.close()
			<-writeDone
			return
		}

		// Interaction responses bypass the user_message parser: they answer
		// a pending gate rather than start a new turn.
		if resp, isResp := parseInteractionResponse(msgBytes); isResp {
			ib, ok := s.chatBridge.(InteractionBridge)
			if ok && ib.RespondInteraction(resp) {
				ack := map[string]interface{}{"type": "interaction_ack", "id": resp.ID}
				if resp.Agent != "" {
					ack["agent"] = resp.Agent // #20: the answer names the card's agent
				}
				send(ack)
			} else {
				send(map[string]interface{}{"type": "error", "error": fmt.Sprintf("no pending interaction %q (already resolved or unknown)", resp.ID)})
			}
			continue
		}

		// Fleet actions (room_post / fleet_focus and the console actions of
		// server_websocket_fleet_actions.go) address the roster and are answered
		// here; anything else is a user message.
		if s.handleFleetAction(msgBytes, send) {
			continue
		}

		msg, errMsg := parseUserMessage(msgBytes)
		if errMsg != "" {
			send(map[string]interface{}{"type": "error", "error": errMsg})
			continue
		}

		content := buildUserContent(msg, send)

		// A per-agent prompt (the fleet console's agent view, #20: user_message
		// with an agent) goes straight to that agent and never through the
		// host's chat bridge, which carries the home agent's turn only. Text and
		// files travel (folded like the bridge does); images need the Room.
		if agent := strings.TrimSpace(msg.Agent); agent != "" {
			if len(msg.Images) > 0 {
				send(map[string]interface{}{"type": "error", "agent": agent, "error": "images cannot be sent to a single agent; post them in the Room"})
				continue
			}
			if err := s.fleetPrompt(agent, extractText(content)); err != nil {
				send(map[string]interface{}{"type": "error", "agent": agent, "error": err.Error()})
				continue
			}
			send(userAck(msg))
			continue
		}

		if s.chatBridge != nil {
			s.chatBridge.SendUserMessage(content)
		} else {
			if !s.runAgentMessage(r.Context(), conn, content, send) {
				continue
			}
		}

		send(userAck(msg))
	}
}

// wsUserMessage 浏览器上行消息(仅 user_message 类型)。Agent 是 fleet 控制台
// (#20)的面板范围:带 agent 的消息直接送给该 agent(不经 chatBridge),空为今天的单 agent 聊天。
type wsUserMessage struct {
	Type   string `json:"type"`
	Text   string `json:"text"`
	Agent  string `json:"agent,omitempty"`
	Images []struct {
		MIME string `json:"mime"`
		Data string `json:"data"`
	} `json:"images"`
	Files []struct {
		Name string `json:"name"`
		MIME string `json:"mime"`
		Data string `json:"data"`
	} `json:"files"`
}

const (
	wsReadTimeout  = 90 * time.Second
	wsPingInterval = 30 * time.Second
)

// startPingLoop 读超时+pong 续期+服务端保活 ping;返回关闭信号由调用方收尾。
func (s *Server) startPingLoop(conn *websocket.Conn) chan struct{} {
	conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
		return nil
	})
	pingDone := make(chan struct{})
	safego.Go("webui.ws.pingLoop", func() {
		ticker := time.NewTicker(wsPingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)); err != nil {
					return
				}
			case <-pingDone:
				return
			}
		}
	})
	return pingDone
}

// wsWriteBuffer 是单条 WS 连接的出站缓冲深度(增量事件满则丢,终止性事件等待)。
const wsWriteBuffer = 64

// wsOutbound 是一条 WS 连接的出站通道。数据通道 ch 永不关闭,退出由 done 驱动:
// 发送方不止 handler 自己——InteractionHub 在锁内拷贝订阅回调后在锁外逐个调用,
// EmitQueueEvent 为每个 sink 起独立 goroutine 等待缓冲区——断开路径(unsub → 关闭)
// 之后仍可能有在途发送。此前 close(writeCh) 让这些迟到的 `writeCh <- msg` 在
// 发布方 goroutine 上 panic(send on closed channel;发布方是 TUI Update 循环 /
// IM bridge,不在 safego 内,进程直接崩溃)。等待缓冲区的发送同时监听 done,
// 断开后立即返回而不是等满超时。
type wsOutbound struct {
	ch   chan interface{}
	done chan struct{}
	once sync.Once
}

func newWSOutbound(buf int) *wsOutbound {
	return &wsOutbound{ch: make(chan interface{}, buf), done: make(chan struct{})}
}

// send 非阻塞投递:缓冲区满或连接已关闭则丢弃(前端有快照/重连兜底)。
func (o *wsOutbound) send(msg interface{}) {
	if !o.trySend(msg) {
		debug.Log("webui", "ws write channel full or closed, dropping message")
	}
}

// closed 报告出站是否已关闭(之后任何发送都只丢弃)。
func (o *wsOutbound) closed() bool {
	select {
	case <-o.done:
		return true
	default:
		return false
	}
}

// trySend 非阻塞投递并报告是否入队(增量事件按此计丢帧);连接已关闭则不投递。
func (o *wsOutbound) trySend(msg interface{}) bool {
	if o.closed() {
		return false
	}
	select {
	case o.ch <- msg:
		return true
	case <-o.done:
		return false
	default:
		return false
	}
}

// sendWait 最多等待 timeout 让出缓冲区(终止性消息 / 队列事件不可丢);
// 连接已关闭或等待超时返回 false。
func (o *wsOutbound) sendWait(msg interface{}, timeout time.Duration) bool {
	if o.closed() {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case o.ch <- msg:
		return true
	case <-o.done:
		return false
	case <-timer.C:
		return false
	}
}

// close 标记出站关闭:唤醒写泵与等待缓冲区的发送方;可重复调用。
func (o *wsOutbound) close() {
	o.once.Do(func() { close(o.done) })
}

// startWriteLoop 单写者泵;调用方 out.close() 后等 writeDone 退出。
// 数据通道永不关闭(多发送方),退出由 done 驱动。
func (s *Server) startWriteLoop(conn *websocket.Conn, out *wsOutbound) chan struct{} {
	writeDone := make(chan struct{})
	safego.Go("webui.ws.writeLoop", func() {
		defer close(writeDone)
		for {
			select {
			case msg := <-out.ch:
				if err := conn.WriteJSON(msg); err != nil {
					debug.Log("webui", "ws write error: %v", err)
					return
				}
			case <-out.done:
				return
			}
		}
	})
	return writeDone
}

// parseUserMessage 反序列化+类型/非空校验;错误文案原样回给前端。
func parseUserMessage(msgBytes []byte) (*wsUserMessage, string) {
	var msg wsUserMessage
	if err := json.Unmarshal(msgBytes, &msg); err != nil {
		return nil, "invalid message format"
	}
	if msg.Type != "user_message" {
		return nil, "expected user_message"
	}
	if msg.Text == "" && len(msg.Images) == 0 && len(msg.Files) == 0 {
		return nil, "message must contain text, images, or files"
	}
	return &msg, ""
}

// buildUserContent 组装 ContentBlock(text/图片/文件);单个文件解码失败
// 发错误后继续处理其余文件(原 continue 在文件循环内的语义)。
func buildUserContent(msg *wsUserMessage, send func(interface{})) []provider.ContentBlock {
	content := []provider.ContentBlock{}
	if msg.Text != "" {
		content = append(content, provider.TextBlock(msg.Text))
	}
	for _, img := range msg.Images {
		if img.MIME == "" || img.Data == "" {
			continue
		}
		// Model-bound copy: long edge capped, JPEG (see image.FitForModel).
		mime, data := imagepkg.FitForModelBase64(img.MIME, img.Data)
		content = append(content, provider.ImageBlock(mime, data))
	}
	for _, f := range msg.Files {
		if f.Name == "" || f.Data == "" {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(f.Data)
		if err != nil {
			send(map[string]interface{}{"type": "error", "error": fmt.Sprintf("invalid base64 for file %s", f.Name)})
			continue
		}
		fileText := fmt.Sprintf("--- File: %s ---\n%s\n--- End of %s ---", f.Name, string(decoded), f.Name)
		content = append(content, provider.TextBlock(fileText))
	}
	return content
}

// runAgentMessage 直连 agent 分支(无 chatBridge):busy 拒绝返回 false(调用方
// 跳过 ack,与原 continue 语义一致)、读泵保活、流式回调转发、恢复读超时。
func (s *Server) runAgentMessage(requestCtx context.Context, conn *websocket.Conn, content []provider.ContentBlock, send func(interface{})) bool {
	if !s.agentBusy.CompareAndSwap(false, true) {
		send(map[string]interface{}{"type": "error", "error": "agent is busy processing another request, please wait"})
		return false
	}
	s.agentMu.Lock()
	ctx, cancel := context.WithCancel(requestCtx)
	done := make(chan struct{})
	readPumpDone := make(chan struct{})
	safego.Go("webui.ws.readPump", func() {
		defer close(readPumpDone)
		for {
			_, _, err := conn.ReadMessage()
			if err != nil {
				cancel()
				return
			}
		}
	})
	safego.Go("webui.ws.agentStream", func() {
		defer close(done)
		err := s.agent.RunStreamWithContent(ctx, content, func(event provider.StreamEvent) {
			defer safego.Recover("webui.ws.streamCallback")
			if m := streamEventToJSON(event); m != nil {
				send(m)
			}
		}, agent.OriginHuman)
		if err != nil && ctx.Err() == nil {
			send(map[string]interface{}{"type": "error", "error": err.Error()})
		}
	})
	<-done
	cancel()

	conn.SetReadDeadline(time.Now())
	<-readPumpDone

	conn.SetReadDeadline(time.Now().Add(wsReadTimeout))
	s.agentMu.Unlock()
	s.agentBusy.Store(false)
	return true
}

// userAck 上行确认回执(文本回显+附件计数;#20 带 agent 时回显 agent)。
func userAck(msg *wsUserMessage) map[string]interface{} {
	ackExtras := map[string]interface{}{"type": "user_ack", "text": msg.Text}
	if agent := strings.TrimSpace(msg.Agent); agent != "" {
		ackExtras["agent"] = agent
	}
	if len(msg.Images) > 0 {
		ackExtras["image_count"] = len(msg.Images)
	}
	if len(msg.Files) > 0 {
		fileNames := make([]string, len(msg.Files))
		for i, f := range msg.Files {
			fileNames[i] = f.Name
		}
		ackExtras["file_names"] = fileNames
	}
	return ackExtras
}

// agentSnapshotTerminal reports whether a snapshot record already finished:
// Done, or a status the agent runtime uses to close a stream.
func agentSnapshotTerminal(a AgentSnapshot) bool {
	if a.Done {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(a.Status)) {
	case "done", "failed", "cancelled":
		return true
	}
	return false
}

// agentSnapshotFrames converts connect-time agent records into the existing
// subagent_delta/subagent_done WS contract (workstream 5b2b). Finished streams
// replay their result as done; everything still live replays a text delta
// carrying the status line so a reconnecting browser redisplays the agent
// panel. Records without an id are skipped, and an empty snapshot yields no
// frames.
func agentSnapshotFrames(snapshot []AgentSnapshot) []map[string]interface{} {
	frames := make([]map[string]interface{}, 0, len(snapshot))
	for _, a := range snapshot {
		if strings.TrimSpace(a.ID) == "" {
			continue
		}
		if agentSnapshotTerminal(a) {
			frames = append(frames, map[string]interface{}{
				"type": "subagent_done", "id": a.ID,
				"result": a.Result, "is_error": a.IsError,
			})
			continue
		}
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = a.ID
		}
		status := strings.TrimSpace(a.Status)
		if status == "" {
			status = "running"
		}
		frames = append(frames, map[string]interface{}{
			"type": "subagent_delta", "id": a.ID, "kind": "text",
			"text": fmt.Sprintf("[agent %s %s]", name, status),
		})
	}
	return frames
}

// connectAgentSnapshotFrames reads the installed snapshot source and builds
// the replay frames for a freshly connected WebSocket. No source → nil, so
// hosts without an agent stream keep sending only the queue snapshot.
func (s *Server) connectAgentSnapshotFrames() []map[string]interface{} {
	s.wsMu.Lock()
	fn := s.agentSnapshotFn
	s.wsMu.Unlock()
	if fn == nil {
		return nil
	}
	return agentSnapshotFrames(fn())
}

func streamEventToJSON(event provider.StreamEvent) map[string]interface{} {
	switch event.Type {
	case provider.StreamEventText:
		return map[string]interface{}{"type": "text_delta", "text": event.Text}
	case provider.StreamEventToolCallChunk:
		return map[string]interface{}{
			"type": "tool_call_chunk", "id": event.Tool.ID,
			"name": event.Tool.Name, "arguments": string(event.Tool.Arguments),
		}
	case provider.StreamEventToolCallDone:
		// Full args are known here: ship the display form so the browser
		// renders "Read internal/webui/server.go", not "read_file {json}".
		rawArgs := string(event.Tool.Arguments)
		name, detail := toolCallDisplay(event.Tool.Name, rawArgs).nameAndDetail()
		return map[string]interface{}{
			"type": "tool_call", "id": event.Tool.ID,
			"name": event.Tool.Name, "arguments": rawArgs,
			"display_name": name, "detail": detail,
		}
	case provider.StreamEventToolResult:
		// The id makes the result attach to the exact call (parallel calls of
		// the same tool no longer race); summary/payload are the display form.
		rawArgs := string(event.Tool.Arguments)
		name, detail, summary, payload, mode := toolResultDisplay(event.Tool.Name, rawArgs, event.Result, event.IsError).resultFields()
		m := map[string]interface{}{
			"type": "tool_result", "id": event.Tool.ID, "name": event.Tool.Name,
			"result": event.Result, "is_error": event.IsError,
			"display_name": name, "detail": detail,
		}
		if summary != "" {
			m["summary"] = summary
		}
		if payload != "" {
			m["payload"] = payload
			m["payload_mode"] = mode
		}
		return m
	case provider.StreamEventSubagentDelta:
		sa := event.Subagent
		if sa == nil {
			return nil
		}
		return map[string]interface{}{
			"type": "subagent_delta", "id": sa.ID,
			"kind": sa.Kind, "text": sa.Text,
		}
	case provider.StreamEventSubagentDone:
		sa := event.Subagent
		if sa == nil {
			return nil
		}
		return map[string]interface{}{
			"type": "subagent_done", "id": sa.ID,
			"result": sa.Result, "is_error": sa.IsError,
		}
	case provider.StreamEventReasoning:

		return map[string]interface{}{"type": "reasoning_delta", "text": event.Text}
	case provider.StreamEventSystem:

		return map[string]interface{}{"type": "system", "text": event.Text}
	case provider.StreamEventDone:
		doneMsg := map[string]interface{}{"type": "done"}
		if event.Usage != nil {
			doneMsg["usage"] = map[string]interface{}{
				"input_tokens":  event.Usage.InputTokens,
				"output_tokens": event.Usage.OutputTokens,
			}
		}
		return doneMsg
	case provider.StreamEventError:
		errMsg := "unknown error"
		if event.Error != nil {
			errMsg = event.Error.Error()
		}
		return map[string]interface{}{"type": "error", "error": errMsg}
	default:
		return nil
	}
}

// parseInteractionResponse recognises {"type":"interaction_response",...}
// from a browser tab. Malformed payloads of this type resolve to an empty
// response so the handler answers with "no pending interaction" instead of
// falling through to the user_message parser.
func parseInteractionResponse(msgBytes []byte) (InteractionResponse, bool) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(msgBytes, &head); err != nil || head.Type != "interaction_response" {
		return InteractionResponse{}, false
	}
	var resp InteractionResponse
	if err := json.Unmarshal(msgBytes, &resp); err != nil {
		return InteractionResponse{}, true
	}
	resp.Type = "interaction_response"
	return resp, true
}
