package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sashabaranov/go-openai"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/auth/authtest"
	"github.com/topcheer/ggcode/internal/version"
)

var devEcoChatIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

type devEcoSeenRequest struct {
	path   string
	auth   string
	chatID string
	lang   string
	body   string
}

// stubDevEco points the channel at two local servers standing in for the model
// endpoint and the token endpoint.
func stubDevEco(t *testing.T, maas, tokens, configDir string) {
	t.Helper()
	oldHost, oldSource := devEcoMaaSHost, devEcoTokenSource
	devEcoMaaSHost = strings.TrimPrefix(maas, "http://")
	devEcoTokenSource = func() *auth.DevEcoTokenSource {
		return auth.NewDevEcoTokenSource(tokens, configDir)
	}
	t.Cleanup(func() { devEcoMaaSHost, devEcoTokenSource = oldHost, oldSource })
}

func newDevEcoTokenServer(t *testing.T, mints *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(mints, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"status":true,"userInfo":{"accessToken":"access-%d"}}`, n)
	}))
}

func newDevEcoServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func newDevEcoTestProvider(apiKey string) *OpenAIProvider {
	cfg := openai.DefaultConfig(apiKey)
	cfg.BaseURL = "http://" + devEcoMaaSHost + devEcoMaaSPath
	return NewOpenAIProviderWithConfig(cfg, apiKey, "DeepSeek-V4.1-Flash-1017", 1024, "deveco")
}

func devEcoCompletion(t *testing.T, apiKey string) (openai.ChatCompletionResponse, error) {
	t.Helper()
	return newDevEcoTestProvider(apiKey).client.CreateChatCompletion(context.Background(), openai.ChatCompletionRequest{
		Model:    "DeepSeek-V4.1-Flash-1017",
		Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "Reply with OK."}},
		Stream:   false,
	})
}

func TestIsDevEcoEndpoint(t *testing.T) {
	cases := map[string]bool{
		"https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2":              true,
		"https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2/":             true,
		"https://CN.DevecoStudio.Huawei.com/sse/codeGenie/maas/v2":              true,
		"https://cn.devecostudio.huawei.com/sse/codeGenie/maas/v2proxy":         false,
		"https://cn.devecostudio.huawei.com/api/v1":                             false,
		"https://cn.devecostudio.huawei.com.evil.example/sse/codeGenie/maas/v2": false,
		"https://api.openai.com/v1":                                             false,
		"not a url":                                                             false,
		"":                                                                      false,
	}
	for baseURL, want := range cases {
		if got := isDevEcoEndpoint(baseURL); got != want {
			t.Errorf("isDevEcoEndpoint(%q) = %v, want %v", baseURL, got, want)
		}
	}
}

func TestDevEcoTransportSendsWhatTheChannelRequires(t *testing.T) {
	var mints int32
	tokens := newDevEcoTokenServer(t, &mints)
	defer tokens.Close()
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))

	var mu sync.Mutex
	var seen []devEcoSeenRequest
	maas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, devEcoSeenRequest{
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			chatID: r.Header.Get("Chat-Id"),
			lang:   r.Header.Get("lang"),
			body:   string(body),
		})
		attempt := len(seen)
		mu.Unlock()
		// A plain-JSON request: the channel serves those from its no-stream path.
		if r.URL.Path != devEcoNoStreamPath {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		if attempt == 1 {
			// The token the provider was built with has lapsed.
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"DeepSeek-V4.1-Flash-1017","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	}))
	defer maas.Close()

	stubDevEco(t, maas.URL, tokens.URL, dir)
	resp, err := devEcoCompletion(t, "lapsed-token")
	if err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}
	if len(resp.Choices) != 1 || resp.Choices[0].Message.Content != "OK" {
		t.Fatalf("response = %+v, want one choice saying OK", resp.Choices)
	}

	// Two attempts, both on the no-stream path: the cached token, then a freshly minted one after the 401.
	if len(seen) != 2 {
		t.Fatalf("the endpoint saw %d request(s), want 2", len(seen))
	}
	for i := range seen {
		if seen[i].path != devEcoNoStreamPath {
			t.Fatalf("attempt %d went to %s, want %s", i+1, seen[i].path, devEcoNoStreamPath)
		}
	}
	if seen[0].auth != "Bearer access-1" || seen[1].auth != "Bearer access-2" {
		t.Fatalf("authorization = %q then %q, want the cached token then a new one", seen[0].auth, seen[1].auth)
	}
	if mints != 2 {
		t.Fatalf("tokens minted = %d, want 2", mints)
	}
	if !devEcoChatIDPattern.MatchString(seen[0].chatID) || seen[0].chatID != seen[1].chatID {
		t.Fatalf("Chat-Id = %q then %q, want one 32-hex id for the conversation", seen[0].chatID, seen[1].chatID)
	}
	if seen[0].lang != "en" || seen[1].lang != "en" {
		t.Fatalf("lang = %q, %q; want en", seen[0].lang, seen[1].lang)
	}
	if seen[0].body == "" || seen[0].body != seen[1].body {
		t.Fatalf("the retried request differs from the first one")
	}
}

func TestDevEcoTransportKeepsAConversationIDPerProvider(t *testing.T) {
	a := newDevEcoRoundTripper(nil, "")
	b := newDevEcoRoundTripper(nil, "")
	if !devEcoChatIDPattern.MatchString(a.chatID) || !devEcoChatIDPattern.MatchString(b.chatID) {
		t.Fatalf("chat ids = %q, %q; want 32 hex each", a.chatID, b.chatID)
	}
	if a.chatID == b.chatID {
		t.Fatal("two providers were given the same conversation id")
	}
}

func TestDevEcoTransportWithoutALoginNamesTheFix(t *testing.T) {
	var mints int32
	tokens := newDevEcoTokenServer(t, &mints)
	defer tokens.Close()
	var hits int32
	maas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer maas.Close()

	stubDevEco(t, maas.URL, tokens.URL, t.TempDir())
	_, err := devEcoCompletion(t, "")
	if err == nil || !strings.Contains(err.Error(), "deveco auth login") {
		t.Fatalf("error = %v, want it to name `deveco auth login`", err)
	}
	if hits != 0 || mints != 0 {
		t.Fatalf("endpoint hits = %d, mints = %d; want nothing sent without a login", hits, mints)
	}
}

func TestDevEcoTransportFallsBackToAStaticAPIKey(t *testing.T) {
	// A static api_key on the endpoint still works where the CLI login is absent.
	var mu sync.Mutex
	var authz string
	maas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		authz = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}]}`)
	}))
	defer maas.Close()

	stubDevEco(t, maas.URL, "http://127.0.0.1:1", t.TempDir())
	if _, err := devEcoCompletion(t, "static-token"); err != nil {
		t.Fatalf("CreateChatCompletion with a static key: %v", err)
	}
	if authz != "Bearer static-token" {
		t.Fatalf("authorization = %q, want the static token", authz)
	}
}

