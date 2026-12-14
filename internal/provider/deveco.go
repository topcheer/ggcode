package provider

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/auth"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/ggcode/internal/version"
)

const devEcoMaaSPath = "/sse/codeGenie/maas/v2"

const (
	// The channel has one path for streamed answers and another for plain JSON ones.
	devEcoStreamPath   = devEcoMaaSPath + "/chat/completions"
	devEcoNoStreamPath = devEcoMaaSPath + "/no-stream/chat/completions"

	// devEcoThrottleType is how the channel names a refused request: too large, or
	// too soon after the previous one. It is the channel's rate limit.
	devEcoThrottleType = "ModelServiceRateLimit"
	// devEcoErrorPeek bounds how much of an answer is read looking for a failure.
	devEcoErrorPeek = 32 << 10

	// devEcoSessionMax is the longest session id the channel takes; a longer one
	// is refused as "Session-Id is too long" before the model is reached.
	devEcoSessionMax = 32
	// devEcoClientID names ggcode to the channel, in the CLI's own header.
	devEcoClientID = "ggcode"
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

// newDevEcoRequestID is a fresh id for one request, as the CLI's message id.
func newDevEcoRequestID() string {
	return newDevEcoChatID()
}

// devEcoSessionRef is what names a ggcode session to the channel: the session's
// own id when it fits a header and the channel's limit, and otherwise a stand-in
// that is fixed for that session. No session, no name.
func devEcoSessionRef(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	if len(sessionID) <= devEcoSessionMax && isHeaderSafe(sessionID) {
		return sessionID
	}
	return devEcoStandIn(sessionID)
}

func isHeaderSafe(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// devEcoStandIn has the shape of the CLI's session ids.
func devEcoStandIn(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return "ses_" + hex.EncodeToString(sum[:8])
}

// devEcoConversation is what names a request to the channel: ggcode's session
// when it has one, and otherwise the provider's own conversation, which is then
// its session too. A request the channel could not place was the only kind it
// refused while it was busy.
func (rt *devecoHeaderRoundTripper) devEcoConversation(sessionID string) (chatID, sessionRef string) {
	if ref := devEcoSessionRef(sessionID); ref != "" {
		sum := sha256.Sum256([]byte("ggcode/deveco/" + ref))
		return hex.EncodeToString(sum[:16]), ref
	}
	return rt.chatID, rt.chatID
}

// devEcoIdentityHeaders is the identity DevEco's channel gets unless the user
// chose one: ggcode under its own name. The stock headers of the OpenAI protocol
// name a Claude CLI, which is not who is calling. A user agent or client the
// user picked stays as it is.
func devEcoIdentityHeaders(h http.Header) http.Header {
	out := h.Clone()
	if out == nil {
		out = make(http.Header)
	}
	stock := DefaultHeadersForProtocol("openai")
	if ua := out.Get("User-Agent"); ua == "" || ua == stock.Get("User-Agent") {
		out.Set("User-Agent", devEcoClientID+"/"+version.Version)
		for _, header := range []string{"X-App", "Anthropic-Version"} {
			if out.Get(header) == stock.Get(header) {
				out.Del(header)
			}
		}
	}
	if out.Get("X-DevEco-Client") == "" {
		out.Set("X-DevEco-Client", devEcoClientID)
	}
	return out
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
	resp, err := rt.attempt(req, body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusUnauthorized || rt.tokens == nil {
		return resp, nil
	}
	_ = resp.Body.Close()
	debug.Log("provider", "deveco: access token refused, minting a new one")
	rt.tokens.Invalidate()
	return rt.attempt(req, body)
}

// attempt sends the request once and puts the channel's failures into HTTP shape.
func (rt *devecoHeaderRoundTripper) attempt(req *http.Request, body []byte) (*http.Response, error) {
	resp, err := rt.send(req, body)
	if err != nil {
		return resp, err
	}
	if req.Body == nil || resp.Body == nil {
		return resp, nil
	}
	if devEcoWantsStream(body) {
		return devEcoNormalizeStream(resp), nil
	}
	return devEcoNormalizeJSONError(resp), nil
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

// devEcoError is the channel's own error object.
type devEcoError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code,omitempty"`
}

// devEcoNormalizeStream reads the stream's first event. An error event is turned
// into an HTTP error; any other stream is handed on untouched, read bytes first.
func devEcoNormalizeStream(resp *http.Response) *http.Response {
	if resp.StatusCode != http.StatusOK || !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "event-stream") {
		return resp
	}
	reader := bufio.NewReader(resp.Body)
	var consumed []byte
	isError := false
	for len(consumed) < devEcoErrorPeek {
		line, err := reader.ReadBytes('\n')
		consumed = append(consumed, line...)
		if err != nil {
			return devEcoReplay(resp, consumed, reader, err)
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			break
		}
		if event, ok := bytes.CutPrefix(trimmed, []byte("event:")); ok && strings.EqualFold(strings.TrimSpace(string(event)), "error") {
			isError = true
		}
	}
	if !isError {
		return devEcoReplay(resp, consumed, reader, nil)
	}
	rest, _ := io.ReadAll(io.LimitReader(reader, devEcoErrorPeek))
	_ = resp.Body.Close()
	channelErr, ok := parseDevEcoSSEError(append(consumed, rest...))
	if !ok {
		channelErr = devEcoError{Message: "the channel ended the stream with an error event", Type: "server_error"}
	}
	debug.Log("provider", "deveco: stream error event type=%s code=%v", channelErr.Type, channelErr.Code)
	return devEcoErrorResponse(channelErr)
}

// devEcoNormalizeJSONError turns a plain-JSON throttle into a 429. Every other
// answer is handed on as it came, read bytes first.
func devEcoNormalizeJSONError(resp *http.Response) *http.Response {
	switch resp.StatusCode {
	case http.StatusOK, http.StatusForbidden, http.StatusTooManyRequests:
	default:
		return resp
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, devEcoErrorPeek))
	_ = resp.Body.Close()
	var envelope struct {
		Error devEcoError `json:"error"`
	}
	if err == nil && len(raw) < devEcoErrorPeek && json.Unmarshal(raw, &envelope) == nil && envelope.Error.Message != "" {
		// An error object with HTTP 200 has no status of its own: it is rewritten
		// whatever its type. With a real status, only the throttle is: its 403
		// would pass for an authentication failure.
		if resp.StatusCode == http.StatusOK || strings.EqualFold(strings.TrimSpace(envelope.Error.Type), devEcoThrottleType) {
			debug.Log("provider", "deveco: plain-JSON error on HTTP %d type=%s", resp.StatusCode, envelope.Error.Type)
			return devEcoErrorResponse(envelope.Error)
		}
	}
	return devEcoReplay(resp, raw, bytes.NewReader(nil), err)
}

// devEcoReplay gives a response back with what was already read in front.
func devEcoReplay(resp *http.Response, consumed []byte, rest io.Reader, readErr error) *http.Response {
	resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(consumed), devEcoTail{rest: rest, err: readErr}))
	if readErr != nil || resp.ContentLength != int64(len(consumed)) {
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	}
	return resp
}

