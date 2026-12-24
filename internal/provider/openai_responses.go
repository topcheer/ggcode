package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/topcheer/ggcode/internal/safego"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
)

type OpenAIResponsesProvider struct {
	apiKey     string
	model      string
	baseURL    string
	maxTokens  int
	httpClient *http.Client

	policy callPolicy

	// reasoningEffort is written by SetReasoningEffort on the caller's goroutine
	// while requests are built on another (D9-2): it is a cell, so every reader
	// takes a snapshot instead of touching a shared string.
	reasoningEffort   effortCell
	textVerbosity     string
	serviceTier       string
	promptCacheKey    string
	toolChoice        string
	maxTokensOverride int

	// reasoningEffortRejected is set once the server has rejected the reasoning
	// parameter for this model, so later requests skip it instead of paying a
	// failed request each time (the default effort is no longer empty).
	reasoningEffortRejected atomic.Bool

	background bool
	pollDelay  time.Duration

	serverTools []ServerToolConfig
}

func NewOpenAIResponsesProvider(apiKey, model string, maxTokens int, baseURL string) *OpenAIResponsesProvider {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if !strings.HasSuffix(baseURL, "/responses") {
		baseURL += "/responses"
	}
	return &OpenAIResponsesProvider{
		apiKey:     apiKey,
		model:      model,
		baseURL:    baseURL,
		maxTokens:  maxTokens,
		httpClient: newResponsesHTTPClient(),
		pollDelay:  time.Second,
	}
}

// newResponsesHTTPClient gives the Responses stream the same transport the
// OpenAI chat stream uses: proxy configuration (SmartProxyFunc), dial / TLS /
// response-header timeouts and the stream idle-read timeout. A bare
// http.Client used to bypass all of them (no proxy, a stalled SSE body hung
// until the context deadline).
func newResponsesHTTPClient() *http.Client {
	return &http.Client{Timeout: 0, Transport: newProviderHTTPTransport()}
}

func (p *OpenAIResponsesProvider) Name() string { return "openai-responses" }

func (p *OpenAIResponsesProvider) SetReasoningEffort(effort string) {
	p.reasoningEffort.Store(normalizeResponsesEffort(effort))
	// A new effort value gets a fresh chance: the model behind the endpoint may
	// have changed since the last rejection.
	p.reasoningEffortRejected.Store(false)
}

func (p *OpenAIResponsesProvider) ReasoningEffort() string { return p.reasoningEffort.Load() }

func (p *OpenAIResponsesProvider) SetTextVerbosity(v string) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "":
		p.textVerbosity = ""
	case "low", "medium", "high":
		p.textVerbosity = strings.ToLower(strings.TrimSpace(v))
	}
}

func (p *OpenAIResponsesProvider) TextVerbosity() string { return p.textVerbosity }

func (p *OpenAIResponsesProvider) SetServiceTier(tier string) {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "":
		p.serviceTier = ""
	case "auto", "default", "flex", "priority", "fast", "scale":
		p.serviceTier = strings.ToLower(strings.TrimSpace(tier))
	}
}

func (p *OpenAIResponsesProvider) ServiceTier() string { return p.serviceTier }

func (p *OpenAIResponsesProvider) SetToolChoice(choice string) {
	p.toolChoice = strings.TrimSpace(choice)
}

func (p *OpenAIResponsesProvider) ToolChoice() string { return p.toolChoice }

func (p *OpenAIResponsesProvider) SetMaxTokens(n int) { p.maxTokensOverride = n }

func (p *OpenAIResponsesProvider) SetBackgroundMode(on bool) { p.background = on }

func (p *OpenAIResponsesProvider) CountTokens(ctx context.Context, messages []Message) (int, error) {
	return estimateTokensForMessages(messages), nil
}

func normalizeResponsesEffort(effort string) string {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "":
		return ""
	case "turbo", "xhigh", "max":
		return "high"
	case "minimal":
		return "low"
	default:
		return strings.ToLower(strings.TrimSpace(effort))
	}
}

type responsesInputItem struct {
	Type             string          `json:"type,omitempty"`
	Role             string          `json:"role,omitempty"`
	Content          json.RawMessage `json:"content,omitempty"`
	CallID           string          `json:"call_id,omitempty"`
	Name             string          `json:"name,omitempty"`
	Args             string          `json:"arguments,omitempty"`
	Output           string          `json:"output,omitempty"`
	ID               string          `json:"id,omitempty"`
	Summary          json.RawMessage `json:"summary,omitempty"`
	EncryptedContent string          `json:"encrypted_content,omitempty"`
	RawReplay        json.RawMessage `json:"-"`
}

