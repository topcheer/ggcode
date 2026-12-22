package tunnel

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

type RelayClient struct {
	relayURL string
	token    string
	crypto   *Crypto
	role     string
	meta     RelayClientMetadata
	desc     ShareDescriptor

	conn           *websocket.Conn
	connMu         sync.Mutex
	sendCh         chan []byte
	pendingMu      sync.Mutex
	pendingFront   [][]byte
	closed         bool
	closeMu        sync.Mutex
	stopCh         chan struct{}
	gracefulStopCh chan struct{}
	runDone        chan struct{}
	stopOnce       sync.Once
	gracefulOnce   sync.Once

	relayRestartDelayMs atomic.Int64

	onMessage            func(msg GatewayMessage)
	onConnected          func(info RelayConnectedState)
	onClientDisconnected func(remaining int)
	onAck                func(ackType, messageID string)
	mu                   sync.RWMutex
}

type relayKeyOffer struct {
	ClientPublicKey string `json:"client_public_key"`
}

type relayKeyAccept struct {
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

type RelayConnectedState struct {
	Role            string
	SessionID       string
	Generation      uint64
	AuthorityEpoch  uint64
	HistoryCount    int
	LastEventID     string
	ProjectionHash  string
	ProtocolVersion int
	ResumeComplete  bool
	ShareMode       string
	RoomID          string
	ConnectMode     string
	Notice          string
	AuthExpiresAt   time.Time
	RenewExpiresAt  time.Time
	// ClientCount / ClientID are reported by newer relays: how many clients
	// are in the room and which one this notice is about. Zero/empty on older
	// relays.
	ClientCount int
	ClientID    string
}

const (
	relayPingInterval = 20 * time.Second
	relayReadTimeout  = 75 * time.Second
	relayWriteTimeout = 30 * time.Second
)

func relayReconnectDelay(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 5 * time.Second
	case attempt == 2:
		return 10 * time.Second
	case attempt == 3:
		return 20 * time.Second
	case attempt <= 6:
		return 40 * time.Second
	case attempt <= 12:
		return 2 * time.Minute
	default:

		return 5 * time.Minute
	}
}

func NewRelayClientWithDescriptor(relayURL string, desc ShareDescriptor, role string, meta RelayClientMetadata) (*RelayClient, error) {
	if err := validateRelayURLSecurity(relayURL); err != nil {
		return nil, err
	}
	if !desc.IsV3() {
		return nil, fmt.Errorf("share v3 descriptor required")
	}
	crypto, err := NewCrypto(desc.CryptoKey)
	if err != nil {
		return nil, err
	}
	if meta.Capabilities == nil {
		meta.Capabilities = append([]string(nil), defaultShareCapabilities...)
	}
	if role == "" {
		role = "server"
	}
	return &RelayClient{
		relayURL:       strings.TrimSuffix(relayURL, "/"),
		token:          desc.RoomID,
		crypto:         crypto,
		role:           role,
		meta:           meta,
		desc:           desc,
		sendCh:         make(chan []byte, 256),
		stopCh:         make(chan struct{}),
		gracefulStopCh: make(chan struct{}),
		runDone:        make(chan struct{}),
	}, nil
}

func (rc *RelayClient) Connect() error {
	conn, err := rc.dial()
	if err != nil {
		return err
	}
	safego.Go("tunnel.relayClient.run", func() { rc.run(conn) })
	return nil
}

