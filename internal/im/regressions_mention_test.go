// mention regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from zz_issue2719_test.go ----

func TestIssue2719ShortLocalPartRequiresBoundary(t *testing.T) {
	a := &matrixAdapter{userID: "@al:example.com"}
	tests := []struct {
		name string
		body string
		want bool
	}{
		{"real mention passes", "@al please review the plan", true},
		{"longer handle is not this bot", "请问 @alex 这个方案可行吗", false},
		{"substring word not a mention", "this is the usual final call", false},
		{"full userID still matches", "ping @al:example.com now", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := a.hasMention(tt.body, map[string]any{}); got != tt.want {
				t.Errorf("hasMention(%q) = %v, want %v", tt.body, got, tt.want)
			}
		})
	}
}

func TestIssue2719StripMentionWordBoundary(t *testing.T) {
	a := &matrixAdapter{userID: "@al:example.com"}
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"longer handle untouched", "@alex 的方案", "@alex 的方案"},
		{"real mention stripped", "@al thanks", "thanks"},
		{"substring word untouched", "usually final", "usually final"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := a.stripMention(tt.input); got != tt.want {
				t.Errorf("stripMention(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

// ---- from zz_issue2749_test.go ----

func TestIssue2749_NonWordEndingLocalpartMention(t *testing.T) {
	nonWordEndings := []string{"bot-", "x=", "dev+", "a.", "u/"}
	for _, lp := range nonWordEndings {
		a := &matrixAdapter{userID: "@" + lp + ":matrix.org"}
		body := "@" + lp + " help me check the build"
		if !a.hasMention(body, nil) {
			t.Errorf("hasMention(%q) = false for localpart %q - mention silently dropped", body, lp)
		}
		stripped := a.stripMention(body)
		if strings.Contains(stripped, "@"+lp) {
			t.Errorf("stripMention left %q in %q", "@"+lp, stripped)
		}
	}
}

func TestIssue2749_PrefixConfusionStillRefused(t *testing.T) {

	for _, tc := range []struct{ localPart, body string }{
		{"al", "@alex hello"},
		{"bot", "@bot.a hello"},
		{"dev", "@dev+x hello"},
	} {
		a := &matrixAdapter{userID: "@" + tc.localPart + ":matrix.org"}
		if a.hasMention(tc.body, nil) {
			t.Errorf("hasMention(%q) must stay false for localpart %q (prefix of another user)", tc.body, tc.localPart)
		}
		stripped := a.stripMention(tc.body)
		if stripped != tc.body {
			t.Errorf("stripMention(%q) mangled to %q - longer handle must stay intact", tc.body, stripped)
		}
	}
}

func TestIssue2749_WordEndingLocalpartUnchanged(t *testing.T) {

	a := &matrixAdapter{userID: "@al:matrix.org"}
	if !a.hasMention("@al do it", nil) {
		t.Errorf("plain word-ending mention must still match")
	}
	if a.hasMention("@alex do it", nil) {
		t.Errorf("prefix confusion regression")
	}
}

func TestIssue2749_MixedCaseLocalpart(t *testing.T) {

	a := &matrixAdapter{userID: "@Bot-:matrix.org"}
	if !a.hasMention("@Bot- check the build", nil) {
		t.Errorf("mixed-case non-word-ending mention must match")
	}
	if !a.hasMention("hey @BOT- run tests", nil) {
		t.Errorf("uppercase body mention of mixed-case localpart must match")
	}
	b := &matrixAdapter{userID: "@Al:matrix.org"}
	if !b.hasMention("@al do it", nil) {
		t.Errorf("lowercase body mention of uppercase localpart must match")
	}
	if got := a.stripMention("@Bot- check the build"); got != "check the build" {
		t.Errorf("stripMention mixed-case = %q, want %q", got, "check the build")
	}
}

// ---- from zz_issue4322_mattermost_mention_test.go ----

func TestIssue4322HasMentionTrailingDashOrDot(t *testing.T) {
	a := &mattermostAdapter{botUsername: "dev-", botUserID: "abc123"}

	cases := []struct {
		name string
		text string
		want bool
	}{
		{"trailing dash username", "@dev- 帮我看下日志", true},
		{"trailing dash at end of text", "@dev-", true},
		{"uppercase mention", "@DEV- x", true},
		{"trailing dot is not our bot", "@ops1. hello", false},
		{"user id mention", "@abc123 ping", true},
		{"embedded not a mention", "email dev@example.com", false},
		{"plain text", "hello world", false},
	}

	for _, c := range cases {
		if got := a.hasMention(c.text); got != c.want {
			t.Errorf("%s: hasMention(%q) = %v, want %v", c.name, c.text, got, c.want)
		}
	}

	b := &mattermostAdapter{botUsername: "ops1."}
	if !b.hasMention("@ops1. hello") {
		t.Error("hasMention must match a username ending in '.'")
	}
	if b.hasMention("@ops1.xyz hello") {
		t.Error("hasMention must NOT fire when '.' is a prefix of a longer username")
	}
}

func TestIssue4322ShortNameGuardPreserved(t *testing.T) {
	a := &mattermostAdapter{botUsername: "al"}

	if a.hasMention("@alex hello") {
		t.Error("short name 'al' must not match '@alex' (#963)")
	}
	if !a.hasMention("@al hello") {
		t.Error("'@al' alone must match")
	}
	if a.hasMention("@alice.") {
		t.Error("'@alice.' must not match bot 'al' (continuation bytes)")
	}
}

func TestIssue4322StripMention(t *testing.T) {
	a := &mattermostAdapter{botUsername: "dev-", botUserID: "abc123"}

	cases := []struct {
		name string
		text string
		want string
	}{
		{"trailing dash stripped", "@dev- 帮我看下日志", "帮我看下日志"},
		{"uppercase mention stripped, body case kept", "@DEV- Keep This", "Keep This"},
		{"user id stripped", "@abc123 ping me", "ping me"},
		{"longer username not carved (#963)", "@alex is here", "@alex is here"},
		{"no mention untouched", "plain text", "plain text"},

		{"mid-text mention stripped", "hey @dev- check this", "hey  check this"},
	}

	for _, c := range cases {
		if got := a.stripMention(c.text); got != c.want {
			t.Errorf("%s: stripMention(%q) = %q, want %q", c.name, c.text, got, c.want)
		}
	}
}

// ---- from zz_issue540_fix_test.go ----

type errBridge540 struct {
	mu    sync.Mutex
	calls int
	err   error
}

func (b *errBridge540) SubmitInboundMessage(_ context.Context, _ InboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	return b.err
}

func newManagerWithBinding540(bridge Bridge, store BindingStore) *Manager {
	m := NewManager()
	m.bridge = bridge
	m.bindingStore = store
	m.BindSession(SessionBinding{Workspace: "ws", SessionID: "sess-1"})
	m.currentBindings["slack"] = &ChannelBinding{
		Workspace: "ws",
		Adapter:   "slack",
		ChannelID: "C1",
	}
	return m
}

func TestHandleInboundDedupRollbackOnEarlyFailures(t *testing.T) {
	cases := []struct {
		name    string
		setup   func(*Manager)
		wantErr error
	}{
		{"no session", func(m *Manager) { m.session = nil }, ErrNoSessionBound},
		{"no binding", func(m *Manager) { delete(m.currentBindings, "slack") }, ErrNoChannelBound},
		{"no bridge", func(m *Manager) { m.bridge = nil }, ErrNoBridge},
		{"channel denied", func(m *Manager) {
			m.currentBindings["slack"] = &ChannelBinding{Workspace: "ws", Adapter: "slack", ChannelID: "OTHER"}
		}, ErrInboundChannelDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newManagerWithBinding540(&errBridge540{}, nil)
			tc.setup(m)
			msg := InboundMessage{Envelope: Envelope{Adapter: "slack", ChannelID: "C1", MessageID: "m1"}}
			if err := m.HandleInbound(context.Background(), msg); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %v, want %v", err, tc.wantErr)
			}
			m.mu.RLock()
			_, marked := m.seenMessages["slack:m1"]
			m.mu.RUnlock()
			if marked {
				t.Fatalf("dedup mark leaked on failure path %q: message will be lost on redelivery", tc.name)
			}
		})
	}
}

func TestSlackStripBotMention(t *testing.T) {
	a := &slackAdapter{}
	a.mu.Lock()
	a.botUserID = "U123BOT"
	a.mu.Unlock()
	cases := []struct {
		in, want string
	}{
		{"<@U123BOT> /status", "/status"},
		{"<@U123BOT> y", "y"},
		{"<@U123BOT>    hello world", "hello world"},
		{"<@U123BOT|ggcode> run tests", "run tests"},
		{"<@U123BOT><@U123BOT> /deploy", "/deploy"},
		{"hey <@U999USER> check this", "hey <@U999USER> check this"},
		{"plain text", "plain text"},
		{"", ""},
	}
	for _, tc := range cases {
		got := strings.TrimSpace(a.stripBotMention(tc.in))
		if got != tc.want {
			t.Errorf("stripBotMention(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSlackStripBotMentionEmptyBotID(t *testing.T) {
	a := &slackAdapter{}
	if got := a.stripBotMention("<@U123> hi"); got != "<@U123> hi" {
		t.Fatalf("expected no stripping without botUserID, got %q", got)
	}
}

func TestBackoffForResetsOnCleanDisconnect(t *testing.T) {
	backoffs := []time.Duration{3 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}
	delay, attempt := backoffFor(nil, 3, backoffs)
	if delay != backoffs[0] || attempt != 1 {
		t.Fatalf("clean disconnect should reset backoff: got delay=%v attempt=%d, want %v/1", delay, attempt, backoffs[0])
	}
	delay, attempt = backoffFor(errors.New("conn reset"), 2, backoffs)
	if delay != backoffs[2] || attempt != 3 {
		t.Fatalf("error should advance backoff: got delay=%v attempt=%d, want %v/3", delay, attempt, backoffs[2])
	}

	delay, attempt = backoffFor(errors.New("x"), 9, backoffs)
	if delay != backoffs[len(backoffs)-1] || attempt != 10 {
		t.Fatalf("backoff should cap: got delay=%v attempt=%d", delay, attempt)
	}
}

type fakeFeishuTransport540 struct {
	mu    sync.Mutex
	calls int
	fail  int
}

func (t *fakeFeishuTransport540) RoundTrip(r *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.calls++
	n := t.calls
	t.mu.Unlock()
	body := `{"code":0,"tenant_access_token":"t-xyz","expire":7200}`
	if n <= t.fail {
		body = `{"code":99991668,"msg":"internal"}`
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Proto:      "HTTP/1.1",
		ProtoMajor: 1,
		ProtoMinor: 1,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func TestFeishuFetchTokenWithRetrySucceedsAfterFailures(t *testing.T) {
	transport := &fakeFeishuTransport540{fail: 2}
	a := &feishuAdapter{
		name:       "test",
		appID:      "app",
		appSecret:  "sec",
		httpClient: &http.Client{Transport: transport},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.fetchTokenWithRetry(ctx, []time.Duration{time.Millisecond, 2 * time.Millisecond}); err != nil {
		t.Fatalf("expected retry loop to succeed: %v", err)
	}
	a.mu.RLock()
	tok := a.token
	a.mu.RUnlock()
	if tok != "t-xyz" {
		t.Fatalf("token not set after retry success: %q", tok)
	}
	transport.mu.Lock()
	calls := transport.calls
	transport.mu.Unlock()
	if calls != 3 {
		t.Fatalf("expected 3 token attempts (2 fail + 1 ok), got %d", calls)
	}
}

type slowFeishuTransport540 struct{}

func (slowFeishuTransport540) RoundTrip(r *http.Request) (*http.Response, error) {
	select {
	case <-r.Context().Done():
		return nil, r.Context().Err()
	case <-time.After(200 * time.Millisecond):
	}
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK",
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header:  make(http.Header),
		Body:    io.NopCloser(strings.NewReader(`{"code":0,"tenant_access_token":"t"}`)),
		Request: r,
	}, nil
}

func TestFeishuFetchTokenWithRetryContextCancel(t *testing.T) {
	a := &feishuAdapter{
		name: "test", appID: "app", appSecret: "sec",
		httpClient: &http.Client{Transport: slowFeishuTransport540{}},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := a.fetchTokenWithRetry(ctx, []time.Duration{time.Millisecond}); err == nil {
		t.Fatal("expected ctx cancellation to abort retry loop")
	}
}

func tgEntities540(pairs ...[2]int) []any {
	out := make([]any, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, map[string]any{
			"type": "mention",
			"offset": func() any {
				if p[0] < 1000000 {
					return float64(p[0])
				}
				return p[0]
			}(),
			"length": func() any {
				if p[1] < 1000000 {
					return float64(p[1])
				}
				return p[1]
			}(),
		})
	}
	return out
}

func TestTGStripBotMentionEntitiesExact(t *testing.T) {

	ents := tgEntities540([2]int{0, 4}, [2]int{5, 8})
	got := tgStripBotMention("@dev @devops status", "dev", ents)
	if got != "@devops status" {
		t.Fatalf("entity-based strip = %q, want %q", got, "@devops status")
	}
}

func TestTGStripBotMentionFallbackWordBoundary(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"@dev /status", "/status"},
		{"@devops status", "@devops status"},
		{"dev@devtools.com", "dev@devtools.com"},
		{"hi @dev run tests", "hi run tests"},
		{"@dev", ""},
	}
	for _, tc := range cases {
		if got := tgStripBotMention(tc.in, "dev", nil); got != tc.want {
			t.Errorf("fallback strip(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestTGStripBotMentionEntitiesNoBotMention(t *testing.T) {

	ents := tgEntities540([2]int{0, 8})
	if got := tgStripBotMention("@devops go", "dev", ents); got != "@devops go" {
		t.Fatalf("entities without bot mention must not alter text: %q", got)
	}
}

func TestTGStripBotMentionUTF16Offsets(t *testing.T) {

	ents := tgEntities540([2]int{3, 4})
	got := tgStripBotMention("\u26a0\ufe0f @dev run", "dev", ents)
	if got != "\u26a0\ufe0f run" {
		t.Fatalf("UTF-16 offset handling wrong: %q", got)
	}
}

// ---- from zz_mention_boundary_4322_test.go ----

func TestMentionBoundaryUsernameCharsetName(t *testing.T) {
	cases := []struct {
		bot     string
		name    string
		text    string
		wantHit bool
	}{
		{"dev-", "trailing dash", "@dev- help with logs", true},
		{"dev-", "trailing dash end-of-text", "ping @dev-", true},
		{"ops1.", "trailing dot", "@ops1. check logs", true},
		{"al", "plain name mention", "@al hello", true},
		{"al", "substring no false hit", "@alex hello", false},
		{"dev", "longer username no carve", "@dev-extra text", false},
		{"dev-", "no mention", "hello world", false},
	}
	for _, c := range cases {
		a := &mattermostAdapter{botUsername: c.bot}
		if got := a.hasMention(c.text); got != c.wantHit {
			t.Errorf("bot=%q case=%q hasMention(%q) = %v, want %v", c.bot, c.name, c.text, got, c.wantHit)
		}
	}
}

func TestStripMentionBoundaryPreservesSeparator(t *testing.T) {
	a := &mattermostAdapter{botUsername: "dev-"}
	if got := a.stripMention("@dev- help with logs"); got != "help with logs" {
		t.Errorf("strip = %q, want %q", got, "help with logs")
	}
	b := &mattermostAdapter{botUsername: "al"}
	if got := b.stripMention("@al hello there"); got != "hello there" {
		t.Errorf("strip = %q, want %q", got, "hello there")
	}

	if got := b.stripMention("@alex hello"); got != "@alex hello" {
		t.Errorf("strip = %q, want unchanged %q", got, "@alex hello")
	}
}
