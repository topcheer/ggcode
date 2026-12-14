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