func (rc *RelayClient) dial() (*websocket.Conn, error) {
	url := rc.currentShareDescriptor().RuntimeConnectURL(rc.relayURL, rc.role, rc.meta, true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, resp, err := websocket.DefaultDialer.DialContext(ctx, url, http.Header{})
	if err != nil {
		if resp != nil {

			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			reason := strings.TrimSpace(string(body))
			if readErr == nil && reason != "" {
				return nil, fmt.Errorf("relay dial: %s (%s)", reason, resp.Status)
			}
			return nil, fmt.Errorf("relay dial: %s", resp.Status)
		}
		return nil, fmt.Errorf("relay dial: %w", err)
	}
	rc.connMu.Lock()
	rc.conn = conn
	rc.connMu.Unlock()
	return conn, nil
}

func (rc *RelayClient) clearConn(conn *websocket.Conn) {
	rc.connMu.Lock()
	defer rc.connMu.Unlock()
	if rc.conn == conn {
		rc.conn = nil
	}
}

func (rc *RelayClient) currentConn() *websocket.Conn {
	rc.connMu.Lock()
	defer rc.connMu.Unlock()
	return rc.conn
}

func (rc *RelayClient) run(conn *websocket.Conn) {
	defer close(rc.runDone)
	for {
		done := make(chan struct{})
		var once sync.Once
		closeDone := func() { once.Do(func() { close(done) }) }
		var wg sync.WaitGroup
		wg.Add(2)

		curConn := conn
		safego.Go("tunnel.relayClient.writePump", func() {
			defer wg.Done()
			rc.writePump(curConn, done, closeDone)
		})
		safego.Go("tunnel.relayClient.readPump", func() {
			defer wg.Done()
			rc.readPump(curConn, closeDone)
		})

		<-done
		_ = conn.Close()
		wg.Wait()
		rc.clearConn(conn)

		rc.closeMu.Lock()
		if rc.closed {
			rc.closeMu.Unlock()
			return
		}
		rc.closeMu.Unlock()

		debug.Log("tunnel", "relay-client: disconnected, reconnecting...")
		for attempt := 0; ; attempt++ {
			rc.closeMu.Lock()
			if rc.closed {
				rc.closeMu.Unlock()
				return
			}
			rc.closeMu.Unlock()

			var backoff time.Duration
			if attempt == 0 {
				if ms := rc.relayRestartDelayMs.Swap(0); ms > 0 {
					backoff = time.Duration(ms) * time.Millisecond
					debug.Log("tunnel", "relay-client: relay restart, waiting %v before reconnect", backoff)
				}
			}
			if backoff == 0 {
				backoff = relayReconnectDelay(attempt + 1)
			}

			nextConn, err := rc.dial()
			if err != nil {
				debug.Log("tunnel", "relay-client: reconnect failed (attempt %d): %v, retry in %v", attempt+1, err, backoff)
				select {
				case <-time.After(backoff):
					continue
				case <-rc.stopCh:
					return
				}
			}
			debug.Log("tunnel", "relay-client: reconnected")
			conn = nextConn
			break
		}
	}
}

// writePump 的 select 必须监听 done:readPump 因服务端断连失败后 run() 已
// conn.Close() 并 wg.Wait() 等本函数退出,此前只能等 relayPingInterval(20s)的
// ping 写失败才返回,重连被拖慢 ~20s。
func (rc *RelayClient) writePump(conn *websocket.Conn, done <-chan struct{}, closeDone func()) {
	defer closeDone()
	pingMsg, _ := json.Marshal(map[string]string{"type": "ping"})
	ticker := time.NewTicker(relayPingInterval)
	defer ticker.Stop()

	writeMsg := func(msg []byte) bool {
		_ = conn.SetWriteDeadline(time.Now().Add(relayWriteTimeout))
		if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
			conn.SetWriteDeadline(time.Time{})
			rc.pushPendingFront(msg)
			return false
		}
		return true
	}

	for {
		if msg, ok := rc.popPendingFront(); ok {
			if !writeMsg(msg) {
				return
			}
			continue
		}
		select {
		case msg, ok := <-rc.sendCh:
			if !ok {
				return
			}
			if !writeMsg(msg) {
				return
			}
		case <-ticker.C:
			_ = conn.SetWriteDeadline(time.Now().Add(relayWriteTimeout))
			if err := conn.WriteMessage(websocket.TextMessage, pingMsg); err != nil {
				conn.SetWriteDeadline(time.Time{})
				return
			}
		case <-rc.gracefulStopCh:
			for {

				if msg, ok := rc.popPendingFront(); ok {
					if !writeMsg(msg) {
						return
					}
					continue
				}
				select {
				case msg, ok := <-rc.sendCh:
					if !ok {
						return
					}
					if !writeMsg(msg) {
						return
					}
				default:
					_ = conn.WriteControl(
						websocket.CloseMessage,
						websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
						time.Now().Add(time.Second),
					)
					return
				}
			}
		case <-rc.stopCh:
			return
		case <-done:
			// readPump 已退出(对端断开 / 读超时):run() 随即关闭连接并重连,
			// 不等下一次 ping 写失败。未弹出的 sendCh 消息留给重连后的连接。
			return
		}
	}
}

