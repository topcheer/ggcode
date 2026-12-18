package lanchat

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/ipv4"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

type udpHandler interface {
	handleUDPEnvelope(env udpEnvelope, remoteAddr net.Addr)
}

const maxFragmentEntries = 256

const maxFragmentTotal = 4096

const maxAssemblyBytes = 16 << 20

const maxUDPDecompressed = 4 * 1024 * 1024

var udpAckWaitFn = func() time.Duration { return udpACKTimeout }

// udpMulticastWriteTimeout bounds one multicast write: the write runs under
// mcastMu, which Stop and RefreshNetwork also need, so a full send buffer must
// not be able to stall shutdown indefinitely.
const udpMulticastWriteTimeout = 250 * time.Millisecond

type UDPTransport struct {
	conn       *net.UDPConn
	mcastConn  *net.UDPConn
	mcastSend  *net.UDPConn
	mcastAddr  *net.UDPAddr
	hub        udpHandler
	nodeID     string
	apiKey     string
	stopCh     chan struct{}
	stopOnce   sync.Once
	wg         sync.WaitGroup
	listenPort int

	// mcastMu guards the multicast sockets and mcastJoined: SendMulticast,
	// RefreshNetwork and Stop touch them from different goroutines once the
	// network watcher starts re-joining on interface changes.
	mcastMu     sync.Mutex
	mcastJoined map[string]bool

	// stopped is set by Stop before the sockets close: RefreshNetwork and
	// dialMulticastLocked check it so a late network-change refresh cannot
	// rebuild a sender nobody would ever close again.
	stopped atomic.Bool

	fragMu    sync.Mutex
	fragments map[string]*fragmentAssembly

	ackMu sync.Mutex
	acks  map[string]chan struct{}
}

type fragmentAssembly struct {
	id       string
	total    int
	received map[int][]byte
	deadline time.Time
	envType  string
	fromNode string
	bytes    int
}

func NewUDPTransport(port int, mcastAddr string, hub udpHandler, nodeID, apiKey string) (*UDPTransport, error) {
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: port}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, fmt.Errorf("udp listen on port %d: %w", port, err)
	}
	conn.SetReadBuffer(256 * 1024)

	t := &UDPTransport{
		conn:      conn,
		hub:       hub,
		nodeID:    nodeID,
		apiKey:    apiKey,
		stopCh:    make(chan struct{}),
		fragments: make(map[string]*fragmentAssembly),
		acks:      make(map[string]chan struct{}),
	}

	if laddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		t.listenPort = laddr.Port
	}

	if mcastAddr != "" {
		ma, err := net.ResolveUDPAddr("udp4", mcastAddr)
		if err == nil {
			mcastListen := &net.UDPAddr{IP: net.IPv4zero, Port: ma.Port}
			pc, err := net.ListenPacket("udp4", mcastListen.String())
			if err == nil {
				t.mcastConn = pc.(*net.UDPConn)

				t.mcastAddr = ma
				t.mcastJoined = make(map[string]bool)
				t.joinMulticast()

				t.dialMulticast()

				debug.Log("lanchat-udp", "multicast listener joined %s on port %d", mcastAddr, ma.Port)
			}
		}
	}

	return t, nil
}

// joinMulticast joins the group on every interface that is up now and has not
// been joined yet. Membership is per interface: a group joined at startup only
// receives on the adapters that existed then, so an adapter that appeared later
// (wired after Wi-Fi, tethering, VPN) got none of the LAN traffic until now.
func (t *UDPTransport) joinMulticast() {
	t.mcastMu.Lock()
	defer t.mcastMu.Unlock()
	t.joinMulticastLocked()
}