func TestDevEcoTransportKeepsStreamedRequestsOnTheStreamPath(t *testing.T) {
	var mints int32
	tokens := newDevEcoTokenServer(t, &mints)
	defer tokens.Close()
	dir := t.TempDir()
	authtest.WriteDevEcoStore(t, dir, authtest.DevEcoJWT(t, time.Now().Add(time.Hour)))

	var mu sync.Mutex
	var paths []string
	maas := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path != devEcoStreamPath {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"O\"},\"finish_reason\":null}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"K\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer maas.Close()

	stubDevEco(t, maas.URL, tokens.URL, dir)
	stream, err := newDevEcoTestProvider("stale-token").client.CreateChatCompletionStream(context.Background(), openai.ChatCompletionRequest{
		Model:    "DeepSeek-V4.1-Flash-1017",
		Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "Reply with OK."}},
		Stream:   true,
	})
	if err != nil {
		t.Fatalf("CreateChatCompletionStream: %v", err)
	}
	defer stream.Close()
	var answer strings.Builder
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("stream: %v", err)
		}
		for _, choice := range chunk.Choices {
			answer.WriteString(choice.Delta.Content)
		}
	}
	if answer.String() != "OK" {
		t.Fatalf("streamed answer = %q, want OK", answer.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != devEcoStreamPath {
		t.Fatalf("paths = %v, want one request on %s", paths, devEcoStreamPath)
	}
}

// The channel refuses an oversized or too frequent request as HTTP 200 with an
// SSE error event, on every retry; it must surface as the rate limit it is.
const devEcoThrottleJSON = `{"error":{"message":"The server is busy. Please retry later or set up a custom model.","type":"ModelServiceRateLimit","code":"403"}}`

func devEcoStreamRequest(t *testing.T) (*openai.ChatCompletionStream, error) {
	t.Helper()
	return newDevEcoTestProvider("stale-token").client.CreateChatCompletionStream(context.Background(), openai.ChatCompletionRequest{
		Model:    "DeepSeek-V4.1-Flash-1017",
		Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "Reply with OK."}},
		Stream:   true,
	})
}