const pendingFrontMax = 256

func (rc *RelayClient) pushPendingFront(msg []byte) {
	if len(msg) == 0 {
		return
	}
	rc.pendingMu.Lock()
	defer rc.pendingMu.Unlock()
	if len(rc.pendingFront) >= pendingFrontMax {
		debug.Log("tunnel", "relay-client: pendingFront full (%d), dropping message", pendingFrontMax)
		return
	}

	rc.pendingFront = append(rc.pendingFront, append([]byte(nil), msg...))
}

func (rc *RelayClient) popPendingFront() ([]byte, bool) {
	rc.pendingMu.Lock()
	defer rc.pendingMu.Unlock()
	n := len(rc.pendingFront)
	if n == 0 {
		return nil, false
	}

	msg := rc.pendingFront[n-1]
	rc.pendingFront[n-1] = nil
	rc.pendingFront = rc.pendingFront[:n-1]
	return msg, true
}

func (rc *RelayClient) readPump(conn *websocket.Conn, done func()) {
	defer done()

	conn.SetReadLimit(1 << 20)
	conn.SetPongHandler(func(string) error {
		conn.SetReadDeadline(time.Now().Add(relayReadTimeout))
		return nil
	})

	for {
		conn.SetReadDeadline(time.Now().Add(relayReadTimeout))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			if err != io.EOF {
				debug.Log("tunnel", "relay-client: read error: %v", err)
			}

			if ce, ok := err.(*websocket.CloseError); ok {
				if ms := parseRetryAfterMs(ce.Text); ms > 0 {
					rc.relayRestartDelayMs.Store(ms)
				}
			}
			return
		}

		rc.handleRelayMessage(raw)
	}
}