// devEcoTail hands out the rest of a body and then the error that stopped the
// peek, if it was one.
type devEcoTail struct {
	rest io.Reader
	err  error
}

func (t devEcoTail) Read(p []byte) (int, error) {
	if t.err != nil && !errors.Is(t.err, io.EOF) {
		return 0, t.err
	}
	return t.rest.Read(p)
}

func parseDevEcoSSEError(raw []byte) (devEcoError, bool) {
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if !strings.HasPrefix(data, "{") {
			continue
		}
		var envelope struct {
			Error devEcoError `json:"error"`
		}
		if json.Unmarshal([]byte(data), &envelope) == nil && (envelope.Error.Message != "" || envelope.Error.Type != "") {
			return envelope.Error, true
		}
	}
	return devEcoError{}, false
}

// devEcoErrorResponse puts a channel failure into HTTP shape. A throttle is a
// 429, which ggcode retries as a rate limit; anything else keeps its own code,
// or is a 502 when it names none.
func devEcoErrorResponse(channelErr devEcoError) *http.Response {
	status := http.StatusBadGateway
	kind := strings.TrimSpace(channelErr.Type)
	code := ""
	if channelErr.Code != nil {
		code = strings.TrimSpace(fmt.Sprint(channelErr.Code))
	}
	if kind == "" {
		kind = "server_error"
	}
	if strings.EqualFold(kind, devEcoThrottleType) {
		status, kind, code = http.StatusTooManyRequests, "rate_limit_error", "rate_limit_exceeded"
	} else if n, err := strconv.Atoi(code); err == nil && n >= 400 && n <= 599 {
		status = n
	}
	payload, _ := json.Marshal(struct {
		Error devEcoError `json:"error"`
	}{devEcoError{Message: channelErr.Message, Type: kind, Code: code}})
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		StatusCode:    status,
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(payload)),
		ContentLength: int64(len(payload)),
	}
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
	// What the CLI sends for its provider: the conversation, and the session and
	// request it belongs to.
	chatID, sessionRef := rt.devEcoConversation(req.Header.Get("GGCode-SessionID"))
	clone.Header.Set("Chat-Id", chatID)
	clone.Header.Set("Session-Id", sessionRef)
	clone.Header.Set("X-DevEco-Session", sessionRef)
	clone.Header.Set("X-DevEco-Request", newDevEcoRequestID())
	if clone.Header.Get("X-DevEco-Client") == "" {
		clone.Header.Set("X-DevEco-Client", devEcoClientID)
	}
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