func (t *UDPTransport) joinMulticastLocked() {
	if t.mcastConn == nil || t.mcastAddr == nil {
		return
	}
	if t.mcastJoined == nil {
		t.mcastJoined = make(map[string]bool)
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return
	}
	pconn := ipv4.NewPacketConn(t.mcastConn)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		if t.mcastJoined[iface.Name] {
			continue
		}
		ifc := iface
		if err := pconn.JoinGroup(&ifc, t.mcastAddr); err != nil {
			// An interface without an IPv4 address (or without multicast
			// support) rejects the join; retried on the next refresh.
			debug.Log("lanchat-udp", "multicast join on %s failed: %v", ifc.Name, err)
			continue
		}
		t.mcastJoined[ifc.Name] = true
	}
}

// dialMulticast (re)connects the multicast sender. A connected UDP socket holds
// the route chosen when it was dialled: after the machine's IP or default route
// changes, writes on the old socket fail (or keep leaving through the retired
// adapter) even though a fresh dial to the same group works.
func (t *UDPTransport) dialMulticast() {
	t.mcastMu.Lock()
	defer t.mcastMu.Unlock()
	t.dialMulticastLocked()
}

func (t *UDPTransport) dialMulticastLocked() {
	if t.mcastAddr == nil || t.stopped.Load() {
		return
	}
	sendConn, err := net.DialUDP("udp4", nil, t.mcastAddr)
	if err != nil {
		debug.Log("lanchat-udp", "multicast sender dial failed: %v", err)
		return
	}
	if t.mcastSend != nil {
		_ = t.mcastSend.Close()
	}
	t.mcastSend = sendConn
}

// RefreshNetwork re-joins the multicast group on the interfaces that are up now
// and re-dials the sender. Called when the local network layout changes (IP
// change, adapter switch): the sockets the transport was built with belong to
// the layout the process started in.
func (t *UDPTransport) RefreshNetwork() {
	t.mcastMu.Lock()
	defer t.mcastMu.Unlock()
	if t.stopped.Load() {
		return
	}
	// A membership belongs to the interface's address at join time and the
	// kernel drops it when the link goes down, so the previous "joined once by
	// name" cache left a flapped adapter (Wi-Fi off/on, a new DHCP lease)
	// without a membership forever. Leave first so the join below rebuilds
	// from the live layout.
	t.leaveMulticastLocked()
	t.joinMulticastLocked()
	t.dialMulticastLocked()
}

// leaveMulticastLocked drops the recorded memberships and empties the map so
// the next joinMulticastLocked re-joins from the current interface layout.
func (t *UDPTransport) leaveMulticastLocked() {
	if t.mcastJoined == nil {
		t.mcastJoined = make(map[string]bool)
		return
	}
	if t.mcastConn == nil || t.mcastAddr == nil || len(t.mcastJoined) == 0 {
		t.mcastJoined = make(map[string]bool)
		return
	}
	pconn := ipv4.NewPacketConn(t.mcastConn)
	for name := range t.mcastJoined {
		ifc, err := net.InterfaceByName(name)
		if err != nil {
			continue
		}
		if err := pconn.LeaveGroup(ifc, t.mcastAddr); err != nil {
			debug.Log("lanchat-udp", "multicast leave on %s failed: %v", name, err)
		}
	}
	t.mcastJoined = make(map[string]bool)
}

func (t *UDPTransport) Start() {
	t.wg.Add(1)
	safego.Go("lanchat.udp.unicast", func() {
		defer t.wg.Done()
		t.readLoop(t.conn, "unicast")
	})

	if t.mcastConn != nil {
		t.wg.Add(1)
		safego.Go("lanchat.udp.multicast", func() {
			defer t.wg.Done()
			t.readLoop(t.mcastConn, "multicast")
		})
	}

	t.wg.Add(1)
	safego.Go("lanchat.udp.fragclean", func() {
		defer t.wg.Done()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-t.stopCh:
				return
			case <-ticker.C:
				t.cleanupExpiredFragments()
			}
		}
	})
}

