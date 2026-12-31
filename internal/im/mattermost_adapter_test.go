package im

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func TestMattermostAdapterConfig(t *testing.T) {
	tests := []struct {
		name    string
		extra   map[string]interface{}
		wantErr bool
	}{
		{
			name: "valid config",
			extra: map[string]interface{}{
				"url":   "https://mm.example.com",
				"token": "test-token-123",
			},
			wantErr: false,
		},
		{
			name:    "missing url and token",
			extra:   map[string]interface{}{},
			wantErr: true,
		},
		{
			name:    "missing url",
			extra:   map[string]interface{}{"token": "test"},
			wantErr: true,
		},
		{
			name:    "missing token",
			extra:   map[string]interface{}{"url": "https://mm.example.com"},
			wantErr: true,
		},
		{
			name: "with policies",
			extra: map[string]interface{}{
				"url":             "https://mm.example.com",
				"token":           "test-token",
				"require_mention": "false",
				"free_channels":   "ch1,ch2",
				"allowed_users":   "user1,user2",
				"reply_mode":      "thread",
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.IMConfig{}
			adapterCfg := config.IMAdapterConfig{
				Enabled: true,
				Extra:   tt.extra,
			}
			adapter, err := newMattermostAdapter("test-mm", cfg, adapterCfg, nil)
			if (err != nil) != tt.wantErr {
				t.Errorf("newMattermostAdapter() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr {
				if adapter == nil {
					t.Error("expected non-nil adapter")
					return
				}
				if adapter.baseURL == "" {
					t.Error("expected baseURL to be set")
				}
				if adapter.token == "" {
					t.Error("expected token to be set")
				}
			}
		})
	}
}

func TestMattermostMentionDetection(t *testing.T) {
	a := &mattermostAdapter{
		botUsername: "mybot",
		botUserID:   "abc123",
	}

	tests := []struct {
		text string
		want bool
	}{
		{"@mybot hello", true},
		{"@MYBOT hello", true},
		{"@abc123 hello", true},
		{"hello world", false},
		{"@otheruser hello", false},
		{"check out @mybot's work", true},
	}

	for _, tt := range tests {
		got := a.hasMention(tt.text)
		if got != tt.want {
			t.Errorf("hasMention(%q) = %v, want %v", tt.text, got, tt.want)
		}
	}
}

func TestMattermostStripMention(t *testing.T) {
	a := &mattermostAdapter{
		botUsername: "mybot",
		botUserID:   "abc123",
	}

	tests := []struct {
		input string
		want  string
	}{
		{"@mybot hello", "hello"},
		{"@MYBOT hello", "hello"},
		{"@abc123 hello world", "hello world"},
		{"@mybot @other hello", "@other hello"},
		{"no mention here", "no mention here"},
	}

	for _, tt := range tests {
		got := a.stripMention(tt.input)
		if got != tt.want {
			t.Errorf("stripMention(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestMattermostPlatformConstant(t *testing.T) {
	if PlatformMattermost != "mattermost" {
		t.Errorf("PlatformMattermost = %q, want %q", PlatformMattermost, "mattermost")
	}
}

func TestMattermostSendHandlesAllEventTypes(t *testing.T) {
	tests := []struct {
		name  string
		event OutboundEvent
		want  string
	}{
		{
			name:  "text event",
			event: OutboundEvent{Kind: OutboundEventText, Text: "hello world"},
			want:  "hello world",
		},
		{
			name:  "status event",
			event: OutboundEvent{Kind: OutboundEventStatus, Status: "Thinking..."},
			want:  "Thinking...",
		},
		{
			name: "tool call event",
			event: OutboundEvent{
				Kind: OutboundEventToolCall,
				ToolCall: &ToolCallInfo{
					ToolName: "edit_file",
					Args:     `{"file_path":"/tmp/test.go"}`,
					Lang:     "en",
				},
			},
			want: "",
		},
		{
			name: "tool result event",
			event: OutboundEvent{
				Kind:    OutboundEventToolResult,
				ToolRes: &ToolResultInfo{ToolName: "run_command", Result: "OK"},
			},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {

			got := defaultOutboundText(tt.event)
			if tt.want != "" && got != tt.want {
				t.Errorf("defaultOutboundText() = %q, want %q", got, tt.want)
			}

			if tt.want == "" && (tt.event.Kind == OutboundEventToolCall || tt.event.Kind == OutboundEventToolResult) {
				if got == "" {
					t.Errorf("defaultOutboundText() returned empty for %s — event type would be silently dropped", tt.name)
				}
			}
		})
	}
}

func TestMattermostParseCommaList(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{"a,b,c", 3},
		{"a, b , c", 3},
		{"", 0},
		{"single", 1},
		{",,,", 0},
	}

	for _, tt := range tests {
		got := parseCommaList(tt.input)
		if len(got) != tt.want {
			t.Errorf("parseCommaList(%q) = %d entries, want %d", tt.input, len(got), tt.want)
		}
	}
}

// newMattermostInboundHarness wires a Manager whose bridge records what
// handleWSEvent delivers for the adapter's bound channel, so event tests
// assert "delivered" / "dropped" instead of only "no panic".
func newMattermostInboundHarness(t *testing.T, a *mattermostAdapter, boundChannel string) *stubInboundBridge {
	t.Helper()
	a.name = "mm"
	if a.seen == nil {
		a.seen = make(map[string]time.Time)
	}
	mgr := NewManager()
	bridge := &stubInboundBridge{}
	mgr.bridge = bridge
	mgr.bindingStore = mustTestBindingStore(t)
	mgr.BindSession(SessionBinding{Workspace: "/ws-mm", SessionID: "sess-mm"})
	mgr.currentBindings["mm"] = &ChannelBinding{
		Workspace: "/ws-mm",
		Platform:  PlatformMattermost,
		Adapter:   "mm",
		ChannelID: boundChannel,
	}
	a.manager = mgr
	return bridge
}

func mattermostPostedEvent(postID, userID, channelID, channelType, message string) map[string]any {
	return map[string]any{
		"event": "posted",
		"data": map[string]any{
			"post":         fmt.Sprintf(`{"id":%q,"user_id":%q,"message":%q,"channel_id":%q}`, postID, userID, message, channelID),
			"channel_type": channelType,
			"sender_name":  "testuser",
		},
	}
}

func TestMattermostWSEventParsing(t *testing.T) {
	a := &mattermostAdapter{botUserID: "bot123", botUsername: "testbot"}
	bridge := newMattermostInboundHarness(t, a, "ch1")

	a.handleWSEvent(context.Background(), mattermostPostedEvent("p1", "user1", "ch1", "O", "my message"))

	if got := bridge.count(); got != 1 {
		t.Fatalf("posted event must be delivered once, got %d inbound", got)
	}
	received := bridge.last()
	if received.Text != "my message" || received.Envelope.ChannelID != "ch1" || received.Envelope.SenderID != "user1" || received.Envelope.SenderName != "testuser" {
		t.Fatalf("parsed envelope = %+v, want text/channel/sender from the post", received.Envelope)
	}

	// The bot's own post is dropped before it reaches the bridge.
	a.handleWSEvent(context.Background(), mattermostPostedEvent("p2", "bot123", "ch1", "O", "my own message"))
	if got := bridge.count(); got != 1 {
		t.Fatalf("the bot's own post must be dropped, got %d inbound", got)
	}
}

func TestMattermostRequireMentionPolicy(t *testing.T) {
	a := &mattermostAdapter{
		botUserID:      "bot123",
		botUsername:    "testbot",
		requireMention: true,
		freeChannels:   []string{"free-ch"},
		seen:           make(map[string]time.Time),
	}

	tests := []struct {
		name         string
		channelType  string
		channelID    string
		message      string
		shouldIgnore bool
	}{
		{"DM no mention needed", "D", "dm1", "hello", false},
		{"Channel with mention", "O", "ch1", "@testbot hello", false},
		{"Channel without mention", "O", "ch1", "hello", true},
		{"Free channel no mention", "O", "free-ch", "hello", false},
		{"Group without mention", "G", "grp1", "hello", true},
		{"Group with mention", "G", "grp1", "@testbot hello", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a.seen = make(map[string]time.Time)
			// Bound to the row's channel so only the mention policy can drop it.
			bridge := newMattermostInboundHarness(t, a, tt.channelID)

			a.handleWSEvent(context.Background(), mattermostPostedEvent("p-"+tt.name, "user1", tt.channelID, tt.channelType, tt.message))

			want := 1
			if tt.shouldIgnore {
				want = 0
			}
			if got := bridge.count(); got != want {
				t.Fatalf("delivered %d inbound, want %d (shouldIgnore=%v)", got, want, tt.shouldIgnore)
			}
		})
	}
}