// handleRelayMessage applies one decrypted frame from the relay: connection
// notices (who joined/left the room, resume cursors) become callbacks, the
// rest is delivered to the broker as gateway messages.
func (rc *RelayClient) handleRelayMessage(raw []byte) {
	var relayMsg struct {
		Type           string          `json:"type"`
		SessionID      string          `json:"session_id,omitempty"`
		EventID        string          `json:"event_id,omitempty"`
		StreamID       string          `json:"stream_id,omitempty"`
		ClientID       string          `json:"client_id,omitempty"`
		MessageID      string          `json:"message_id,omitempty"`
		Generation     uint64          `json:"generation,omitempty"`
		AuthorityEpoch uint64          `json:"authority_epoch,omitempty"`
		LastEventID    string          `json:"last_event_id,omitempty"`
		ProjectionHash string          `json:"projection_hash,omitempty"`
		Count          int             `json:"count,omitempty"`
		Nonce          string          `json:"nonce,omitempty"`
		Ciphertext     string          `json:"ciphertext,omitempty"`
		Role           string          `json:"role,omitempty"`
		Data           json.RawMessage `json:"data,omitempty"`
	}
	if json.Unmarshal(raw, &relayMsg) != nil {
		return
	}

	switch relayMsg.Type {
	case "connected":
		debug.Log("tunnel", "relay-client: confirmed as %s", relayMsg.Role)
		state := RelayConnectedState{
			Role:           relayMsg.Role,
			SessionID:      relayMsg.SessionID,
			Generation:     relayMsg.Generation,
			AuthorityEpoch: relayMsg.AuthorityEpoch,
			HistoryCount:   relayMsg.Count,
			LastEventID:    relayMsg.LastEventID,
			ProjectionHash: relayMsg.ProjectionHash,
		}
		if state.Role == "" {
			state.Role = rc.role
		}
		if len(relayMsg.Data) > 0 {
			var meta struct {
				ProtocolVersion int    `json:"protocol_version,omitempty"`
				ResumeComplete  bool   `json:"resume_complete,omitempty"`
				ShareMode       string `json:"share_mode,omitempty"`
				RoomID          string `json:"room_id,omitempty"`
				ConnectMode     string `json:"connect_mode,omitempty"`
				Notice          string `json:"notice,omitempty"`
				RenewToken      string `json:"renew_token,omitempty"`
				AuthExpiresAt   string `json:"auth_expires_at,omitempty"`
				RenewExpiresAt  string `json:"renew_expires_at,omitempty"`
				Clients         int    `json:"clients,omitempty"`
				ClientID        string `json:"client_id,omitempty"`
			}
			if err := json.Unmarshal(relayMsg.Data, &meta); err == nil {
				state.ProtocolVersion = meta.ProtocolVersion
				state.ResumeComplete = meta.ResumeComplete
				state.ShareMode = meta.ShareMode
				state.RoomID = meta.RoomID
				state.ConnectMode = meta.ConnectMode
				state.Notice = meta.Notice
				state.ClientCount = meta.Clients
				state.ClientID = meta.ClientID
				if meta.AuthExpiresAt != "" {
					if ts, err := time.Parse(time.RFC3339, meta.AuthExpiresAt); err == nil {
						state.AuthExpiresAt = ts
					}
				}
				if meta.RenewExpiresAt != "" {
					if ts, err := time.Parse(time.RFC3339, meta.RenewExpiresAt); err == nil {
						state.RenewExpiresAt = ts
					}
				}
				if meta.RenewToken != "" {
					rc.updateShareDescriptor(func(desc *ShareDescriptor) {
						desc.RenewToken = meta.RenewToken
						if !state.RenewExpiresAt.IsZero() {
							desc.RenewExpiresAt = state.RenewExpiresAt
						}
						if !state.AuthExpiresAt.IsZero() {
							desc.AuthExpiresAt = state.AuthExpiresAt
						}
					})
				}
			}
		}
		rc.mu.RLock()
		fn := rc.onConnected
		rc.mu.RUnlock()
		if fn != nil {
			fn(state)
		}

	case "client_disconnected":
		// A newer relay tells the server when a mobile client leaves the room
		// so the host can tell how many clients still receive its events.
		var data struct {
			Clients int `json:"clients,omitempty"`
		}
		if len(relayMsg.Data) > 0 {
			_ = json.Unmarshal(relayMsg.Data, &data)
		}
		debug.Log("tunnel", "relay-client: mobile client left the room, remaining=%d", data.Clients)
		rc.mu.RLock()
		fn := rc.onClientDisconnected
		rc.mu.RUnlock()
		if fn != nil {
			fn(data.Clients)
		}

	case EventActiveSession:
		rc.deliver(GatewayMessage{
			Type:      EventActiveSession,
			SessionID: relayMsg.SessionID,
			Data:      relayMsg.Data,
		})

	case "server_offline", "sharing_stopped":
		rc.deliver(GatewayMessage{
			Type:      relayMsg.Type,
			SessionID: relayMsg.SessionID,
			Data:      relayMsg.Data,
		})

	case "relay_ack":
		rc.mu.RLock()
		fn := rc.onAck
		rc.mu.RUnlock()
		if fn != nil && relayMsg.MessageID != "" {
			fn("relay_ack", relayMsg.MessageID)
		}

	case "pong":

	case "encrypted":
		if rc.crypto == nil {
			debug.Log("tunnel", "relay-client: encrypted msg but no crypto (dropping)")
			return
		}
		plaintext, err := rc.crypto.Decrypt(relayMsg.Nonce, relayMsg.Ciphertext)
		if err != nil {
			debug.Log("tunnel", "relay-client: decrypt error: %v", err)
			return
		}
		var msg GatewayMessage
		if json.Unmarshal(plaintext, &msg) != nil {
			debug.Log("tunnel", "relay-client: unmarshal error for plaintext len=%d", len(plaintext))
			return
		}

		if msg.Type == EventRTCOffer || msg.Type == EventRTCAnswer || msg.Type == EventRTCCandidate {
			debug.Log("tunnel", "relay-client: received RTC signal type=%s from relay", msg.Type)
		}
		if msg.SessionID == "" {
			msg.SessionID = relayMsg.SessionID
		}
		if msg.EventID == "" {
			msg.EventID = relayMsg.EventID
		}
		if msg.StreamID == "" {
			msg.StreamID = relayMsg.StreamID
		}
		if msg.AuthorityEpoch == 0 {
			msg.AuthorityEpoch = relayMsg.AuthorityEpoch
		}

		if msg.Type == EventServerAck {
			rc.mu.RLock()
			fn := rc.onAck
			rc.mu.RUnlock()
			if fn != nil {
				var ackData AckData
				if json.Unmarshal(msg.Data, &ackData) == nil && ackData.MessageID != "" {
					fn("server_ack", ackData.MessageID)
				}
			}
			return
		}

		rc.deliver(msg)

	case "language_change":

		rc.deliver(GatewayMessage{
			Type:      CmdLanguageChange,
			EventID:   relayMsg.EventID,
			SessionID: relayMsg.SessionID,
			Data:      relayMsg.Data,
		})
	case "key_offer":
		if rc.role == "server" {
			if err := rc.handleKeyOffer(relayMsg.ClientID, relayMsg.Data); err != nil {
				debug.Log("tunnel", "relay-client: key offer error: %v", err)
			}
		}
	case "theme_change":
		rc.deliver(GatewayMessage{
			Type:      CmdThemeChange,
			EventID:   relayMsg.EventID,
			SessionID: relayMsg.SessionID,
			Data:      relayMsg.Data,
		})
	}
}