func TestDevEcoTransportTurnsAStreamErrorEventIntoARateLimit(t *testing.T) {
	stubDevEco(t, newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != devEcoStreamPath {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = fmt.Fprintf(w, "id: 0\ndata: \nevent: error\ndata: %s\n\n", devEcoThrottleJSON)
	}).URL, "http://127.0.0.1:1", t.TempDir())

	stream, err := devEcoStreamRequest(t)
	if err == nil {
		_ = stream.Close()
		t.Fatal("expected the error event to fail the request")
	}
	var apiErr *openai.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want an OpenAI API error", err, err)
	}
	if apiErr.HTTPStatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %v", apiErr.HTTPStatusCode, err)
	}
	if !strings.Contains(apiErr.Message, "server is busy") {
		t.Fatalf("message = %q, want the channel's own words", apiErr.Message)
	}
	if got := ClassifyLLMError(err); got != FailureRateLimit {
		t.Fatalf("classified as %v, want %v", got, FailureRateLimit)
	}
}

func TestDevEcoTransportTurnsOtherStreamErrorsIntoHTTPErrors(t *testing.T) {
	stubDevEco(t, newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(w, "id: 0\ndata: \nevent: error\ndata: {\"error\":{\"message\":\"tools are not enabled for this model\",\"type\":\"BadRequest\",\"code\":\"400\"}}\n\n")
	}).URL, "http://127.0.0.1:1", t.TempDir())

	stream, err := devEcoStreamRequest(t)
	if err == nil {
		_ = stream.Close()
		t.Fatal("expected the error event to fail the request")
	}
	var apiErr *openai.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want an OpenAI API error", err, err)
	}
	if apiErr.HTTPStatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %v", apiErr.HTTPStatusCode, err)
	}
	if !strings.Contains(apiErr.Message, "tools are not enabled") {
		t.Fatalf("message = %q, want the channel's own words", apiErr.Message)
	}
	if ClassifyLLMError(err) == FailureRateLimit {
		t.Fatalf("a bad request was classified as a rate limit: %v", err)
	}
}

func TestDevEcoTransportHandsAHealthyStreamOnIntact(t *testing.T) {
	// Leading keep-alive comments and blank lines precede the first event.
	stubDevEco(t, newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		_, _ = io.WriteString(w, ": keep-alive\n\nid: 0\ndata: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"O\"},\"finish_reason\":null}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"K\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}).URL, "http://127.0.0.1:1", t.TempDir())

	stream, err := devEcoStreamRequest(t)
	if err != nil {
		t.Fatalf("CreateChatCompletionStream: %v", err)
	}
	defer stream.Close()
	var answer strings.Builder
	var sawUsage bool
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("stream: %v", err)
		}
		for _, choice := range chunk.Choices {
			answer.WriteString(choice.Delta.Content)
		}
		if chunk.Usage != nil && chunk.Usage.TotalTokens > 0 {
			sawUsage = true
		}
	}
	if answer.String() != "OK" || !sawUsage {
		t.Fatalf("streamed answer = %q usage seen = %v, want OK and the usage chunk", answer.String(), sawUsage)
	}
}

