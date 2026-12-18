package provider

import (
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

func responsesUnderlyingTransport(t *testing.T, p *OpenAIResponsesProvider) (*http.Transport, time.Duration) {
	t.Helper()
	tr := p.httpClient.Transport
	if tr == nil {
		t.Fatal("responses provider has no transport: proxy / idle-timeout settings are bypassed")
	}
	idle := time.Duration(0)
	if it, ok := tr.(*idleTimeoutTransport); ok {
		idle = it.timeout
		tr = it.base
	}
	ht, ok := tr.(*http.Transport)
	if !ok {
		t.Fatalf("underlying transport is %T, want *http.Transport", tr)
	}
	return ht, idle
}

// The Responses stream client was a bare http.Client: no proxy, no dial /
// header timeouts, no stream idle-read timeout (a stalled SSE body hung until
// the context deadline). It must share the chat stream's transport.
func TestResponsesProviderUsesProviderTransport(t *testing.T) {
	t.Setenv("GGCODE_STREAM_IDLE_TIMEOUT", "7")

	p := NewOpenAIResponsesProvider("k", "gpt-5", 0, "http://localhost")
	ht, idle := responsesUnderlyingTransport(t, p)
	if idle != 7*time.Second {
		t.Fatalf("stream idle timeout = %v, want 7s from GGCODE_STREAM_IDLE_TIMEOUT", idle)
	}
	if ht.ResponseHeaderTimeout != providerResponseHeaderTimeout || ht.TLSHandshakeTimeout != providerTLSHandshakeTimeout {
		t.Fatalf("response-header/TLS timeouts = %v/%v, want %v/%v",
			ht.ResponseHeaderTimeout, ht.TLSHandshakeTimeout, providerResponseHeaderTimeout, providerTLSHandshakeTimeout)
	}
	// proxy: the same system/smart proxy resolver the chat transport uses
	// (HTTP(S)_PROXY / NO_PROXY / OS proxy settings). The env cache of
	// ProxyFromEnvironment is process-wide, so the wiring is asserted
	// structurally rather than through a live proxy env.
	if ht.Proxy == nil {
		t.Fatal("responses transport has no proxy function: HTTP(S)_PROXY is ignored")
	}
	if reflect.ValueOf(ht.Proxy).Pointer() != reflect.ValueOf(util.SmartProxyFunc()).Pointer() {
		t.Fatal("responses transport proxy resolver differs from the provider transport's SmartProxyFunc")
	}
	if p.httpClient.Timeout != 0 {
		t.Fatalf("client Timeout = %v, want 0 (streaming responses must not be cut off)", p.httpClient.Timeout)
	}
}

// Same transport policy as the chat stream's provider transport.
func TestResponsesProviderTransportMatchesChatTransport(t *testing.T) {
	p := NewOpenAIResponsesProvider("k", "gpt-5", 0, "http://localhost")
	ht, _ := responsesUnderlyingTransport(t, p)
	chat := newProviderHTTPTransport()
	if it, ok := chat.(*idleTimeoutTransport); ok {
		chat = it.base
	}
	cht, ok := chat.(*http.Transport)
	if !ok {
		t.Fatalf("chat transport is %T", chat)
	}
	if ht.ResponseHeaderTimeout != cht.ResponseHeaderTimeout || ht.IdleConnTimeout != cht.IdleConnTimeout ||
		ht.MaxIdleConnsPerHost != cht.MaxIdleConnsPerHost || ht.DialContext == nil {
		t.Fatalf("responses transport timeouts/pool differ from the chat transport: %+v vs %+v", ht, cht)
	}
}
