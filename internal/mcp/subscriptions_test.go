package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/topcheer/ggcode/internal/config"
	"os"
	"sync"
	"testing"
	"time"
)

type subFakeServer struct {
	client *Client

	seen chan string

	onListen func(write func(obj interface{}), reqID json.RawMessage)

	reqRead    *os.File
	respW      *os.File
	cancelPump context.CancelFunc
	pumpDone   chan struct{}
	serverWG   sync.WaitGroup
	mu         sync.Mutex
	closed     bool
}

func TestSubscriptionFilterMissingFrom(t *testing.T) {
	req := SubscriptionFilter{
		ToolsListChanged:      true,
		PromptsListChanged:    true,
		ResourceSubscriptions: []string{"file:///a", "file:///b"},
	}
	agreed := SubscriptionFilter{
		ToolsListChanged:      true,
		ResourceSubscriptions: []string{"file:///a"},
	}
	got := req.missingFrom(agreed)
	want := []string{"promptsListChanged", "resourceSubscriptions:file:///b"}
	if len(got) != len(want) {
		t.Fatalf("missingFrom = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("missingFrom[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if (SubscriptionFilter{}).missingFrom(agreed) != nil {
		t.Error("empty request should grant nothing missing")
	}
}

func (s *subFakeServer) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.cancelPump()
	_ = s.respW.Close()
	_ = s.reqRead.Close()
	select {
	case <-s.pumpDone:
	case <-time.After(5 * time.Second):
	}
	s.serverWG.Wait()
}

func (s *subFakeServer) writeFromTest(obj interface{}) error {
	data, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	_, err = s.respW.Write(append(data, '\n'))
	return err
}

func ackParams(reqID json.RawMessage, agreed string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(
		`{"_meta":{"%s":%s},"notifications":%s}`,
		MetaKeySubscriptionID, reqID, agreed))
}

func TestSubscriptionLegacyServerDowngrade(t *testing.T) {
	listens := 0
	var mu sync.Mutex
	s := newSubFakeServer(t, func(write func(interface{}), id json.RawMessage) {
		mu.Lock()
		listens++
		mu.Unlock()
		write(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"error":   map[string]interface{}{"code": -32601, "message": "Method not found"},
		})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if s.client.EnableModernSubscriptions(ctx) {
		t.Fatal("legacy server must not be reported as supported")
	}
	mu.Lock()
	if listens != 1 {
		mu.Unlock()
		t.Fatalf("first attempt should hit the wire exactly once, saw %d", listens)
	}
	mu.Unlock()

	if s.client.EnableModernSubscriptions(ctx) {
		t.Fatal("downgrade must latch")
	}
	mu.Lock()
	got := listens
	mu.Unlock()
	if got != 1 {
		t.Errorf("latched downgrade should not re-call the server, saw %d", got)
	}
	if s.client.subListenState.Load() != subStateUnsupported {
		t.Error("subListenState should be unsupported after -32601")
	}

	var rpcErr *Error
	_, err := s.client.ListenSubscriptions(ctx, SubscriptionFilter{ToolsListChanged: true})
	if !errors.As(err, &rpcErr) || rpcErr.Code != -32601 {
		t.Errorf("expected -32601 error surface, got %v", err)
	}
}

func TestSubscriptionAbortClosesAll(t *testing.T) {
	var ackSend func(write func(interface{}), id json.RawMessage)
	s := newSubFakeServer(t, nil)
	ackSend = func(write func(interface{}), id json.RawMessage) {

		_ = s.writeFromTest(map[string]interface{}{
			"jsonrpc": "2.0",
			"method":  NotificationSubscriptionsAcknowledged,
			"params":  json.RawMessage(ackParams(id, `{}`)),
		})
	}
	s.onListen = ackSend

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sub, err := s.client.ListenSubscriptions(ctx, SubscriptionFilter{ToolsListChanged: true})
	if err != nil {
		t.Fatalf("ListenSubscriptions: %v", err)
	}
	s.client.Abort()
	select {
	case <-sub.Done():
		if sub.Err() == nil {
			t.Error("abort teardown should carry a terminal error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("subscription did not end after Abort")
	}
}

func TestSubscriptionListenStdioAckThenGraceful(t *testing.T) {
	var reqID json.RawMessage
	s := newSubFakeServer(t, func(write func(interface{}), id json.RawMessage) {
		reqID = json.RawMessage(append([]byte(nil), id...))
		write(map[string]interface{}{
			"jsonrpc": "2.0",
			"method":  NotificationSubscriptionsAcknowledged,
			"params":  json.RawMessage(ackParams(id, `{"toolsListChanged":true}`)),
		})
		write(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"result":  map[string]interface{}{"resultType": "complete"},
		})
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	filter := SubscriptionFilter{ToolsListChanged: true, ResourcesListChanged: true}
	sub, err := s.client.ListenSubscriptions(ctx, filter)
	if err != nil {
		t.Fatalf("ListenSubscriptions: %v", err)
	}
	if !sub.acked.Load() {
		t.Error("subscription should be acked on return")
	}
	if !sub.Agreed().ToolsListChanged {
		t.Error("agreed filter should carry toolsListChanged")
	}

	select {
	case <-sub.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("subscription did not end after graceful server closure")
	}
	if err := sub.Err(); err != nil {
		t.Errorf("graceful closure should yield nil Err, got %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		s.client.subMu.Lock()
		n := len(s.client.subs)
		s.client.subMu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("registry should drain after stream end, still %d", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if reqID == nil {
		t.Error("server never received the listen request")
	}
}

func TestSubscriptionCancelSendsCancelledNotification(t *testing.T) {
	s := newSubFakeServer(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := s.client.ListenSubscriptions(ctx, SubscriptionFilter{ToolsListChanged: true})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}

	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-s.seen:
			if m == "notifications/cancelled" {
				s.client.subMu.Lock()
				n := len(s.client.subs)
				s.client.subMu.Unlock()
				if n != 0 {
					t.Errorf("registry should be empty after cancel, got %d", n)
				}
				return
			}
		case <-deadline:
			t.Fatal("notifications/cancelled never reached the server")
		}
	}
}

func newSubFakeServer(t *testing.T, onListen func(write func(obj interface{}), reqID json.RawMessage)) *subFakeServer {
	t.Helper()
	reqRead, reqWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("request pipe: %v", err)
	}
	respRead, respWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("response pipe: %v", err)
	}

	s := &subFakeServer{
		client:   NewClientFromConfig(config.MCPServerConfig{Name: "sub-fake", Command: "/bin/cat", Args: nil}),
		seen:     make(chan string, 32),
		onListen: onListen,
		reqRead:  reqRead,
		respW:    respWrite,
		pumpDone: make(chan struct{}),
	}
	s.client.transport = "stdio"
	s.client.stdin = reqWrite
	s.client.reader = bufio.NewReader(respRead)

	s.serverWG.Add(1)
	go func() {
		defer s.serverWG.Done()
		scanner := bufio.NewScanner(reqRead)
		for scanner.Scan() {
			line := scanner.Bytes()
			if len(line) == 0 {
				continue
			}
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.Unmarshal(line, &msg); err != nil {
				continue
			}
			select {
			case s.seen <- msg.Method:
			default:
			}
			switch msg.Method {
			case MethodSubscriptionsListen:
				if s.onListen != nil {
					write := func(obj interface{}) {
						data, err := json.Marshal(obj)
						if err != nil {
							return
						}
						_, _ = respWrite.Write(append(data, '\n'))
					}
					s.onListen(write, msg.ID)
				}
			}
		}
	}()

	pumpCtx, cancel := context.WithCancel(context.Background())
	s.cancelPump = cancel
	go func() {
		defer close(s.pumpDone)
		for {
			msg, err := s.client.readMessage(pumpCtx)
			if err != nil {
				return
			}
			switch m := msg.(type) {
			case *Notification:
				s.client.processNotification(m)
			case *Response:
				s.client.deliverResponse(m)
			}
		}
	}()

	t.Cleanup(s.Close)
	return s
}