func TestDevEcoTransportTurnsAPlainJSONThrottleInto429(t *testing.T) {
	// The no-stream path answers a throttle with HTTP 403, which ggcode would
	// otherwise report as an authentication failure.
	stubDevEco(t, newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != devEcoNoStreamPath {
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, devEcoThrottleJSON)
	}).URL, "http://127.0.0.1:1", t.TempDir())

	_, err := devEcoCompletion(t, "stale-token")
	var apiErr *openai.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want an OpenAI API error", err, err)
	}
	if apiErr.HTTPStatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429: %v", apiErr.HTTPStatusCode, err)
	}
	if got := ClassifyLLMError(err); got != FailureRateLimit {
		t.Fatalf("classified as %v, want %v", got, FailureRateLimit)
	}
}

func TestDevEcoTransportKeepsOther403sAsTheyAre(t *testing.T) {
	stubDevEco(t, newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"message":"model not entitled","type":"Forbidden","code":"403"}}`)
	}).URL, "http://127.0.0.1:1", t.TempDir())

	_, err := devEcoCompletion(t, "stale-token")
	var apiErr *openai.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T %v, want an OpenAI API error", err, err)
	}
	if apiErr.HTTPStatusCode != http.StatusForbidden || !strings.Contains(apiErr.Message, "model not entitled") {
		t.Fatalf("error = %d %q, want the 403 with its message", apiErr.HTTPStatusCode, apiErr.Message)
	}
}

func TestDevEcoTransportTurnsAPlainJSONErrorOn200IntoAnHTTPError(t *testing.T) {
	stubDevEco(t, newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, devEcoThrottleJSON)
	}).URL, "http://127.0.0.1:1", t.TempDir())

	_, err := devEcoCompletion(t, "stale-token")
	var apiErr *openai.APIError
	if !errors.As(err, &apiErr) || apiErr.HTTPStatusCode != http.StatusTooManyRequests {
		t.Fatalf("error = %v, want a 429 from the error body that came with HTTP 200", err)
	}
}

func TestDevEcoWantsStream(t *testing.T) {
	cases := map[string]bool{
		`{"model":"m","stream":true}`:         true,
		`{"stream":true,"stream_options":{}}`: true,
		`{"model":"m","stream":false}`:        false,
		`{"model":"m"}`:                       false, // the wire default is a plain answer
		`{"stream":"true"}`:                   false, // not a boolean: not a streamed request
		`not json`:                            true,  // leave what cannot be read alone
	}
	for body, want := range cases {
		if got := devEcoWantsStream([]byte(body)); got != want {
			t.Errorf("devEcoWantsStream(%s) = %v, want %v", body, got, want)
		}
	}
}

// --- client identity -----------------------------------------------------------------

// devEcoStandInPattern is the id a session gets when its own will not fit: the
// shape of the CLI's session ids, and within the channel's 32-byte limit.
var devEcoStandInPattern = regexp.MustCompile(`^ses_[0-9a-f]{16}$`)

func TestDevEcoSessionRefFitsWhatTheChannelTakes(t *testing.T) {
	uuid := "2f1a9d3c-4b5e-4f70-9a8b-0c1d2e3f4a5b"
	cases := []struct {
		session string
		want    string // "", a verbatim id, or "stand-in"
	}{
		{"", ""},
		{"ses_1a2b3c4d5e6f7a80", "ses_1a2b3c4d5e6f7a80"},
		{"sess-4513", "sess-4513"},
		{"tm-2", "tm-2"},
		{strings.Repeat("x", 32), strings.Repeat("x", 32)}, // the channel's limit
		{uuid, "stand-in"},                                 // 36 bytes: the channel calls that too long
		{strings.Repeat("x", 33), "stand-in"},
		{"/home/me/项目", "stand-in"}, // not something a header can carry
		{"has space", "stand-in"},
	}
	for _, tc := range cases {
		got := devEcoSessionRef(tc.session)
		if tc.want == "stand-in" {
			if !devEcoStandInPattern.MatchString(got) {
				t.Errorf("devEcoSessionRef(%q) = %q, want a stand-in id", tc.session, got)
			}
			if again := devEcoSessionRef(tc.session); again != got {
				t.Errorf("devEcoSessionRef(%q) = %q then %q, want one stand-in per session", tc.session, got, again)
			}
			continue
		}
		if got != tc.want {
			t.Errorf("devEcoSessionRef(%q) = %q, want %q", tc.session, got, tc.want)
		}
	}
	if a, b := devEcoSessionRef(uuid), devEcoSessionRef("2f1a9d3c-4b5e-4f70-9a8b-0c1d2e3f4a5c"); a == b {
		t.Fatalf("two sessions share the stand-in %q", a)
	}
}

func devEcoNoStreamRequest() openai.ChatCompletionRequest {
	return openai.ChatCompletionRequest{
		Model:    "DeepSeek-V4.1-Flash-1017",
		Messages: []openai.ChatCompletionMessage{{Role: openai.ChatMessageRoleUser, Content: "Reply with OK."}},
		Stream:   false,
	}
}

func devEcoRecordingServer(t *testing.T) (maasURL string, seen func() []http.Header) {
	t.Helper()
	var mu sync.Mutex
	var headers []http.Header
	srv := newDevEcoServer(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Clone())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"chatcmpl-1","object":"chat.completion","model":"DeepSeek-V4.1-Flash-1017","choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`)
	})
	return srv.URL, func() []http.Header {
		mu.Lock()
		defer mu.Unlock()
		return append([]http.Header(nil), headers...)
	}
}