func (i responsesInputItem) MarshalJSON() ([]byte, error) {
	if len(i.RawReplay) > 0 {
		return i.RawReplay, nil
	}
	type plain responsesInputItem
	return json.Marshal(plain(i))
}

type responsesTool struct {
	Type           string          `json:"type"`
	Name           string          `json:"name,omitempty"`
	Description    string          `json:"description,omitempty"`
	Parameters     json.RawMessage `json:"parameters,omitempty"`
	Strict         bool            `json:"strict,omitempty"`
	Container      json.RawMessage `json:"container,omitempty"`
	VectorStoreIDs []string        `json:"vector_store_ids,omitempty"`
	MaxNumResults  int             `json:"max_num_results,omitempty"`
}

type responsesRequest struct {
	Model           string               `json:"model"`
	Input           []responsesInputItem `json:"input"`
	Tools           []responsesTool      `json:"tools,omitempty"`
	ToolChoice      json.RawMessage      `json:"tool_choice,omitempty"`
	MaxOutputTokens int                  `json:"max_output_tokens,omitempty"`
	Stream          bool                 `json:"stream,omitempty"`
	Reasoning       *responsesReasoning  `json:"reasoning,omitempty"`
	Text            *responsesTextConfig `json:"text,omitempty"`
	ServiceTier     string               `json:"service_tier,omitempty"`
	PromptCacheKey  string               `json:"prompt_cache_key,omitempty"`
	Store           *bool                `json:"store,omitempty"`
	Background      *bool                `json:"background,omitempty"`
	Include         []string             `json:"include,omitempty"`
}

type responsesReasoning struct {
	Effort string `json:"effort,omitempty"`
}

type responsesTextConfig struct {
	Verbosity string `json:"verbosity,omitempty"`
}

func responsesTextPart(text string) map[string]any {
	return map[string]any{"type": "input_text", "text": text}
}

func responsesImagePart(mime, base64 string) map[string]any {
	return map[string]any{"type": "input_image", "image_url": "data:" + mime + ";base64," + base64}
}

func buildResponsesInput(messages []Message) []responsesInputItem {
	var items []responsesInputItem

	applyPatchCalls := make(map[string]bool)
	for _, msg := range messages {
		var textParts []map[string]any
		isToolRole := msg.Role == "tool"

		flushText := func() {
			if len(textParts) == 0 {
				return
			}
			switch msg.Role {
			case "system":
				var plain []string
				for _, part := range textParts {
					if t, ok := part["text"].(string); ok {
						plain = append(plain, t)
					}
				}
				items = append(items, responsesInputItem{Role: "system", Content: mustJSON(strings.Join(plain, "\n"))})
			case "assistant":
				outParts := make([]map[string]any, 0, len(textParts))
				for _, part := range textParts {
					outParts = append(outParts, map[string]any{"type": "output_text", "text": part["text"]})
				}
				items = append(items, responsesInputItem{Role: "assistant", Content: mustJSON(outParts)})
			default:
				if msg.Role == "user" && len(textParts) == 1 {
					if t, ok := textParts[0]["text"].(string); ok {
						items = append(items, responsesInputItem{Role: "user", Content: mustJSON(t)})
						textParts = nil
						return
					}
				}
				items = append(items, responsesInputItem{Role: "user", Content: mustJSON(textParts)})
			}
			textParts = nil
		}
		for _, b := range msg.Content {
			switch b.Type {
			case "tool_result":
				out := b.Output
				if out == "" && len(b.Images) == 0 {
					out = "(empty output)"
				}
				if applyPatchCalls[b.ToolID] {

					items = append(items, responsesInputItem{
						Type:      "apply_patch_call_output",
						CallID:    b.ToolID,
						RawReplay: responsesApplyPatchOutputReplay(b.ToolID, out, b.IsError),
					})
					continue
				}
				items = append(items, responsesInputItem{Type: "function_call_output", CallID: b.ToolID, Output: out})
			case "tool_use":
				flushText()
				if b.ToolName == applyPatchInternalToolName {

					items = append(items, responsesInputItem{
						Type:      "apply_patch_call",
						CallID:    b.ToolID,
						RawReplay: responsesApplyPatchCallReplay(b.ToolID, b.Input),
					})
					applyPatchCalls[b.ToolID] = true
					continue
				}
				args := string(b.Input)
				if args == "" || args == "null" {
					args = "{}"
				}
				items = append(items, responsesInputItem{Type: "function_call", CallID: b.ToolID, Name: b.ToolName, Args: args})
			case "server_tool":

				if it, ok := decodeResponsesServerToolItem(b.Raw); ok {
					flushText()
					items = append(items, it)
				}
			case "text":
				if isToolRole {

					continue
				}
				if b.Text == "" {

					continue
				}
				textParts = append(textParts, responsesTextPart(b.Text))
			case "thinking":

				if it, ok := decodeResponsesReasoningItem(b.ThinkingSignature); ok {
					flushText()
					items = append(items, it)
				}
			case "image":
				if isToolRole {
					continue
				}
				textParts = append(textParts, responsesImagePart(b.ImageMIME, b.ImageData))
			}
		}
		flushText()
	}
	return items
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("null")
	}
	return b
}