func (t *UDPTransport) Stop() {
	t.stopOnce.Do(func() {
		t.stopped.Store(true)
		close(t.stopCh)
		if t.conn != nil {
			t.conn.Close()
		}
		t.mcastMu.Lock()
		if t.mcastConn != nil {
			t.mcastConn.Close()
		}
		if t.mcastSend != nil {
			t.mcastSend.Close()
		}
		t.mcastMu.Unlock()
	})
	t.wg.Wait()
}

// udpReadConn is the part of *net.UDPConn the read loop uses.
type udpReadConn interface {
	ReadFromUDP(b []byte) (int, *net.UDPAddr, error)
}

const (
	// udpReadTemporaryBackoff pauses briefly after a temporary read error
	// (EINTR, ENOBUFS, ...) so a datagram burst is not held up.
	udpReadTemporaryBackoff = 20 * time.Millisecond
	// udpReadBackoffInitial / udpReadBackoffMax bound the exponential backoff
	// after a persistent read error (socket in a failed state, interface
	// gone). ReadFromUDP then returns the same error immediately, so a bare
	// retry spins the core at 100% and floods the debug log.
	udpReadBackoffInitial = 50 * time.Millisecond
	udpReadBackoffMax     = 2 * time.Second
)

// udpReadBackoff returns the pause for err given the previous pause.
func udpReadBackoff(err error, prev time.Duration) time.Duration {
	var ne net.Error
	if errors.As(err, &ne) && ne.Temporary() {
		return udpReadTemporaryBackoff
	}
	if prev < udpReadBackoffInitial {
		return udpReadBackoffInitial
	}
	if next := prev * 2; next < udpReadBackoffMax {
		return next
	}
	return udpReadBackoffMax
}

func (t *UDPTransport) readLoop(conn udpReadConn, label string) {
	buf := make([]byte, 64*1024)
	backoff := time.Duration(0)
	for {
		select {
		case <-t.stopCh:
			return
		default:
		}
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-t.stopCh:
				return
			default:
			}
			if errors.Is(err, net.ErrClosed) {
				// Only Stop closes the read sockets, and it has not necessarily
				// won the race to stopCh yet; a closed socket cannot come back.
				debug.Log("lanchat-udp", "%s read loop: socket closed: %v", label, err)
				return
			}
			backoff = udpReadBackoff(err, backoff)
			debug.Log("lanchat-udp", "%s read error, retrying in %s: %v", label, backoff, err)
			select {
			case <-t.stopCh:
				return
			case <-time.After(backoff):
			}
			continue
		}
		backoff = 0

		data := make([]byte, n)
		copy(data, buf[:n])
		t.processDatagram(data, remoteAddr, label)
	}
}

func (t *UDPTransport) processDatagram(data []byte, remoteAddr *net.UDPAddr, source string) {

	data = decompressIfGzipped(data)

	var env udpEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		debug.Log("lanchat-udp", "%s: parse error from %s: %v", source, remoteAddr, err)
		return
	}

	if t.apiKey == "" || t.apiKey == communityKey {
		if env.APIKey != communityKey {
			debug.Log("lanchat-udp", "%s: auth failed from %s", source, remoteAddr)
			return
		}
	} else if env.APIKey != t.apiKey {
		debug.Log("lanchat-udp", "%s: auth failed from %s", source, remoteAddr)
		return
	}

	if env.Type == "ack" {
		t.signalACK(env.ACKID)
		return
	}

	if env.IsFragment {
		t.handleFragment(env, remoteAddr, source)
		return
	}

	t.restoreSingleDatagram(&env)

	t.hub.handleUDPEnvelope(env, remoteAddr)

	if source == "unicast" {
		ackID := env.FragmentID
		if ackID == "" {
			ackID = fmt.Sprintf("udp-%d", time.Now().UnixNano())
		}
		ack := udpEnvelope{
			Type:     "ack",
			APIKey:   t.apiKey,
			FromNode: t.nodeID,
			ACKID:    ackID,
		}
		ackData, _ := json.Marshal(ack)
		_, _ = t.conn.WriteToUDP(ackData, remoteAddr)
	}
}