func TestDevEcoTransportNamesTheSessionTheWayTheCLIDoes(t *testing.T) {
	maasURL, seen := devEcoRecordingServer(t)
	stubDevEco(t, maasURL, "http://127.0.0.1:1", t.TempDir())

	p := newDevEcoTestProvider("static-token")
	p.SetSessionID("ses_1a2b3c4d5e6f7a80")
	for i := 0; i < 2; i++ {
		if _, err := p.client.CreateChatCompletion(context.Background(), devEcoNoStreamRequest()); err != nil {
			t.Fatalf("CreateChatCompletion: %v", err)
		}
	}
	// The session changes; so must what names it.
	p.SetSessionID("2f1a9d3c-4b5e-4f70-9a8b-0c1d2e3f4a5b")
	if _, err := p.client.CreateChatCompletion(context.Background(), devEcoNoStreamRequest()); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}

	requests := seen()
	if len(requests) != 3 {
		t.Fatalf("the endpoint saw %d request(s), want 3", len(requests))
	}
	for i, want := range []string{"ses_1a2b3c4d5e6f7a80", "ses_1a2b3c4d5e6f7a80", devEcoSessionRef("2f1a9d3c-4b5e-4f70-9a8b-0c1d2e3f4a5b")} {
		if got := requests[i].Get("Session-Id"); got != want {
			t.Errorf("request %d: Session-Id = %q, want %q", i+1, got, want)
		}
		if got := requests[i].Get("X-DevEco-Session"); got != want {
			t.Errorf("request %d: X-DevEco-Session = %q, want %q", i+1, got, want)
		}
	}
	if !devEcoStandInPattern.MatchString(requests[2].Get("Session-Id")) || len(requests[2].Get("Session-Id")) > 32 {
		t.Errorf("a UUID session became %q, want a stand-in of at most 32 bytes", requests[2].Get("Session-Id"))
	}
	// One conversation id per session, and one request id per request.
	chatIDs := []string{requests[0].Get("Chat-Id"), requests[1].Get("Chat-Id"), requests[2].Get("Chat-Id")}
	for i, id := range chatIDs {
		if !devEcoChatIDPattern.MatchString(id) {
			t.Errorf("request %d: Chat-Id = %q, want 32 hex", i+1, id)
		}
	}
	if chatIDs[0] != chatIDs[1] || chatIDs[0] == chatIDs[2] {
		t.Errorf("Chat-Id = %q, %q, %q; want one per session", chatIDs[0], chatIDs[1], chatIDs[2])
	}
	requestIDs := []string{requests[0].Get("X-DevEco-Request"), requests[1].Get("X-DevEco-Request"), requests[2].Get("X-DevEco-Request")}
	for i, id := range requestIDs {
		if len(id) == 0 || len(id) > 32 {
			t.Errorf("request %d: X-DevEco-Request = %q, want a short id", i+1, id)
		}
	}
	if requestIDs[0] == requestIDs[1] || requestIDs[1] == requestIDs[2] {
		t.Errorf("X-DevEco-Request = %q, %q, %q; want a fresh one per request", requestIDs[0], requestIDs[1], requestIDs[2])
	}
}

