package provider

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const devEcoMaaSPath = "/sse/codeGenie/maas/v2"

const (
	// The channel has one path for streamed answers and another for plain JSON ones.
	devEcoStreamPath   = devEcoMaaSPath + "/chat/completions"
	devEcoNoStreamPath = devEcoMaaSPath + "/no-stream/chat/completions"
)

// devEcoMaaSHost is the host of DevEco Code's built-in model channel; tests
// point it at a local server.
var devEcoMaaSHost = "cn.devecostudio.huawei.com"

// devEcoTokenSource is where the channel's access tokens come from; tests swap it.
var devEcoTokenSource = auth.DefaultDevEcoTokenSource

// isDevEcoEndpoint reports whether baseURL is DevEco Code's built-in model channel.
func isDevEcoEndpoint(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Host, devEcoMaaSHost) {
		return false
	}
	return strings.Trim(parsed.EscapedPath(), "/") == strings.Trim(devEcoMaaSPath, "/")
}

// newDevEcoChatID returns the conversation id the channel insists on: without
// a Chat-Id header it answers 400 before the model is reached.
func newDevEcoChatID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		debug.Log("provider", "deveco: chat id randomness unavailable: %v", err)
		return fmt.Sprintf("%032x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// devecoHeaderRoundTripper sends what the channel requires on every request: the
// current access token, a conversation id, and the response language. A token
// the channel refuses is replaced and the request is sent once more.
type devecoHeaderRoundTripper struct {
	base   http.RoundTripper
	tokens *auth.DevEcoTokenSource
	apiKey string
	chatID string
}

func newDevEcoRoundTripper(base http.RoundTripper, apiKey string) *devecoHeaderRoundTripper {
	return &devecoHeaderRoundTripper{
		base:   base,
		tokens: devEcoTokenSource(),
		apiKey: strings.TrimSpace(apiKey),
		chatID: newDevEcoChatID(),
	}
}

func (rt *devecoHeaderRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// The request goes out twice at most, so its body is kept.
	var body []byte
	if req.Body != nil {
		raw, err := util.ReadAll(req.Body, util.ReadLimitAPI)
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("deveco: reading request body: %w", err)
		}
		body = raw
	}
	resp, err := rt.send(req, body)
	if err != nil || resp.StatusCode != http.StatusUnauthorized || rt.tokens == nil {
		return resp, err
	}
	_ = resp.Body.Close()
	debug.Log("provider", "deveco: access token refused, minting a new one")
	rt.tokens.Invalidate()
	return rt.send(req, body)
}

// devEcoWantsStream reports whether a chat completion body asks for a streamed
// answer. A body that cannot be read is left on the path it asked for.
func devEcoWantsStream(body []byte) bool {
	var envelope struct {
		Stream any `json:"stream"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return true
	}
	stream, isBool := envelope.Stream.(bool)
	return isBool && stream
}

func (rt *devecoHeaderRoundTripper) send(req *http.Request, body []byte) (*http.Response, error) {
	token, err := rt.bearer(req.Context())
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	if req.Body != nil {
		clone.Body = io.NopCloser(bytes.NewReader(body))
		clone.ContentLength = int64(len(body))
		if req.URL.Path == devEcoStreamPath && !devEcoWantsStream(body) {
			// The streaming path answers stream:false with an SSE error event; the
			// CLI sends plain-JSON requests to the no-stream path instead.
			target := *req.URL
			target.Path = devEcoNoStreamPath
			target.RawPath = ""
			clone.URL = &target
		}
	}
	clone.Header.Set("Authorization", "Bearer "+token)
	clone.Header.Set("Chat-Id", rt.chatID)
	clone.Header.Set("lang", "en")
	base := rt.base
	if base == nil {
		base = util.WrapTransport(nil)
	}
	return base.RoundTrip(clone)
}

// bearer is the CLI login's token while it works; a static api_key on the
// endpoint is the way out when it does not.
func (rt *devecoHeaderRoundTripper) bearer(ctx context.Context) (string, error) {
	if rt.tokens != nil {
		token, err := rt.tokens.Token(ctx)
		if err == nil {
			return token, nil
		}
		if rt.apiKey == "" {
			return "", err
		}
		debug.Log("provider", "deveco: login unavailable, using the static api key: %v", err)
	}
	if rt.apiKey != "" {
		return rt.apiKey, nil
	}
	return "", errors.New("deveco: not logged in; run `deveco auth login` (the DevEco Code CLI)")
}