func (rc *RelayClient) SendActiveSession(sessionID string, authorityEpoch uint64, barrierEventID string, barrierOrdinal int64, projectionHash string) error {
	return rc.SendActiveSessionWithMode(sessionID, "", authorityEpoch, barrierEventID, barrierOrdinal, projectionHash, "", "", "")
}

func (rc *RelayClient) SendServerReady(authorityEpoch uint64) error {
	rc.closeMu.Lock()
	if rc.closed {
		rc.closeMu.Unlock()
		return fmt.Errorf("relay client closed")
	}
	rc.closeMu.Unlock()
	data, err := json.Marshal(struct {
		Type           string `json:"type"`
		AuthorityEpoch uint64 `json:"authority_epoch,omitempty"`
	}{
		Type:           EventServerReady,
		AuthorityEpoch: authorityEpoch,
	})
	if err != nil {
		return err
	}
	return rc.enqueueRaw(data)
}

func (rc *RelayClient) SendActiveSessionWithMode(sessionID, mode string, authorityEpoch uint64, barrierEventID string, barrierOrdinal int64, projectionHash string, workspacePath string, providerName string, modelName string) error {
	rc.closeMu.Lock()
	if rc.closed {
		rc.closeMu.Unlock()
		return fmt.Errorf("relay client closed")
	}
	rc.closeMu.Unlock()
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	data, err := json.Marshal(struct {
		Type           string          `json:"type"`
		SessionID      string          `json:"session_id,omitempty"`
		AuthorityEpoch uint64          `json:"authority_epoch,omitempty"`
		ResumeMode     string          `json:"resume_mode,omitempty"`
		BarrierEventID string          `json:"barrier_event_id,omitempty"`
		BarrierOrdinal int64           `json:"barrier_ordinal,omitempty"`
		ProjectionHash string          `json:"projection_hash,omitempty"`
		Data           json.RawMessage `json:"data,omitempty"`
	}{
		Type:           EventActiveSession,
		SessionID:      sessionID,
		AuthorityEpoch: authorityEpoch,
		ResumeMode:     mode,
		BarrierEventID: barrierEventID,
		BarrierOrdinal: barrierOrdinal,
		ProjectionHash: projectionHash,
		Data: mustRawJSON(ActiveSessionData{
			SessionID:      sessionID,
			BarrierEventID: barrierEventID,
			BarrierOrdinal: barrierOrdinal,
			ProjectionHash: projectionHash,
			WorkspacePath:  workspacePath,
			ProviderName:   providerName,
			ModelName:      modelName,
		}),
	})
	if err != nil {
		return err
	}
	return rc.enqueueRaw(data)
}