func (t *UDPTransport) SendUnicast(ctx context.Context, addr *net.UDPAddr, env udpEnvelope) error {

	if env.FragmentID == "" {
		env.FragmentID = fmt.Sprintf("udp-%d", time.Now().UnixNano())
	}
	ackTimeout := udpAckWaitFn()

	payloadBytes, err := json.Marshal(env)
	if err != nil {
		return err
	}

	compressed := compressIfNeeded(payloadBytes)

	fragments := splitFragments(compressed, env.FragmentID, env.APIKey, env.FromNode, env.Type)

	var sendErr error
	for _, frag := range fragments {
		fragData, _ := json.Marshal(frag)

		ackID := frag.FragmentID
		if frag.IsFragment {
			ackID = fmt.Sprintf("%s-%d", frag.FragmentID, frag.FragmentSeq)
		}
		acked := false
		for attempt := 0; attempt <= udpMaxRetries; attempt++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			ch := t.registerACK(ackID)
			if _, err := t.conn.WriteToUDP(fragData, addr); err != nil {
				t.unregisterACK(ackID)
				debug.Log("lanchat-udp", "unicast send error attempt %d: %v", attempt+1, err)
				continue
			}
			select {
			case <-ch:
				acked = true
			case <-time.After(ackTimeout):
			case <-ctx.Done():
				t.unregisterACK(ackID)
				return ctx.Err()
			}
			t.unregisterACK(ackID)
			if acked {
				break
			}
			debug.Log("lanchat-udp", "unicast ACK timeout attempt %d for %s", attempt+1, ackID)
		}
		if !acked {
			sendErr = fmt.Errorf("udp unicast: fragment %s to %s not ACKed after %d attempts", ackID, addr, udpMaxRetries+1)
			break
		}
	}

	return sendErr
}

func (t *UDPTransport) SendMulticast(env udpEnvelope) error {
	if env.FragmentID == "" {
		env.FragmentID = fmt.Sprintf("udp-mcast-%d", time.Now().UnixNano())
	}

	payloadBytes, err := json.Marshal(env)
	if err != nil {
		return err
	}

	compressed := compressIfNeeded(payloadBytes)
	fragments := splitFragments(compressed, env.FragmentID, env.APIKey, env.FromNode, env.Type)

	t.mcastMu.Lock()
	defer t.mcastMu.Unlock()
	if t.stopped.Load() {
		return fmt.Errorf("multicast not available")
	}
	if t.mcastSend == nil && t.mcastConn == nil {
		return fmt.Errorf("multicast not available")
	}

	var firstErr error
	for _, frag := range fragments {
		fragData, _ := json.Marshal(frag)
		werr := t.writeMulticastLocked(fragData)
		if werr != nil {
			// A connected sender keeps the route it was dialled with, so after
			// a network change the first write fails even though the group is
			// reachable again. Re-dial once and retry before giving up - the
			// caller must not be told the message went out when it did not (the
			// old code swallowed the write error and always returned nil).
			debug.Log("lanchat-udp", "multicast write failed (%v), re-dialling sender", werr)
			t.dialMulticastLocked()
			werr = t.writeMulticastLocked(fragData)
		}
		if werr != nil && firstErr == nil {
			firstErr = werr
		}
	}
	return firstErr
}

func (t *UDPTransport) writeMulticastLocked(data []byte) error {
	deadline := time.Now().Add(udpMulticastWriteTimeout)
	if t.mcastSend != nil {
		_ = t.mcastSend.SetWriteDeadline(deadline)
		_, err := t.mcastSend.Write(data)
		return err
	}
	if t.mcastConn != nil && t.mcastAddr != nil {
		_ = t.mcastConn.SetWriteDeadline(deadline)
		_, err := t.mcastConn.WriteToUDP(data, t.mcastAddr)
		return err
	}
	return fmt.Errorf("multicast not available")
}

