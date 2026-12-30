package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime/debug"
	"time"

	"github.com/topcheer/ggcode/internal/memreclaim"
	"github.com/topcheer/ggcode/internal/shareurl"
)

type RuntimeStatusProvider interface {
	RuntimeSessionID() string
	RuntimePermissionMode() string
	RuntimeVendor() string
	RuntimeEndpoint() string
	RuntimeModel() string
	RuntimeLanguage() string
	RuntimeContextWindow() int
	RuntimeMaxTokens() int
	RuntimeIMAdapters() []RuntimeIMAdapterInfo
	RuntimeMobile() RuntimeMobileInfo
	RuntimeEtunnel() RuntimeEtunnelInfo
}

type RuntimeIMAdapterInfo struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Online   bool   `json:"online"`
	Muted    bool   `json:"muted"`
	Channel  string `json:"channel,omitempty"`
}

type RuntimeMobileInfo struct {
	Connected   bool   `json:"connected"`
	RelayURL    string `json:"relay_url,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	ConnectCode string `json:"connect_code,omitempty"`
}

// RuntimeEtunnelInfo reports the standalone etunnel share channel
// (/et on|off|show): the public https URL mapping this session's webui
// when the tunnel is active. Distinct from the mobile tunnel above.
type RuntimeEtunnelInfo struct {
	Active    bool   `json:"active"`
	URL       string `json:"url,omitempty"`
	Subdomain string `json:"subdomain,omitempty"`
}

type RuntimeTool struct {
	Provider RuntimeStatusProvider
}

func (t RuntimeTool) Name() string { return "runtime" }

func (t RuntimeTool) Description() string {
	return "Query runtime status: session ID, process PID, permission mode, provider/model, language, process memory and GC state, IM adapter status, and mobile tunnel connection. Read-only, always allowed."
}

func (t RuntimeTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {},
		"additionalProperties": false
	}`)
}

func (t RuntimeTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	if t.Provider == nil {
		return Result{IsError: true, Content: "Runtime status provider is not configured."}, nil
	}

	var sb fmt.Stringer
	sb = runtimeStatusFormatter{p: t.Provider}

	return Result{Content: sb.String()}, nil
}

type runtimeStatusFormatter struct {
	p RuntimeStatusProvider
}

func (f runtimeStatusFormatter) String() string {
	p := f.p
	var b []byte
	b = append(b, "Runtime Status:\n"...)

	b = append(b, fmt.Sprintf("  Session ID: %s\n", p.RuntimeSessionID())...)
	b = append(b, fmt.Sprintf("  PID: %d\n", os.Getpid())...)
	b = append(b, fmt.Sprintf("  Permission mode: %s\n", p.RuntimePermissionMode())...)
	b = append(b, fmt.Sprintf("  Vendor: %s\n", p.RuntimeVendor())...)
	b = append(b, fmt.Sprintf("  Endpoint: %s\n", p.RuntimeEndpoint())...)
	b = append(b, fmt.Sprintf("  Model: %s\n", p.RuntimeModel())...)
	b = append(b, fmt.Sprintf("  Language: %s\n", p.RuntimeLanguage())...)
	if cw := p.RuntimeContextWindow(); cw > 0 {
		b = append(b, fmt.Sprintf("  Context window: %d\n", cw)...)
	}
	if mt := p.RuntimeMaxTokens(); mt > 0 {
		b = append(b, fmt.Sprintf("  Max output tokens: %d\n", mt)...)
	}

	// The process's memory right now (a ~100 µs ReadMemStats). The full
	// reading - runtime/metrics, heap by allocation site, goroutines by
	// seat - is served live at /api/observe of this process (ggcode observe).
	snap := memreclaim.Take()
	gogc := fmt.Sprint(memreclaim.GCPercent())
	if memreclaim.GCPercent() < 0 {
		gogc = "off"
	}
	b = append(b, "Memory:\n"...)
	b = append(b, fmt.Sprintf("  Heap in use: %s   heap allocated: %s   reserved from OS: %s\n", memreclaim.MiB(snap.HeapInuse), memreclaim.MiB(snap.HeapAlloc), memreclaim.MiB(snap.Sys))...)
	if snap.Native.FootprintBytes > 0 {
		b = append(b, fmt.Sprintf("  Process footprint (OS): %s\n", memreclaim.MiB(snap.Native.FootprintBytes))...)
	}
	b = append(b, fmt.Sprintf("  GC: GOGC %s, soft limit %s, %d cycles, %d goroutines\n", gogc, memreclaim.MiB(uint64(max(debug.SetMemoryLimit(-1), 0))), snap.NumGC, snap.Goroutines)...)
	b = append(b, fmt.Sprintf("  Live fine-grained data: GET /api/observe/snapshot on this process (ggcode observe get %d)\n", os.Getpid())...)

	adapters := p.RuntimeIMAdapters()
	if len(adapters) == 0 {
		b = append(b, "  IM adapters: none configured\n"...)
	} else {
		b = append(b, fmt.Sprintf("  IM adapters (%d):\n", len(adapters))...)
		for _, a := range adapters {
			status := "offline"
			if a.Online {
				status = "online"
			}
			if a.Muted {
				status = "muted"
			}
			ch := a.Channel
			if ch == "" {
				ch = "(no channel bound)"
			}
			b = append(b, fmt.Sprintf("    - %s [%s]: %s, channel: %s\n", a.Name, a.Platform, status, ch)...)
		}
	}

	mobile := p.RuntimeMobile()
	if mobile.Connected {
		b = append(b, "  Mobile: connected\n"...)
		if mobile.SessionID != "" {
			b = append(b, fmt.Sprintf("    Session: %s\n", mobile.SessionID)...)
		}
		if mobile.RelayURL != "" {
			// The share URL carries the phone's auth ticket; the tool output
			// reaches the model, transcripts and peer summaries.
			b = append(b, fmt.Sprintf("    Relay: %s\n", shareurl.Redact(mobile.RelayURL))...)
		}
		if mobile.ConnectCode != "" {
			b = append(b, fmt.Sprintf("    Connect code: %s\n", mobile.ConnectCode)...)
		}
	} else {
		b = append(b, "  Mobile: not connected\n"...)
	}

	et := p.RuntimeEtunnel()
	if et.Active {
		b = append(b, "  Etunnel: active\n"...)
		if et.URL != "" {
			b = append(b, fmt.Sprintf("    URL: %s\n", et.URL)...)
		}
		if et.Subdomain != "" {
			b = append(b, fmt.Sprintf("    Subdomain: %s\n", et.Subdomain)...)
		}
	}

	b = append(b, fmt.Sprintf("  Timestamp: %s\n", time.Now().Format(time.RFC3339))...)

	return string(b)
}