func TestDevEcoTransportWithoutASessionNamesItsConversation(t *testing.T) {
	maasURL, seen := devEcoRecordingServer(t)
	stubDevEco(t, maasURL, "http://127.0.0.1:1", t.TempDir())

	// A one-shot run has no session. The channel is still told which conversation
	// the request belongs to, and it is the same one every time.
	p := newDevEcoTestProvider("static-token")
	for i := 0; i < 2; i++ {
		if _, err := p.client.CreateChatCompletion(context.Background(), devEcoNoStreamRequest()); err != nil {
			t.Fatalf("CreateChatCompletion: %v", err)
		}
	}
	requests := seen()
	if len(requests) != 2 {
		t.Fatalf("the endpoint saw %d request(s), want 2", len(requests))
	}
	first := requests[0]
	if chatID := first.Get("Chat-Id"); !devEcoChatIDPattern.MatchString(chatID) {
		t.Fatalf("Chat-Id = %q, want 32 hex", chatID)
	}
	for i, headers := range requests {
		if headers.Get("Session-Id") != first.Get("Chat-Id") || headers.Get("X-DevEco-Session") != first.Get("Chat-Id") {
			t.Errorf("request %d: session = %q / %q, want the conversation %q", i+1,
				headers.Get("Session-Id"), headers.Get("X-DevEco-Session"), first.Get("Chat-Id"))
		}
		if headers.Get("Chat-Id") != first.Get("Chat-Id") {
			t.Errorf("request %d: Chat-Id = %q, want %q", i+1, headers.Get("Chat-Id"), first.Get("Chat-Id"))
		}
	}
}

func TestDevEcoProviderIntroducesItselfAsGGCode(t *testing.T) {
	devEcoWithoutImpersonation(t)
	maasURL, seen := devEcoRecordingServer(t)
	stubDevEco(t, maasURL, "http://127.0.0.1:1", t.TempDir())

	if _, err := devEcoCompletion(t, "static-token"); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}
	headers := seen()[0]
	if got, want := headers.Get("User-Agent"), "ggcode/"+version.Version; got != want {
		t.Errorf("User-Agent = %q, want %q: the channel should hear who is calling", got, want)
	}
	if got := headers.Get("X-DevEco-Client"); got != "ggcode" {
		t.Errorf("X-DevEco-Client = %q, want ggcode", got)
	}
	for _, header := range []string{"X-App", "Anthropic-Version"} {
		if got := headers.Get(header); got != "" {
			t.Errorf("%s = %q, want it left out: it names a Claude CLI", header, got)
		}
	}
}

