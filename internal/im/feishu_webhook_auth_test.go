package im

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// Webhook mode (webhook_port set) with neither encrypt_key nor verification_token
// exposes an unauthenticated listener on :port: handleWebhook skips the signature
// check when encrypt_key is empty and skips the token check when verification_token
// is empty, so any POST that reaches the port reaches the agent. The constructor
// must refuse that configuration with a clear error so the adapter never starts.
func TestFeishuNewAdapter_WebhookWithoutAuthRefused(t *testing.T) {
	cases := []struct {
		name    string
		extra   map[string]any
		wantErr bool
	}{
		{
			name:    "webhook without secrets is refused",
			extra:   map[string]any{"app_id": "app", "app_secret": "secret", "webhook_port": "9000"},
			wantErr: true,
		},
		{
			name:    "webhook with verification_token only is allowed",
			extra:   map[string]any{"app_id": "app", "app_secret": "secret", "webhook_port": "9000", "verification_token": "vtok"},
			wantErr: false,
		},
		{
			name:    "webhook with encrypt_key only is allowed",
			extra:   map[string]any{"app_id": "app", "app_secret": "secret", "webhook_port": "9000", "encrypt_key": "ekey"},
			wantErr: false,
		},
		{
			name:    "websocket mode without secrets is allowed",
			extra:   map[string]any{"app_id": "app", "app_secret": "secret"},
			wantErr: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adapter, err := newFeishuAdapter("feishu", config.IMConfig{}, config.IMAdapterConfig{Extra: tc.extra}, nil)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("newFeishuAdapter returned unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				if adapter != nil {
					_ = adapter.Close()
				}
				t.Fatal("newFeishuAdapter accepted webhook mode without encrypt_key/verification_token")
			}
			for _, want := range []string{"encrypt_key", "verification_token"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name the missing setting %q", err, want)
				}
			}
		})
	}
}

// Even when the adapter struct is built without the constructor, Start must not
// open the listener: it publishes an error state and leaves the port closed.
func TestFeishuStart_WebhookWithoutAuthNeverListens(t *testing.T) {
	port := feishuAuthFreePort(t)

	mgr := NewManager()
	states := make(chan AdapterState, 16)
	mgr.SetOnUpdate(func(s StatusSnapshot) {
		for _, st := range s.Adapters {
			if st.Name != "feishu" {
				continue
			}
			select {
			case states <- st:
			default:
			}
		}
	})

	a := &feishuAdapter{name: "feishu", webhookPort: port, ctx: context.Background(),
		seenEvents: map[string]time.Time{}, seenNonces: map[string]time.Time{}, manager: mgr}
	a.Start(context.Background())
	defer a.Close()

	deadline := time.After(5 * time.Second)
	for {
		var st AdapterState
		select {
		case st = <-states:
		case <-deadline:
			t.Fatal("adapter never published an error state for unauthenticated webhook mode")
		}
		if st.Status != "error" {
			continue
		}
		if st.Healthy {
			t.Error("error state reported healthy")
		}
		if !strings.Contains(st.LastError, "encrypt_key") || !strings.Contains(st.LastError, "verification_token") {
			t.Errorf("LastError = %q, want it to name encrypt_key and verification_token", st.LastError)
		}
		break
	}

	a.mu.RLock()
	srv := a.httpServer
	a.mu.RUnlock()
	if srv != nil {
		t.Error("httpServer was created for unauthenticated webhook mode")
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatalf("port %d is in use: the unauthenticated webhook listener was opened (%v)", port, err)
	}
	_ = ln.Close()
}

func feishuAuthFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen on ephemeral port: %v", err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		t.Fatalf("unexpected listener address type %T", ln.Addr())
	}
	port := addr.Port
	_ = ln.Close()
	return port
}