func mustRawJSON(v interface{}) json.RawMessage {
	data, _ := json.Marshal(v)
	return data
}

func (rc *RelayClient) deliver(msg GatewayMessage) {
	rc.mu.RLock()
	fn := rc.onMessage
	rc.mu.RUnlock()
	if fn != nil {
		fn(msg)
	}
}

func (rc *RelayClient) Send(msg GatewayMessage) error {
	rc.closeMu.Lock()
	if rc.closed {
		rc.closeMu.Unlock()
		return fmt.Errorf("relay client closed")
	}
	rc.closeMu.Unlock()

	plaintext, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	nonce, ciphertext, err := rc.crypto.Encrypt(plaintext)
	if err != nil {
		return err
	}

	relayMsg := map[string]string{
		"type":       "encrypted",
		"nonce":      nonce,
		"ciphertext": ciphertext,
	}
	if msg.MessageID != "" {
		relayMsg["message_id"] = msg.MessageID
	}
	envelope := struct {
		Type           string `json:"type"`
		SessionID      string `json:"session_id,omitempty"`
		EventID        string `json:"event_id,omitempty"`
		StreamID       string `json:"stream_id,omitempty"`
		MessageID      string `json:"message_id,omitempty"`
		AuthorityEpoch uint64 `json:"authority_epoch,omitempty"`
		EventHash      string `json:"event_hash,omitempty"`
		Nonce          string `json:"nonce"`
		Ciphertext     string `json:"ciphertext"`
	}{
		Type:           relayMsg["type"],
		SessionID:      msg.SessionID,
		EventID:        msg.EventID,
		StreamID:       msg.StreamID,
		MessageID:      msg.MessageID,
		AuthorityEpoch: msg.AuthorityEpoch,
		EventHash:      ProjectionEventHash(msg),
		Nonce:          relayMsg["nonce"],
		Ciphertext:     relayMsg["ciphertext"],
	}
	data, err := json.Marshal(envelope)
	if err != nil {
		return err
	}

	return rc.enqueueRaw(data)
}

func (rc *RelayClient) DestroyRoom() error {
	data, err := json.Marshal(struct {
		Type string `json:"type"`
	}{
		Type: "stop_sharing",
	})
	if err != nil {
		return err
	}
	return rc.enqueueRaw(data)
}

func (rc *RelayClient) enqueueRaw(data []byte) error {
	rc.closeMu.Lock()
	if rc.closed {
		rc.closeMu.Unlock()
		return fmt.Errorf("relay client closed")
	}
	rc.closeMu.Unlock()
	select {
	case rc.sendCh <- data:
		return nil
	case <-rc.stopCh:
		return fmt.Errorf("relay client closed")

	case <-time.After(rc.enqueueTimeout()):
		return fmt.Errorf("relay client send queue stalled (relay disconnected?)")
	}
}

func (rc *RelayClient) enqueueTimeout() time.Duration {
	return 30 * time.Second
}

func (rc *RelayClient) OnMessage(fn func(msg GatewayMessage)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.onMessage = fn
}

func (rc *RelayClient) OnConnected(fn func(info RelayConnectedState)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.onConnected = fn
}

// OnClientDisconnected registers the callback for the relay's
// "client_disconnected" notice (remaining clients in the room, 0 = unknown).
func (rc *RelayClient) OnClientDisconnected(fn func(remaining int)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.onClientDisconnected = fn
}

