package im

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/tool"
)

// qqDedupTransport is a hermetic stand-in for the QQ bot API that models the
// server-side passive-reply dedup: a /messages POST carrying the same
// (msg_id, msg_seq) pair as an earlier one is rejected with the exact envelope
// QQ returns in production (HTTP 400, code 40054005). Uploads succeed and
// return a fresh file_info. No network is involved.
type qqDedupTransport struct {
	mu          sync.Mutex
	used        map[string]struct{}
	uploads     int
	rejections  int
	acceptedSeq []int // msg_seq of every accepted /messages POST, in arrival order
	uploadDelay time.Duration
}

func newQQDedupTransport() *qqDedupTransport {
	return &qqDedupTransport{used: make(map[string]struct{})}
}

func qqStatusJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func (f *qqDedupTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var raw []byte
	if req.Body != nil {
		raw, _ = io.ReadAll(req.Body)
	}
	var body map[string]any
	_ = json.Unmarshal(raw, &body)

	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.HasSuffix(req.URL.Path, "/files") {
		f.uploads++
		if f.uploadDelay > 0 {
			time.Sleep(f.uploadDelay)
		}
		return qqStatusJSONResponse(http.StatusOK, `{"file_info":"fi-`+strconv.Itoa(f.uploads)+`"}`), nil
	}
	if strings.HasSuffix(req.URL.Path, "/messages") {
		msgID, _ := body["msg_id"].(string)
		seq := 0
		if v, ok := body["msg_seq"].(float64); ok {
			seq = int(v)
		}
		if msgID != "" {
			key := msgID + ":" + strconv.Itoa(seq)
			if _, dup := f.used[key]; dup {
				f.rejections++
				return qqStatusJSONResponse(http.StatusBadRequest, `{"message":"消息被去重，请检查请求msgseq","code":40054005}`), nil
			}
			f.used[key] = struct{}{}
		}
		f.acceptedSeq = append(f.acceptedSeq, seq)
		return qqStatusJSONResponse(http.StatusOK, `{}`), nil
	}
	return qqStatusJSONResponse(http.StatusOK, `{}`), nil
}

func (f *qqDedupTransport) seqs() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.acceptedSeq...)
}

func (f *qqDedupTransport) rejected() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rejections
}

type qqFileSendHarness struct {
	adapter *qqAdapter
	mgr     *Manager
	stored  *ChannelBinding
	fake    *qqDedupTransport
	tools   *ToolManagerAdapter
}

// newQQFileSendHarness wires a real Manager (live binding, no persistent store)
// to a QQ adapter whose HTTP traffic hits the dedup-enforcing fake. Sends go
// through ToolManagerAdapter so the binding reaches qqAdapter.SendFile as a
// Manager.Snapshot value copy, exactly like the im tool's send_file path.
func newQQFileSendHarness(t *testing.T) *qqFileSendHarness {
	t.Helper()
	adapter, _ := newQQSendTestAdapter(t)
	fake := newQQDedupTransport()
	adapter.httpClient = &http.Client{Transport: fake}
	adapter.defaultChatType = "c2c"
	adapter.chatTypes = map[string]string{"user-1": "c2c"}
	mgr := NewManager()
	stored := &ChannelBinding{
		Workspace:            "ws",
		Adapter:              "hermes",
		ChannelID:            "user-1",
		LastInboundMessageID: "msg-42",
	}
	mgr.currentBindings["hermes"] = stored
	adapter.manager = mgr
	mgr.RegisterSink(adapter)
	return &qqFileSendHarness{
		adapter: adapter,
		mgr:     mgr,
		stored:  stored,
		fake:    fake,
		tools:   NewToolManagerAdapter(mgr),
	}
}

func (h *qqFileSendHarness) sendFile(ctx context.Context, name, caption string) error {
	supported, err := h.tools.SendFileDirect(ctx, "hermes", tool.IMOutboundFile{
		Path:     "/tmp/" + name,
		Filename: name,
		MIME:     "text/plain",
		Data:     []byte("payload-" + name),
	}, caption)
	if err != nil {
		return err
	}
	if !supported {
		return fmt.Errorf("adapter reported file upload unsupported")
	}
	return nil
}

func (h *qqFileSendHarness) sendText(ctx context.Context, text string) error {
	return h.tools.SendDirect(ctx, "hermes", tool.IMOutboundEvent{Kind: "text", Text: text})
}

// snapshotBinding mirrors what ToolManagerAdapter.SendFileDirect and
// Manager.TriggerTyping do before dispatching: copy the live binding by value.
func (h *qqFileSendHarness) snapshotBinding() ChannelBinding {
	for _, b := range h.mgr.Snapshot().CurrentBindings {
		if b.Adapter == "hermes" {
			return b
		}
	}
	return ChannelBinding{}
}

func requireConsecutiveFrom(t *testing.T, label string, seqs []int, start int) {
	t.Helper()
	if len(seqs) == 0 {
		t.Fatalf("%s: no msg_seq recorded", label)
	}
	for i, s := range seqs {
		if s != start+i {
			t.Fatalf("%s: msg_seq values must be consecutive from %d, got %v", label, start, seqs)
		}
	}
}