func compressIfNeeded(data []byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(data); err != nil {
		return data
	}
	gz.Close()
	compressed := buf.Bytes()
	if len(compressed) < len(data) {
		return compressed
	}
	return data
}

func splitFragments(data []byte, fragID, apiKey, fromNode, msgType string) []udpEnvelope {

	payloadStr := base64.StdEncoding.EncodeToString(data)
	if len(payloadStr) <= udpMaxPayload-512 {

		return []udpEnvelope{{
			Type:       msgType,
			APIKey:     apiKey,
			FromNode:   fromNode,
			Payload:    json.RawMessage(`"` + payloadStr + `"`),
			FragmentID: fragID,
		}}
	}

	chunkSize := udpMaxPayload - 512
	totalFrags := (len(payloadStr) + chunkSize - 1) / chunkSize
	fragments := make([]udpEnvelope, 0, totalFrags)
	for i := 0; i < totalFrags; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(payloadStr) {
			end = len(payloadStr)
		}
		frag := udpEnvelope{
			Type:          msgType,
			APIKey:        apiKey,
			FromNode:      fromNode,
			Payload:       json.RawMessage(`"` + payloadStr[start:end] + `"`),
			FragmentID:    fragID,
			FragmentTotal: totalFrags,
			FragmentSeq:   i,
			IsFragment:    true,
		}
		fragments = append(fragments, frag)
	}
	return fragments
}

func decompressIfGzipped(data []byte) []byte {
	if len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b {
		return data
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return data
	}
	defer gz.Close()

	out, err := io.ReadAll(io.LimitReader(gz, maxUDPDecompressed+1))
	if err != nil {
		return data
	}
	if len(out) > maxUDPDecompressed {
		debug.Log("lanchat-udp", "decompressed UDP payload exceeds %d bytes, dropping", maxUDPDecompressed)
		return nil
	}
	return out
}

func (t *UDPTransport) registerACK(msgID string) chan struct{} {
	ch := make(chan struct{}, 1)
	t.ackMu.Lock()
	t.acks[msgID] = ch
	t.ackMu.Unlock()
	return ch
}