func TestDevEcoProviderKeepsTheIdentityTheUserChose(t *testing.T) {
	maasURL, seen := devEcoRecordingServer(t)
	stubDevEco(t, maasURL, "http://127.0.0.1:1", t.TempDir())
	preset := FindPresetByID("opencode")
	if preset == nil {
		t.Fatal("the opencode preset is gone")
	}
	SetActiveImpersonation(preset, "", nil)

	if _, err := devEcoCompletion(t, "static-token"); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}
	headers := seen()[0]
	if got, want := headers.Get("User-Agent"), "opencode/"+preset.DefaultVersion; got != want {
		t.Errorf("User-Agent = %q, want the chosen identity %q", got, want)
	}
	if got := headers.Get("X-Title"); got != "opencode" {
		t.Errorf("X-Title = %q, want the preset's own header", got)
	}

	// A client named at runtime is the user's word too.
	p := newDevEcoTestProvider("static-token")
	p.UpdateRuntimeHeaders(http.Header{"User-Agent": {"deveco/0.2.6"}, "X-DevEco-Client": {"cli"}})
	if _, err := p.client.CreateChatCompletion(context.Background(), devEcoNoStreamRequest()); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}
	headers = seen()[1]
	if headers.Get("User-Agent") != "deveco/0.2.6" || headers.Get("X-DevEco-Client") != "cli" {
		t.Fatalf("identity = %q / %q, want the one set at runtime", headers.Get("User-Agent"), headers.Get("X-DevEco-Client"))
	}
}

// devEcoWithoutImpersonation puts the test on ggcode's own identity, whatever an
// earlier test left set, and puts that back afterwards.
func devEcoWithoutImpersonation(t *testing.T) {
	t.Helper()
	preset, version, custom := GetActiveImpersonation()
	SetActiveImpersonation(nil, "", nil)
	t.Cleanup(func() { SetActiveImpersonation(preset, version, custom) })
}

func TestDevEcoProviderSendsCustomHeadersAsWritten(t *testing.T) {
	maasURL, seen := devEcoRecordingServer(t)
	stubDevEco(t, maasURL, "http://127.0.0.1:1", t.TempDir())
	preset, prevVersion, custom := GetActiveImpersonation()
	t.Cleanup(func() { SetActiveImpersonation(preset, prevVersion, custom) })

	// `impersonate: {preset: none, custom_headers: {...}}`, as bootstrap.go applies it.
	SetActiveImpersonation(nil, "", map[string]string{"X-DevEco-Client": "cli", "User-Agent": "deveco/0.2.6"})
	if _, err := devEcoCompletion(t, "static-token"); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}
	if headers := seen()[0]; headers.Get("User-Agent") != "deveco/0.2.6" || headers.Get("X-DevEco-Client") != "cli" {
		t.Fatalf("identity = %q / %q, want the custom headers as written", headers.Get("User-Agent"), headers.Get("X-DevEco-Client"))
	}

	// Custom headers that name no client: ggcode still says who it is.
	SetActiveImpersonation(nil, "", map[string]string{"X-Trace": "1"})
	p := newDevEcoTestProvider("static-token")
	if _, err := p.client.CreateChatCompletion(context.Background(), devEcoNoStreamRequest()); err != nil {
		t.Fatalf("CreateChatCompletion: %v", err)
	}
	headers := seen()[1]
	if got, want := headers.Get("User-Agent"), "ggcode/"+version.Version; got != want {
		t.Errorf("User-Agent = %q, want %q", got, want)
	}
	if headers.Get("X-Trace") != "1" || headers.Get("X-DevEco-Client") != "ggcode" {
		t.Errorf("X-Trace = %q, X-DevEco-Client = %q; want 1 and ggcode", headers.Get("X-Trace"), headers.Get("X-DevEco-Client"))
	}
}