const responsesIncludeEncryptedReasoning = "reasoning.encrypted_content"

func decodeResponsesReasoningItem(raw string) (responsesInputItem, bool) {
	if raw == "" {
		return responsesInputItem{}, false
	}
	var probe struct {
		Type string `json:"type"`
	}
	if json.Unmarshal([]byte(raw), &probe) != nil || probe.Type != "reasoning" {
		return responsesInputItem{}, false
	}
	var item responsesInputItem
	if json.Unmarshal([]byte(raw), &item) != nil || item.EncryptedContent == "" {
		return responsesInputItem{}, false
	}
	return item, true
}

func (p *OpenAIResponsesProvider) buildRequest(messages []Message, tools []ToolDefinition, stream bool) (*responsesRequest, error) {
	req := &responsesRequest{
		Model:   p.model,
		Input:   buildResponsesInput(messages),
		Stream:  stream,
		Store:   boolPtr(false),
		Include: []string{responsesIncludeEncryptedReasoning},
	}
	if p.background {
		req.Background = boolPtr(true)
	}
	budget := p.maxTokensOverride
	if budget <= 0 {
		budget = p.maxTokens
	}
	if budget > 0 {
		req.MaxOutputTokens = budget
	}
	if effort := p.reasoningEffort.Load(); effort != "" && !p.reasoningEffortRejected.Load() {
		req.Reasoning = &responsesReasoning{Effort: effort}
	}
	if p.textVerbosity != "" {
		req.Text = &responsesTextConfig{Verbosity: p.textVerbosity}
	}

	req.ServiceTier = p.serviceTier

	req.PromptCacheKey = p.promptCacheKey
	for _, t := range tools {
		params := t.Parameters
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		req.Tools = append(req.Tools, responsesTool{Type: "function", Name: t.Name, Description: t.Description, Parameters: params})
	}

	for _, st := range p.serverTools {
		if rt, ok := responsesHostedTool(st); ok {
			req.Tools = append(req.Tools, rt)
		}
	}

	if builtins := responsesBuiltinTools(p.serverTools); len(builtins) > 0 {
		req.Tools = append(req.Tools, builtins...)
		for _, bt := range builtins {
			if bt.Type == "file_search" {
				req.Include = append(req.Include, responsesIncludeFileSearchResults)
			}
		}
	}
	switch strings.ToLower(p.toolChoice) {
	case "required":
		req.ToolChoice = json.RawMessage(`"required"`)
	case "none":
		req.ToolChoice = json.RawMessage(`"none"`)
	case "", "auto":

	default:

		req.ToolChoice = json.RawMessage(p.toolChoice)
	}
	return req, nil
}

func boolPtr(b bool) *bool { return &b }

const (
	responsesStatusQueued     = "queued"
	responsesStatusInProgress = "in_progress"
	responsesStatusCompleted  = "completed"
	responsesStatusFailed     = "failed"
	responsesStatusIncomplete = "incomplete"
	responsesStatusCancelled  = "cancelled"

	responsesPollMaxErrors = 5
	responsesPollMaxDelay  = 10 * time.Second
)

func isBackgroundPending(status string) bool {
	return status == responsesStatusQueued || status == responsesStatusInProgress
}

func backgroundTerminalError(p *responsesPayload) error {
	msg := "background response " + p.Status
	if p.Error != nil && p.Error.Message != "" {
		msg += ": " + p.Error.Message
	}
	return fmt.Errorf("responses: %s", msg)
}