// (a) Three sequential send_file calls to the same channel must use three
// distinct, consecutive msg_seq values and never trip QQ's dedup.
func TestQQSendFileSequentialMsgSeqDistinct(t *testing.T) {
	h := newQQFileSendHarness(t)
	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		if err := h.sendFile(ctx, fmt.Sprintf("seq-%d", i), ""); err != nil {
			t.Fatalf("sequential send %d: %v", i, err)
		}
	}
	seqs := h.fake.seqs()
	requireConsecutiveFrom(t, "sequential send_file", seqs, 1)
	if got := len(seqs); got != 3 {
		t.Fatalf("expected 3 accepted messages, got %d (%v)", got, seqs)
	}
	if n := h.fake.rejected(); n != 0 {
		t.Fatalf("QQ rejected %d message(s) as duplicates", n)
	}
	if got := h.stored.PassiveReplyCount; got != 3 {
		t.Fatalf("live PassiveReplyCount must be 3 after three sends, got %d", got)
	}
}

// (b) N concurrent send_file calls (parallel im tool calls) must still produce
// N distinct msg_seq values: the sequence has to be reserved atomically, not
// derived from a binding snapshot captured before the previous send recorded.
func TestQQSendFileConcurrentMsgSeqDistinct(t *testing.T) {
	h := newQQFileSendHarness(t)
	h.fake.uploadDelay = 15 * time.Millisecond // realistic upload latency widens the overlap window
	const n = 8
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		safego.Go("test.qq.sendfile.concurrent", func() {
			defer wg.Done()
			errs[i] = h.sendFile(context.Background(), fmt.Sprintf("par-%d", i), "")
		})
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent send %d failed: %v", i, err)
		}
	}
	seqs := h.fake.seqs()
	if len(seqs) != n {
		t.Fatalf("expected %d accepted messages, got %d (%v); QQ rejected %d as duplicates", n, len(seqs), seqs, h.fake.rejected())
	}
	sorted := append([]int(nil), seqs...)
	sort.Ints(sorted)
	for i, s := range sorted {
		if s != i+1 {
			t.Fatalf("concurrent sends must use msg_seq 1..%d exactly once, got %v (arrival order %v)", n, sorted, seqs)
		}
	}
	if n := h.fake.rejected(); n != 0 {
		t.Fatalf("QQ rejected %d message(s) as duplicates", n)
	}
	if got := h.stored.PassiveReplyCount; got != n {
		t.Fatalf("live PassiveReplyCount must be %d after %d sends, got %d", n, n, got)
	}
}

// (c) A text send followed by a file send (with caption) must not reuse the
// text send's msg_seq; the file and its caption continue the sequence.
func TestQQSendFileAfterTextDoesNotReuseSeq(t *testing.T) {
	h := newQQFileSendHarness(t)
	ctx := context.Background()
	if err := h.sendText(ctx, "hello from text"); err != nil {
		t.Fatalf("text send: %v", err)
	}
	textSeqs := h.fake.seqs()
	requireConsecutiveFrom(t, "text send", textSeqs, 1)
	if err := h.sendFile(ctx, "after-text", "caption"); err != nil {
		t.Fatalf("file send after text: %v", err)
	}
	all := h.fake.seqs()
	if len(all) != 3 {
		t.Fatalf("expected text + media + caption = 3 accepted messages, got %d (%v); QQ rejected %d", len(all), all, h.fake.rejected())
	}
	requireConsecutiveFrom(t, "text then file", all, 1)
	if all[1] == textSeqs[0] {
		t.Fatalf("file send reused the text send's msg_seq %d", all[1])
	}
	if got := h.stored.PassiveReplyCount; got != 3 {
		t.Fatalf("live PassiveReplyCount must be 3, got %d", got)
	}
}

// (d) Reproduces the "single send_file retried later is still rejected"
// symptom: the typing indicator fires from another goroutine with its own
// snapshot (Manager.TriggerTyping copies the binding by value) while the im
// tool already holds a pre-typing copy for the file send. Both used to derive
// msg_seq from PassiveReplyCount of their stale copies and collided.
func TestQQSendFileDoesNotCollideWithOverlappingTypingNotify(t *testing.T) {
	h := newQQFileSendHarness(t)
	ctx := context.Background()
	fileBinding := h.snapshotBinding()
	typingBinding := h.snapshotBinding()

	if err := h.adapter.TriggerTyping(ctx, typingBinding); err != nil {
		t.Fatalf("typing notify: %v", err)
	}
	if err := h.mgr.SendFileDirect(ctx, fileBinding, OutboundFile{
		Filename: "stale.txt",
		MIME:     "text/plain",
		Data:     []byte("payload"),
	}, ""); err != nil {
		t.Fatalf("file send with a pre-typing binding copy: %v", err)
	}
	seqs := h.fake.seqs()
	if len(seqs) != 2 {
		t.Fatalf("expected typing notify + media = 2 accepted messages, got %d (%v); QQ rejected %d", len(seqs), seqs, h.fake.rejected())
	}
	requireConsecutiveFrom(t, "typing then file", seqs, 1)
	if n := h.fake.rejected(); n != 0 {
		t.Fatalf("QQ rejected %d message(s) as duplicates", n)
	}
	if got := h.stored.PassiveReplyCount; got != 2 {
		t.Fatalf("live PassiveReplyCount must be 2, got %d", got)
	}
}