func (rc *RelayClient) OnAck(fn func(ackType, messageID string)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.onAck = fn
}

// isClosed reports whether the relay client was closed (Close / CloseGracefully).
// A closed client never reconnects, so a host deciding whether "the active
// share" can still be reused treats it as dead (S4#40). A relay disconnect on
// its own is NOT closure: the run loop keeps reconnecting to the same room.
func (rc *RelayClient) isClosed() bool {
	rc.closeMu.Lock()
	defer rc.closeMu.Unlock()
	return rc.closed
}

func (rc *RelayClient) Close() {
	rc.closeMu.Lock()
	rc.closed = true
	rc.closeMu.Unlock()
	rc.stopOnce.Do(func() {
		close(rc.stopCh)
		if conn := rc.currentConn(); conn != nil {
			_ = conn.Close()
		}
	})
}

func (rc *RelayClient) CloseGracefully(timeout time.Duration) {
	rc.closeMu.Lock()
	rc.closed = true
	rc.closeMu.Unlock()

	if rc.currentConn() == nil {
		rc.Close()
		return
	}

	rc.gracefulOnce.Do(func() {
		close(rc.gracefulStopCh)
	})

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-rc.runDone:
	case <-timer.C:
		rc.Close()
	}
}

func (rc *RelayClient) ConnectURL() string {
	return rc.currentShareDescriptor().PublicConnectURL(rc.relayURL)
}

func (rc *RelayClient) Token() string {
	return rc.token
}

func (rc *RelayClient) currentShareDescriptor() ShareDescriptor {
	rc.mu.RLock()
	defer rc.mu.RUnlock()
	return rc.desc
}

func (rc *RelayClient) updateShareDescriptor(fn func(desc *ShareDescriptor)) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	fn(&rc.desc)
	rc.token = rc.desc.RoomID
}

func (rc *RelayClient) handleKeyOffer(clientID string, raw json.RawMessage) error {
	if strings.TrimSpace(clientID) == "" {
		return fmt.Errorf("missing client id")
	}
	desc := rc.currentShareDescriptor()
	if !desc.IsV3() {
		return nil
	}
	if strings.TrimSpace(desc.RoomID) == "" {
		return fmt.Errorf("missing room id")
	}
	if strings.TrimSpace(desc.CryptoKey) == "" {
		return fmt.Errorf("missing room key")
	}
	if strings.TrimSpace(desc.ServerPrivateKey) == "" {
		return fmt.Errorf("missing server private key")
	}
	var offer relayKeyOffer
	if err := json.Unmarshal(raw, &offer); err != nil {
		return err
	}
	if strings.TrimSpace(offer.ClientPublicKey) == "" {
		return fmt.Errorf("missing client public key")
	}
	nonce, ciphertext, err := wrapShareRoomKey(desc.CryptoKey, desc.RoomID, clientID, desc.ServerPrivateKey, offer.ClientPublicKey)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		Type     string         `json:"type"`
		ClientID string         `json:"client_id"`
		Data     relayKeyAccept `json:"data"`
	}{
		Type:     "key_accept",
		ClientID: clientID,
		Data: relayKeyAccept{
			Nonce:      nonce,
			Ciphertext: ciphertext,
		},
	})
	if err != nil {
		return err
	}
	return rc.enqueueRaw(payload)
}

func parseRetryAfterMs(closeText string) int64 {
	idx := strings.Index(closeText, "retry_after_ms=")
	if idx < 0 {
		return 0
	}
	s := closeText[idx+len("retry_after_ms="):]
	end := strings.IndexAny(s, " ,\t")
	if end >= 0 {
		s = s[:end]
	}
	var ms int64
	fmt.Sscanf(s, "%d", &ms)

	const maxRetryAfterMs = 5 * 60 * 1000
	if ms < 0 {
		return 0
	}
	if ms > maxRetryAfterMs {
		return maxRetryAfterMs
	}
	return ms
}