func (p *OpenAIResponsesProvider) pollBackground(ctx context.Context, payload *responsesPayload, onPoll func(*responsesPayload)) (*responsesPayload, error) {
	if payload.ID == "" {
		return nil, fmt.Errorf("responses: background request returned no id")
	}
	delay := p.pollDelay
	if delay <= 0 {
		delay = time.Second
	}
	var errStreak int
	for isBackgroundPending(payload.Status) {
		select {
		case <-ctx.Done():
			p.cancelResponse(payload.ID)
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		next, err := p.get(ctx, payload.ID)
		if err != nil {
			if ctx.Err() != nil {

				p.cancelResponse(payload.ID)
				return nil, ctx.Err()
			}
			errStreak++
			debug.Log("provider", "responses background poll error (%d/%d): %v", errStreak, responsesPollMaxErrors, err)
			if errStreak >= responsesPollMaxErrors {
				return nil, fmt.Errorf("responses background polling failed after %d attempts: %w", errStreak, err)
			}
			continue
		}
		errStreak = 0
		delay *= 2
		if delay > responsesPollMaxDelay {
			delay = responsesPollMaxDelay
		}
		payload = next
		if onPoll != nil {
			onPoll(payload)
		}
	}
	return payload, nil
}

func (p *OpenAIResponsesProvider) get(ctx context.Context, id string) (*responsesPayload, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/"+id, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("responses API error %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return decodeResponsesPayload(resp.Body)
}

func (p *OpenAIResponsesProvider) cancelResponse(id string) {
	cancelCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(cancelCtx, http.MethodPost, p.baseURL+"/"+id+"/cancel", nil)
	if err != nil {
		return
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		debug.Log("provider", "responses background cancel %s failed: %v", id, err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		debug.Log("provider", "responses background cancel %s returned %d", id, resp.StatusCode)
	}
}

func responsesOutputText(payload *responsesPayload) string {
	var b strings.Builder
	for _, rawItem := range payload.Output {
		var item struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(rawItem, &item) != nil || item.Type != "message" {
			continue
		}
		for _, c := range item.Content {
			if c.Type == "output_text" {
				b.WriteString(c.Text)
			}
		}
	}
	return b.String()
}

func (p *OpenAIResponsesProvider) chatStreamBackground(ctx context.Context, req *responsesRequest) (<-chan StreamEvent, error) {
	req.Stream = false
	resp, err := p.post(ctx, req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	payload, err := decodeResponsesPayload(resp.Body)
	if err != nil {
		return nil, err
	}

	ch := make(chan StreamEvent, 64)
	safego.Go("provider.openaiResponses.pollLoop", func() {
		defer close(ch)
		var emitted int

		send := func(ev StreamEvent) bool {
			select {
			case ch <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		onPoll := func(cur *responsesPayload) {
			full := responsesOutputText(cur)
			if len(full) > emitted {
				if send(StreamEvent{Type: StreamEventText, Text: full[emitted:]}) {
					emitted = len(full)
				}
			}
		}
		final, err := p.pollBackground(ctx, payload, onPoll)
		if err != nil {
			send(StreamEvent{Type: StreamEventError, Error: err})
			return
		}
		if final.Status == responsesStatusFailed || final.Status == responsesStatusCancelled {
			send(StreamEvent{Type: StreamEventError, Error: backgroundTerminalError(final)})
			return
		}
		for _, rawItem := range final.Output {
			var item struct {
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal(rawItem, &item) != nil {
				continue
			}
			switch item.Type {
			case "reasoning":

				if !send(StreamEvent{Type: StreamEventReasoning, ThinkingSignature: string(rawItem)}) {
					return
				}
			case "web_search_call":

				if !send(StreamEvent{Type: StreamEventServerTool, Block: responsesServerToolBlock(rawItem)}) {
					return
				}
			case "function_call":
				args := item.Arguments
				if args == "" {
					args = "{}"
				}
				if !json.Valid([]byte(args)) {
					if repaired, ok := RepairJSON([]byte(args)); ok {
						args = string(repaired)
					}
				}
				if !send(StreamEvent{Type: StreamEventToolCallDone, Tool: ToolCallDelta{
					ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(args),
				}}) {
					return
				}
			}
		}
		usage := &TokenUsage{
			InputTokens:  final.Usage.InputTokens,
			OutputTokens: final.Usage.OutputTokens,

			CacheRead: final.Usage.InputTokensDetails.CachedTokens,
		}
		send(StreamEvent{Type: StreamEventDone, Usage: usage, Truncated: final.Status == responsesStatusIncomplete})
	})
	return ch, nil
}

func (p *OpenAIResponsesProvider) post(ctx context.Context, req *responsesRequest) (*http.Response, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("responses: encoding request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	httpReq.Header.Set("Accept", "application/json")
	resp, err := p.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()

		if req.Text != nil && responsesRejectsVerbosity(snippet) {
			req.Text = nil
			return p.post(ctx, req)
		}

		if req.Reasoning != nil && responsesRejectsReasoning(snippet) {
			// This model does not take the reasoning parameter: drop it for this
			// request and remember, so the next one does not fail first.
			req.Reasoning = nil
			p.reasoningEffortRejected.Store(true)
			return p.post(ctx, req)
		}

		if req.ServiceTier != "" && responsesRejectsServiceTier(snippet) {
			req.ServiceTier = ""
			return p.post(ctx, req)
		}
		return nil, fmt.Errorf("responses API error %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return resp, nil
}

func responsesRejectsVerbosity(snippet []byte) bool {
	s := strings.ToLower(string(snippet))
	if !strings.Contains(s, "verbosity") {
		return false
	}
	for _, marker := range []string{"unknown", "unsupported", "unrecognized", "unexpected"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func responsesRejectsServiceTier(snippet []byte) bool {
	s := strings.ToLower(string(snippet))
	if !strings.Contains(s, "service_tier") && !strings.Contains(s, "service tier") {
		return false
	}
	for _, marker := range []string{"unknown", "unsupported", "unrecognized", "unexpected", "invalid"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// responsesRejectsReasoning reports a server error that names the reasoning
// parameter as unsupported or invalid (e.g. a non-reasoning model behind an
// OpenAI-compatible endpoint). Mirrors the chat-completions classifier
// retryWithoutReasoningEffort.
func responsesRejectsReasoning(snippet []byte) bool {
	s := strings.ToLower(string(snippet))
	if !strings.Contains(s, "reasoning") && !strings.Contains(s, "effort") {
		return false
	}
	for _, marker := range []string{"unknown", "unsupported", "unrecognized", "unexpected", "invalid", "not supported", "does not support"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func (p *OpenAIResponsesProvider) Chat(ctx context.Context, messages []Message, tools []ToolDefinition) (*ChatResponse, error) {

	ctx, cancel := p.policy.withTimeout(ctx)
	defer cancel()
	req, err := p.buildRequest(messages, tools, false)
	if err != nil {
		return nil, err
	}
	var resp *http.Response

	if err := retryWithBackoffCtx(ctx, func() error {
		var callErr error
		resp, callErr = p.post(ctx, req)
		return callErr
	}, p.policy.attempts(), p.policy.timeoutRetryInPlace()); err != nil {
		return nil, err
	}
	if p.background {
		defer resp.Body.Close()
		payload, err := decodeResponsesPayload(resp.Body)
		if err != nil {
			return nil, err
		}
		return p.chatBackground(ctx, payload)
	}
	defer resp.Body.Close()
	payload, err := decodeResponsesPayload(resp.Body)
	if err != nil {
		return nil, err
	}
	return chatResponseFromPayload(payload), nil
}

type responsesPayload struct {
	ID     string             `json:"id"`
	Status string             `json:"status"`
	Error  *responsesAPIError `json:"error"`
	Output []json.RawMessage  `json:"output"`
	Usage  struct {
		InputTokens        int `json:"input_tokens"`
		OutputTokens       int `json:"output_tokens"`
		InputTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
	IncompleteDetails struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}

type responsesAPIError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

func decodeResponsesPayload(r io.Reader) (*responsesPayload, error) {
	var p responsesPayload
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		return nil, fmt.Errorf("responses: decoding response: %w", err)
	}
	return &p, nil
}

func (p *OpenAIResponsesProvider) chatBackground(ctx context.Context, payload *responsesPayload) (*ChatResponse, error) {
	final, err := p.pollBackground(ctx, payload, nil)
	if err != nil {
		return nil, err
	}
	if final.Status == responsesStatusFailed || final.Status == responsesStatusCancelled {
		return nil, backgroundTerminalError(final)
	}
	return chatResponseFromPayload(final), nil
}

func chatResponseFromPayload(payload *responsesPayload) *ChatResponse {
	out := &ChatResponse{Message: Message{Role: "assistant"}}
	for _, rawItem := range payload.Output {
		var item struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			ID      string `json:"id"`
			Content []struct {
				Type        string               `json:"type"`
				Text        string               `json:"text"`
				Annotations []responseAnnotation `json:"annotations"`
			} `json:"content"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}
		if err := json.Unmarshal(rawItem, &item); err != nil {
			continue
		}
		switch item.Type {
		case "message":
			for _, c := range item.Content {
				if c.Type == "output_text" && (c.Text != "" || len(c.Annotations) > 0) {

					out.Message.Content = append(out.Message.Content,
						TextBlock(appendResponsesCitations(c.Text, c.Annotations)))
				}
			}
		case "code_interpreter_call", "file_search_call":

			if block, ok := formatResponsesServerItem(rawItem); ok {
				out.Message.Content = append(out.Message.Content, TextBlock(block))
			}
		case "function_call":
			args := item.Arguments
			if args == "" {
				args = "{}"
			}
			if !json.Valid([]byte(args)) {
				if repaired, ok := RepairJSON([]byte(args)); ok {
					args = string(repaired)
				}
			}
			out.Message.Content = append(out.Message.Content,
				ToolUseBlock(item.CallID, item.Name, json.RawMessage(args)))
		case "reasoning":

			out.Message.Content = append(out.Message.Content, ContentBlock{
				Type:              "thinking",
				ThinkingSignature: string(rawItem),
			})
		case "web_search_call":

			out.Message.Content = append(out.Message.Content, responsesServerToolBlock(rawItem))
		default:

			if id, op, ok := decodeResponsesApplyPatchCall(rawItem); ok {
				args := op
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				out.Message.Content = append(out.Message.Content,
					ToolUseBlock(id, applyPatchInternalToolName, args))
			}
		}
	}
	out.Usage = TokenUsage{
		InputTokens:  payload.Usage.InputTokens,
		OutputTokens: payload.Usage.OutputTokens,

		CacheRead: payload.Usage.InputTokensDetails.CachedTokens,
	}
	if payload.Status == responsesStatusIncomplete {
		out.StopReason = "max_tokens"
	}
	return out
}

func (p *OpenAIResponsesProvider) sendEvent(ctx context.Context, ch chan<- StreamEvent, ev StreamEvent) bool {

	select {
	case ch <- ev:
		return true
	default:
	}
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func (p *OpenAIResponsesProvider) ChatStream(ctx context.Context, messages []Message, tools []ToolDefinition) (<-chan StreamEvent, error) {
	req, err := p.buildRequest(messages, tools, true)
	if err != nil {
		return nil, err
	}
	if p.background {
		return p.chatStreamBackground(ctx, req)
	}
	ch := make(chan StreamEvent, 64)
	safego.Go("provider.openaiResponses.streamRead", func() {
		defer close(ch)

		parentCtx := ctx
		var cancelAttempt context.CancelFunc
		defer func() { cancelAttempt() }()
		budget := newRetryBudget()
		attempts := p.policy.attempts()
		for attempt := 0; attempt < attempts; attempt++ {
			if attempt > 0 {
				cancelAttempt()
				debug.Log("openai-responses", "Stream retry attempt %d/%d model=%s baseURL=%s", attempt+1, p.policy.attempts(), p.model, p.baseURL)
			}

			ctx, cancelAttempt = p.policy.withTimeout(parentCtx)
			httpResp, err := p.post(ctx, req)
			if err != nil {
				if isRetryableForContext(ctx, err) && attempt < attempts-1 {
					delay := retryDelay(err, attempt)
					debug.Log("openai-responses", "CONNECT FAILED model=%s baseURL=%s attempt=%d/%d delay=%v: %T: %v", p.model, p.baseURL, attempt+1, p.policy.attempts(), delay, err, err)

					if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventSystem, Text: fmt.Sprintf("[Retry %d/%d, waiting %v...] ", attempt+1, p.policy.attempts(), delay)}) {
						return
					}
					if isTimeoutClassError(err) && p.policy.timeoutRetryInPlace() {
						budget.unlimited = true
						attempts = retryAlwaysAttempts
					}
					if notice := TimeoutRetryNotice(err, attempt); notice != "" {
						if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventSystem, Text: notice}) {
							return
						}
					}
					if sleepErr := budget.sleep(ctx, delay); sleepErr != nil {

						if sleepErr == errRetryBudgetExhausted {
							sleepErr = fmt.Errorf("%w: %w", errRetryBudgetExhausted, err)
						}
						p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: sleepErr})
						return
					}
					continue
				}
				debug.Log("openai-responses", "CONNECT FATAL model=%s baseURL=%s attempt=%d/%d: %T: %v", p.model, p.baseURL, attempt+1, p.policy.attempts(), err, err)
				p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: fmt.Errorf("responses stream: %w", err)})
				return
			}
			retry, scanErr := p.readResponsesStream(ctx, httpResp, ch, messages)
			if !retry {
				return
			}

			delay := retryDelay(scanErr, attempt)
			if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventSystem, Text: fmt.Sprintf("[Retry %d/%d, waiting %v...] ", attempt+1, p.policy.attempts(), delay)}) {
				return
			}
			if isTimeoutClassError(scanErr) && p.policy.timeoutRetryInPlace() {
				budget.unlimited = true
				attempts = retryAlwaysAttempts
			}
			if notice := TimeoutRetryNotice(scanErr, attempt); notice != "" {
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventSystem, Text: notice}) {
					return
				}
			}
			if sleepErr := budget.sleep(ctx, delay); sleepErr != nil {
				if sleepErr == errRetryBudgetExhausted {
					sleepErr = fmt.Errorf("%w: %w", errRetryBudgetExhausted, scanErr)
				}
				p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: sleepErr})
				return
			}
		}
		p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: fmt.Errorf("responses stream: %d retry attempts exhausted", p.policy.attempts())})
	})
	return ch, nil
}

func (p *OpenAIResponsesProvider) readResponsesStream(ctx context.Context, httpResp *http.Response, ch chan<- StreamEvent, messages []Message) (retryable bool, lastErr error) {
	defer httpResp.Body.Close()
	scanner := bufio.NewScanner(httpResp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var doneSent bool
	emitted := false
	outputChars := 0
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev struct {
			Type  string          `json:"type"`
			Delta string          `json:"delta"`
			Item  json.RawMessage `json:"item"`
			Resp  json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "response.output_text.delta":
			if ev.Delta != "" {
				outputChars += len(ev.Delta)
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventText, Text: ev.Delta}) {
					return false, ctx.Err()
				}
				emitted = true
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if ev.Delta != "" {
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventReasoning, Text: ev.Delta}) {
					return false, ctx.Err()
				}
				emitted = true
			}
		case "response.output_item.added":
			var item struct {
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal(ev.Item, &item) == nil && item.Type == "function_call" && item.CallID != "" {
				args := item.Arguments
				if args == "" {
					args = "{}"
				}
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventToolCallChunk, Tool: ToolCallDelta{
					ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(args),
				}}) {
					return false, ctx.Err()
				}
				emitted = true
			}

			if id, op, ok := decodeResponsesApplyPatchCall(ev.Item); ok {
				args := op
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventToolCallChunk, Tool: ToolCallDelta{
					ID: id, Name: applyPatchInternalToolName, Arguments: args,
				}}) {
					return false, ctx.Err()
				}
				emitted = true
			}
		case "response.output_item.done":
			var item struct {
				Type      string `json:"type"`
				CallID    string `json:"call_id"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}
			if json.Unmarshal(ev.Item, &item) == nil && item.Type == "reasoning" {

				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventReasoning, ThinkingSignature: string(ev.Item)}) {
					return false, ctx.Err()
				}
				emitted = true
			}
			if json.Unmarshal(ev.Item, &item) == nil && item.Type == "function_call" && item.CallID != "" {
				args := item.Arguments
				if args == "" {
					args = "{}"
				}
				if !json.Valid([]byte(args)) {
					if repaired, ok := RepairJSON([]byte(args)); ok {
						args = string(repaired)
					}
				}
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventToolCallDone, Tool: ToolCallDelta{
					ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(args),
				}}) {
					return false, ctx.Err()
				}
				outputChars += len(item.Name) + len(args)
				emitted = true
			}

			if id, op, ok := decodeResponsesApplyPatchCall(ev.Item); ok {
				args := op
				if len(args) == 0 {
					args = json.RawMessage("{}")
				}
				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventToolCallDone, Tool: ToolCallDelta{
					ID: id, Name: applyPatchInternalToolName, Arguments: args,
				}}) {
					return false, ctx.Err()
				}
				emitted = true
			}
			if json.Unmarshal(ev.Item, &item) == nil && item.Type == "web_search_call" {

				if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventServerTool, Block: responsesServerToolBlock(ev.Item)}) {
					return false, ctx.Err()
				}
				emitted = true
			}
			if json.Unmarshal(ev.Item, &item) == nil && (item.Type == "code_interpreter_call" || item.Type == "file_search_call") {

				if block, ok := formatResponsesServerItem(ev.Item); ok {
					if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventText, Text: block}) {
						return false, ctx.Err()
					}
					emitted = true
				}
			}
		case "response.completed", "response.incomplete":
			usage, stop := parseResponsesFinal(data)
			usage = p.estimateStreamUsage(ctx, usage, messages, outputChars)
			if !p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventDone, Usage: usage, Truncated: stop == "max_tokens" || ev.Type == "response.incomplete"}) {
				return false, ctx.Err()
			}
			doneSent = true
		case "response.failed":
			var respErr struct {
				Response struct {
					Error struct {
						Message string `json:"message"`
					} `json:"error"`
				} `json:"response"`
			}
			_ = json.Unmarshal([]byte(data), &respErr)
			msg := respErr.Response.Error.Message
			if msg == "" {
				msg = "responses stream failed"
			}
			p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: fmt.Errorf("responses: %s", msg)})
			doneSent = true
		case "error":
			var errPayload struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal([]byte(data), &errPayload)
			msg := errPayload.Message
			if msg == "" {
				msg = "responses stream error"
			}
			p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: fmt.Errorf("responses: %s", msg)})
			doneSent = true
		}
		if doneSent {
			return
		}
	}
	if err := scanner.Err(); err != nil {

		if !emitted && isRetryableForContext(ctx, err) {
			return true, err
		}
		if ctx.Err() == nil {
			p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: fmt.Errorf("responses stream: %w", err)})
		} else {
			p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: ctx.Err()})
		}
		return false, err
	}
	if !doneSent {
		if ctx.Err() != nil {
			p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventError, Error: ctx.Err()})
			return false, ctx.Err()
		}

		// EOF without response.completed: the turn may have been cut mid-generation.
		// Keep the existing "accept partial output" behavior, but flag it so the
		// agent can tell this apart from a clean end, and estimate usage locally so
		// the turn is still accounted (a nil Usage made the agent skip the update).
		debug.Log("openai-responses", "stream ended without response.completed: estimating usage (output_chars=%d)", outputChars)
		usage := p.estimateStreamUsage(ctx, nil, messages, outputChars)
		p.sendEvent(ctx, ch, StreamEvent{Type: StreamEventDone, Usage: usage, Incomplete: true})
	}
	return false, nil
}