func (t *UDPTransport) signalACK(msgID string) {
	t.ackMu.Lock()
	ch, ok := t.acks[msgID]
	if ok {
		delete(t.acks, msgID)
	}
	t.ackMu.Unlock()
	if ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (t *UDPTransport) unregisterACK(msgID string) {
	t.ackMu.Lock()
	delete(t.acks, msgID)
	t.ackMu.Unlock()
}

func (t *UDPTransport) handleFragment(env udpEnvelope, remoteAddr *net.UDPAddr, source string) {
	t.fragMu.Lock()
	defer t.fragMu.Unlock()

	if len(t.fragments) >= maxFragmentEntries {
		var oldestID string
		var oldestDeadline time.Time
		for id, a := range t.fragments {
			if oldestID == "" || a.deadline.Before(oldestDeadline) {
				oldestID = id
				oldestDeadline = a.deadline
			}
		}
		if oldestID != "" {
			delete(t.fragments, oldestID)
		}
	}

	assembly, exists := t.fragments[env.FragmentID]
	if !exists {

		if env.FragmentTotal <= 0 || env.FragmentTotal > maxFragmentTotal {
			debug.Log("lanchat-udp", "fragment assembly rejected: total=%d out of range (id=%s from=%s)", env.FragmentTotal, env.FragmentID, env.FromNode)
			return
		}
		assembly = &fragmentAssembly{
			id:       env.FragmentID,
			total:    env.FragmentTotal,
			received: make(map[int][]byte),
			deadline: time.Now().Add(udpFragmentTimeout),
			envType:  env.Type,
			fromNode: env.FromNode,
		}
		t.fragments[env.FragmentID] = assembly
	}

	var chunkStr string
	if err := json.Unmarshal(env.Payload, &chunkStr); err != nil {
		debug.Log("lanchat-udp", "fragment payload parse error: %v", err)
		return
	}

	if env.FragmentSeq < 0 || env.FragmentSeq >= assembly.total {
		debug.Log("lanchat-udp", "fragment seq %d out of range [0,%d) dropped (id=%s)", env.FragmentSeq, assembly.total, env.FragmentID)
		return
	}
	chunk := []byte(chunkStr)
	if assembly.bytes+len(chunk) > maxAssemblyBytes {
		debug.Log("lanchat-udp", "fragment assembly %s exceeded %d bytes; evicting", env.FragmentID, maxAssemblyBytes)
		delete(t.fragments, env.FragmentID)
		return
	}
	if _, dup := assembly.received[env.FragmentSeq]; !dup {
		assembly.bytes += len(chunk)
	}
	assembly.received[env.FragmentSeq] = chunk

	if source == "unicast" {
		ackID := fmt.Sprintf("%s-%d", env.FragmentID, env.FragmentSeq)
		ack := udpEnvelope{
			Type:     "ack",
			APIKey:   t.apiKey,
			FromNode: t.nodeID,
			ACKID:    ackID,
		}
		ackData, _ := json.Marshal(ack)

		safego.Go("lanchat.udp.ack", func() {
			_, _ = t.conn.WriteToUDP(ackData, remoteAddr)
		})
	}

	if len(assembly.received) < assembly.total {
		return
	}

	var fullStr string
	for i := 0; i < assembly.total; i++ {
		chunk, ok := assembly.received[i]
		if !ok {
			debug.Log("lanchat-udp", "fragment missing seq=%d for %s", i, assembly.id)
			return
		}
		fullStr += string(chunk)
	}

	fullData, err := base64.StdEncoding.DecodeString(fullStr)
	if err != nil {
		debug.Log("lanchat-udp", "fragment base64 decode error: %v", err)
		delete(t.fragments, env.FragmentID)
		return
	}

	fullData = decompressIfGzipped(fullData)

	var completeEnv udpEnvelope
	if err := json.Unmarshal(fullData, &completeEnv); err != nil {
		debug.Log("lanchat-udp", "fragment reassembly parse error: %v", err)
		delete(t.fragments, env.FragmentID)
		return
	}

	delete(t.fragments, env.FragmentID)

	completeEnv.APIKey = env.APIKey
	t.hub.handleUDPEnvelope(completeEnv, remoteAddr)
}

func (t *UDPTransport) restoreSingleDatagram(env *udpEnvelope) {
	if len(env.Payload) == 0 || env.Payload[0] == '{' {
		return
	}
	var b64 string
	if err := json.Unmarshal(env.Payload, &b64); err != nil {
		debug.Log("lanchat-udp", "single-datagram payload not a JSON string: %v", err)
		return
	}
	inner, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		debug.Log("lanchat-udp", "single-datagram base64 decode error: %v", err)
		return
	}
	inner = decompressIfGzipped(inner)
	var restored udpEnvelope
	if err := json.Unmarshal(inner, &restored); err != nil {
		debug.Log("lanchat-udp", "single-datagram reassembly parse error: %v", err)
		return
	}
	restored.APIKey = env.APIKey
	*env = restored
}

func (t *UDPTransport) cleanupExpiredFragments() {
	t.fragMu.Lock()
	defer t.fragMu.Unlock()
	now := time.Now()
	for id, assembly := range t.fragments {
		if now.After(assembly.deadline) {
			debug.Log("lanchat-udp", "fragment expired: %s (%d/%d received)", id, len(assembly.received), assembly.total)
			delete(t.fragments, id)
		}
	}
}

func (t *UDPTransport) Port() int {
	if t.conn == nil {
		return 0
	}
	return t.conn.LocalAddr().(*net.UDPAddr).Port
}