// estimateStreamUsage fills the zero fields of a usage report (or builds one
// from scratch when usage is nil) with local estimates: CountTokens for the
// prompt and chars/3 for the output. Mirrors the OpenAI chat-completions path
// so a stream that ends without response.completed still reports usage.
func (p *OpenAIResponsesProvider) estimateStreamUsage(ctx context.Context, usage *TokenUsage, messages []Message, outputChars int) *TokenUsage {
	if usage == nil {
		inputTokens, err := p.CountTokens(ctx, messages)
		if err != nil {
			inputTokens = 0
		}
		return &TokenUsage{
			InputTokens:       inputTokens,
			OutputTokens:      estimateTokensFromChars(outputChars),
			PromptTokensTotal: inputTokens,
		}
	}
	if usage.OutputTokens == 0 && outputChars > 0 {
		usage.OutputTokens = estimateTokensFromChars(outputChars)
	}
	if usage.InputTokens == 0 {
		if it, err := p.CountTokens(ctx, messages); err == nil {
			usage.InputTokens = it
			usage.PromptTokensTotal = it
		}
	}
	return usage
}

func parseResponsesFinal(data string) (*TokenUsage, string) {
	var final struct {
		Response struct {
			Usage struct {
				InputTokens        int `json:"input_tokens"`
				OutputTokens       int `json:"output_tokens"`
				InputTokensDetails struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"input_tokens_details"`
				OutputTokensDetails struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"output_tokens_details"`
			} `json:"usage"`
			IncompleteDetails struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(data), &final); err != nil {
		return nil, ""
	}
	u := &TokenUsage{
		InputTokens:  final.Response.Usage.InputTokens,
		OutputTokens: final.Response.Usage.OutputTokens,
		CacheRead:    final.Response.Usage.InputTokensDetails.CachedTokens,
	}
	return u, final.Response.IncompleteDetails.Reason
}
