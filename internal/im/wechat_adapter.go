package im

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	ilinkBaseURL           = "https://ilinkai.weixin.qq.com"
	ilinkGetQRCodePath     = "/ilink/bot/get_bot_qrcode"
	ilinkGetQRCodeStatus   = "/ilink/bot/get_qrcode_status"
	ilinkGetUpdatesPath    = "/ilink/bot/getupdates"
	ilinkSendMessagePath   = "/ilink/bot/sendmessage"
	ilinkLongPollTimeoutMs = 35000
)

const (
	wechatMaxChunksPerSend = 5
	wechatContextTokenTTL  = 24 * time.Hour
	wechatSeenMsgTTL       = 5 * time.Minute
	wechatSeenMsgCapacity  = 512
)

const wechatTruncateNotice = "\n\n[消息过长，已截断]"

const (
	ilinkItemText  = 1
	ilinkItemImage = 2
	ilinkItemVoice = 3
	ilinkItemFile  = 4
	ilinkItemVideo = 5
)

const (
	ilinkMsgTypeUser = 1
	ilinkMsgTypeBot  = 2
)

const (
	ilinkMsgStateNew        = 1
	ilinkMsgStateProcessing = 2
	ilinkMsgStateFinish     = 3
)

const WechatDefaultOutputMode = "summary"

func HasWechatAdapter(mgr *Manager) bool {
	if mgr == nil {
		return false
	}
	snapshot := mgr.Snapshot()
	for _, a := range snapshot.Adapters {
		if a.Platform == PlatformWechat && a.Healthy {
			return true
		}
	}
	return false
}

type WechatAdapter struct {
	name       string
	manager    *Manager
	httpClient *http.Client
	lpClient   *http.Client

	baseURL string

	mu        sync.RWMutex
	connected bool
	botToken  string
	cursor    string
	seen      map[int64]time.Time
}

type ilinkQRCodeResponse struct {
	QRCode           string `json:"qrcode"`
	QRCodeImgContent string `json:"qrcode_img_content"`
}

type ilinkQRCodeStatusResponse struct {
	Status   string `json:"status"`
	BotToken string `json:"bot_token"`
	BaseURL  string `json:"baseurl"`
}

type ilinkGetUpdatesResponse struct {
	Ret               int            `json:"ret"`
	ErrCode           int            `json:"errcode"`
	ErrMsg            string         `json:"errmsg"`
	Msgs              []ilinkMessage `json:"msgs"`
	GetUpdatesBuf     string         `json:"get_updates_buf"`
	LongPollTimeoutMs int            `json:"longpolling_timeout_ms"`
}

type ilinkMessage struct {
	Seq          int64       `json:"seq"`
	MessageID    int64       `json:"message_id"`
	FromUserID   string      `json:"from_user_id"`
	ToUserID     string      `json:"to_user_id"`
	ClientID     string      `json:"client_id"`
	CreateTimeMs int64       `json:"create_time_ms"`
	SessionID    string      `json:"session_id"`
	GroupID      string      `json:"group_id"`
	MessageType  int         `json:"message_type"`
	MessageState int         `json:"message_state"`
	ContextToken string      `json:"context_token"`
	ItemList     []ilinkItem `json:"item_list"`
}

type ilinkItem struct {
	Type      int             `json:"type"`
	TextItem  *ilinkTextItem  `json:"text_item,omitempty"`
	ImageItem *ilinkImageItem `json:"image_item,omitempty"`
	FileItem  *ilinkFileItem  `json:"file_item,omitempty"`
}

type ilinkTextItem struct {
	Text string `json:"text"`
}

type ilinkImageItem struct {
	ImageURL string `json:"image_url"`
	AESKey   string `json:"aes_key"`
}

type ilinkFileItem struct {
	FileURL  string `json:"file_url"`
	FileName string `json:"file_name"`
	FileSize int64  `json:"file_size"`
}

type ilinkSendMessageRequest struct {
	Msg      ilinkOutboundMessage `json:"msg"`
	BaseInfo ilinkBaseInfo        `json:"base_info"`
}

type ilinkBaseInfo struct {
	ChannelVersion string `json:"channel_version"`
}

type ilinkOutboundMessage struct {
	ToUserID     string      `json:"to_user_id"`
	ClientID     string      `json:"client_id"`
	MessageType  int         `json:"message_type"`
	MessageState int         `json:"message_state"`
	ContextToken string      `json:"context_token"`
	ItemList     []ilinkItem `json:"item_list"`
}

func newWechatAdapter(name string, imCfg config.IMConfig, adapterCfg config.IMAdapterConfig, mgr *Manager) (*WechatAdapter, error) {
	baseURL := strings.TrimSpace(stringValue(adapterCfg.Extra, "base_url"))
	if baseURL == "" {
		baseURL = ilinkBaseURL
	}
	botToken := strings.TrimSpace(stringValue(adapterCfg.Extra, "bot_token"))
	return &WechatAdapter{
		name:       name,
		manager:    mgr,
		httpClient: util.NewInsecureAwareClient(30 * time.Second),
		lpClient:   util.NewInsecureAwareClient(40 * time.Second),
		baseURL:    baseURL,
		botToken:   botToken,
		seen:       make(map[int64]time.Time),
	}, nil
}

func (a *WechatAdapter) Name() string { return a.name }

func (a *WechatAdapter) Start(ctx context.Context) {
	debug.Log("wechat", "adapter=%s start", a.name)
	if a.botToken == "" {
		a.publishState(false, "waiting_for_auth", "bot_token not configured — use /wechat to scan QR code")
		return
	}
	a.publishState(false, "connecting", "")
	safego.Go("im.wechat.run", func() { a.run(ctx) })
}

func (a *WechatAdapter) Close() error {
	a.mu.Lock()
	a.connected = false
	a.mu.Unlock()
	return nil
}

// wechatQRClient serves the QR login requests, which have no adapter behind
// them yet: the adapter is only created once the user confirms on the phone.
var wechatQRClient = util.NewInsecureAwareClient(15 * time.Second)

// WechatRequestQRCode asks iLink for a login QR (the legacy wechat panel's
// `a`): token identifies the pending authorization for WechatPollQRCode and
// imgContent is what the QR encodes. baseURL "" is the public iLink host; a
// configured adapter passes its base_url (tui2-retirement S4#12).
func WechatRequestQRCode(ctx context.Context, baseURL string) (token, imgContent string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wechatQRURL(baseURL, ilinkGetQRCodePath)+"?bot_type=3", nil)
	if err != nil {
		return "", "", fmt.Errorf("create qrcode request: %w", err)
	}
	setWechatHeaders(req, "")
	resp, err := wechatQRClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("qrcode request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := util.ReadAll(resp.Body, util.ReadLimitGeneral)
		return "", "", fmt.Errorf("qrcode request failed: status=%d body=%s", resp.StatusCode, string(body))
	}
	var result ilinkQRCodeResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", "", fmt.Errorf("decode qrcode response: %w", err)
	}
	if strings.TrimSpace(result.QRCode) == "" {
		return "", "", fmt.Errorf("empty qrcode token in response")
	}
	return result.QRCode, result.QRCodeImgContent, nil
}

// WechatPollQRCode reports the state of a QR login: "wait" or "" until the
// phone saw it, "scanned" once it did, "confirmed" together with the bot
// token once the user approved; any other status means the login ended.
func WechatPollQRCode(ctx context.Context, baseURL, token string) (status, botToken string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, wechatQRURL(baseURL, ilinkGetQRCodeStatus)+"?qrcode="+url.QueryEscape(token), nil)
	if err != nil {
		return "", "", fmt.Errorf("create status request: %w", err)
	}
	setWechatHeaders(req, "")
	resp, err := wechatQRClient.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("status request: %w", err)
	}
	defer resp.Body.Close()
	var result ilinkQRCodeStatusResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return "", "", fmt.Errorf("decode status response: %w", err)
	}
	return result.Status, result.BotToken, nil
}

// wechatQRURL is the iLink endpoint for a QR request; an empty base URL means
// the public host.
func wechatQRURL(baseURL, path string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = ilinkBaseURL
	}
	return baseURL + path
}

func (a *WechatAdapter) AuthenticateQRCode(ctx context.Context) (qrcode string, imgBase64 string, err error) {
	return WechatRequestQRCode(ctx, a.baseURL)
}

func (a *WechatAdapter) PollQRCodeStatus(ctx context.Context, qrcode string) (status string, botToken string, err error) {
	return WechatPollQRCode(ctx, a.baseURL, qrcode)
}

func (a *WechatAdapter) SetBotToken(token string) {
	a.mu.Lock()
	a.botToken = token
	a.mu.Unlock()
}

func (a *WechatAdapter) run(ctx context.Context) {
	backoffs := []time.Duration{2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second, 60 * time.Second}
	attempt := 0
	for {
		if ctx.Err() != nil {
			a.publishState(false, "stopped", "")
			return
		}
		if err := a.pollLoop(ctx); err != nil {
			errMsg := err.Error()
			isRecoverable := strings.Contains(errMsg, "EOF") ||
				strings.Contains(errMsg, "timeout") ||
				strings.Contains(errMsg, "connection refused") ||
				strings.Contains(errMsg, "context deadline")
			if isRecoverable {
				debug.Log("wechat", "adapter=%s recoverable poll error: %v", a.name, err)
			} else {
				a.publishState(false, "error", errMsg)
				debug.Log("wechat", "adapter=%s error: %v", a.name, err)
			}
		} else {

			attempt = 0
			continue
		}
		delay := backoffs[min(attempt, len(backoffs)-1)]
		attempt++
		select {
		case <-ctx.Done():
			a.publishState(false, "stopped", "")
			return
		case <-time.After(jitterDuration(delay)):
		}
	}
}

func (a *WechatAdapter) pollLoop(ctx context.Context) error {
	a.mu.Lock()
	token := a.botToken
	cursor := a.cursor
	a.mu.Unlock()

	if token == "" {
		return fmt.Errorf("no bot_token configured")
	}

	body := map[string]interface{}{
		"get_updates_buf": cursor,
		"base_info": map[string]string{
			"channel_version": "2.0.0",
		},
	}
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshal getupdates: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+ilinkGetUpdatesPath, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("create getupdates request: %w", err)
	}
	setWechatHeaders(req, token)

	resp, err := a.lpClient.Do(req)
	if err != nil {
		return fmt.Errorf("getupdates request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("unauthorized — bot_token may be expired, re-scan required")
	}
	if resp.StatusCode != http.StatusOK {
		respBody, _ := util.ReadAll(resp.Body, util.ReadLimitGeneral)
		return fmt.Errorf("getupdates failed: status=%d body=%s", resp.StatusCode, string(respBody))
	}

	var result ilinkGetUpdatesResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode getupdates: %w", err)
	}

	if result.ErrCode == -14 {
		return fmt.Errorf("session expired — bot_token may need re-scan")
	}
	if result.Ret != 0 {
		return fmt.Errorf("getupdates error: ret=%d errcode=%d errmsg=%s", result.Ret, result.ErrCode, result.ErrMsg)
	}
	debug.Log("wechat", "adapter=%s getupdates OK: msgs=%d cursor_len=%d", a.name, len(result.Msgs), len(result.GetUpdatesBuf))

	if result.GetUpdatesBuf != "" {
		a.mu.Lock()
		a.cursor = result.GetUpdatesBuf
		a.mu.Unlock()
	}

	a.mu.Lock()
	if !a.connected {
		a.connected = true
	}
	a.mu.Unlock()
	a.publishState(true, "connected", "")

	for _, msg := range result.Msgs {
		if msg.MessageType != ilinkMsgTypeUser {
			continue
		}
		a.handleMessage(ctx, msg)
	}
	return nil
}

func (a *WechatAdapter) handleMessage(ctx context.Context, msg ilinkMessage) {
	text := wechatMessageText(msg)
	debug.Log("wechat", "adapter=%s handleMessage: from=%s to=%s items=%d text=%q context_token=%s", a.name, msg.FromUserID, msg.ToUserID, len(msg.ItemList), text, redactSecret(msg.ContextToken))

	if a.seenMessageID(msg.MessageID) {
		debug.Log("wechat", "adapter=%s handleMessage: duplicate message_id=%d, skipping", a.name, msg.MessageID)
		return
	}

	if strings.TrimSpace(text) == "" {
		if unsupported := wechatUnsupportedItemKind(msg); unsupported != 0 {
			notice := "[暂不支持语音消息，请发送文字]"
			switch unsupported {
			case ilinkItemVideo:
				notice = "[暂不支持视频消息，请发送文字]"
			case ilinkItemImage:
				notice = "[暂不支持图片消息，请发送文字]"
			case ilinkItemFile:
				notice = "[暂不支持文件消息，请发送文字]"
			}
			debug.Log("wechat", "adapter=%s unsupported item type=%d from=%s, replying notice", a.name, unsupported, msg.FromUserID)
			channelID := msg.FromUserID
			if msg.GroupID != "" {
				channelID = msg.GroupID
			}
			if err := a.sendTextToUser(ctx, channelID, notice, msg.ContextToken); err != nil {
				debug.Log("wechat", "adapter=%s unsupported-type notice to=%s failed: %v", a.name, channelID, err)
			}
			return
		}
		debug.Log("wechat", "adapter=%s handleMessage: empty text, skipping", a.name)
		return
	}

	channelID := msg.FromUserID
	if msg.GroupID != "" {
		channelID = msg.GroupID
	}

	inbound := InboundMessage{
		Envelope: Envelope{
			Adapter:    a.name,
			Platform:   PlatformWechat,
			ChannelID:  channelID,
			SenderID:   msg.FromUserID,
			MessageID:  strconv.FormatInt(msg.MessageID, 10),
			ReceivedAt: time.Now(),
		},
		Text: text,
		Metadata: map[string]string{
			"group_id": msg.GroupID,
		},
	}

	pairingResult, err := a.manager.HandlePairingInbound(inbound)
	if err != nil && err != ErrNoSessionBound {
		a.publishState(false, "warning", err.Error())
	}
	if pairingResult.Consumed {
		a.replyToPairing(ctx, channelID, msg, pairingResult)
		return
	}

	if err := a.manager.HandleInbound(ctx, inbound); err != nil {
		if err == ErrInboundChannelDenied {
			a.replyUnauthorized(ctx, channelID, msg)
			return
		}
		if err != ErrNoChannelBound {
			debug.Log("wechat", "adapter=%s handle inbound error: %v", a.name, err)
		}
		return
	}

	if a.manager != nil && msg.ContextToken != "" {
		a.manager.UpdateBindingContextToken(a.name, msg.ContextToken)
	}
}

func wechatUnsupportedItemKind(msg ilinkMessage) int {
	for _, item := range msg.ItemList {

		switch item.Type {
		case ilinkItemVoice, ilinkItemVideo, ilinkItemImage, ilinkItemFile:
			return item.Type
		}
	}
	return 0
}

func wechatMessageText(msg ilinkMessage) string {
	var textParts []string
	for _, item := range msg.ItemList {
		if item.Type == ilinkItemText && item.TextItem != nil {
			textParts = append(textParts, item.TextItem.Text)
		}
	}
	return strings.Join(textParts, "\n")
}

func (a *WechatAdapter) replyToPairing(ctx context.Context, channelID string, msg ilinkMessage, pairingResult PairingResult) {
	if pairingResult.Bound && msg.ContextToken != "" {
		a.manager.UpdateBindingContextToken(a.name, msg.ContextToken)
	}
	if err := a.sendTextToUser(ctx, channelID, pairingResult.ReplyText, msg.ContextToken); err != nil {
		debug.Log("wechat", "adapter=%s pairing reply to=%s failed: %v", a.name, channelID, err)
	}
	if err := a.manager.NotifyPreviousBindingReplaced(ctx, pairingResult); err != nil {
		debug.Log("wechat", "adapter=%s notify previous channel: %v", a.name, err)
	}
}

func (a *WechatAdapter) replyUnauthorized(ctx context.Context, channelID string, msg ilinkMessage) {
	debug.Log("wechat", "adapter=%s unauthorized inbound channel=%s", a.name, channelID)
	if err := a.sendTextToUser(ctx, channelID, UnauthorizedMessage(a.manager.Language()), msg.ContextToken); err != nil {
		debug.Log("wechat", "adapter=%s unauthorized-reply to=%s failed: %v", a.name, channelID, err)
	}
}

func (a *WechatAdapter) sendTextToUser(ctx context.Context, toUserID, content, contextToken string) error {
	a.mu.RLock()
	token := a.botToken
	a.mu.RUnlock()

	if token == "" {
		debug.Log("wechat", "adapter=%s sendTextToUser to=%s skipped: no bot_token", a.name, toUserID)
		return fmt.Errorf("wechat adapter %q: cannot reply to %s: no bot_token configured", a.name, toUserID)
	}
	if strings.TrimSpace(content) == "" {
		debug.Log("wechat", "adapter=%s sendTextToUser to=%s skipped: empty content", a.name, toUserID)
		return fmt.Errorf("wechat adapter %q: reply to %s is empty", a.name, toUserID)
	}

	debug.Log("wechat", "adapter=%s sendTextToUser to=%s context_token=%s text_len=%d",
		a.name, toUserID, redactSecret(contextToken), len(content))

	items := []ilinkItem{
		{Type: ilinkItemText, TextItem: &ilinkTextItem{Text: content}},
	}

	outMsg := ilinkSendMessageRequest{
		Msg: ilinkOutboundMessage{
			ToUserID:     toUserID,
			ClientID:     generateWechatClientID(),
			MessageType:  ilinkMsgTypeBot,
			MessageState: ilinkMsgStateFinish,
			ContextToken: contextToken,
			ItemList:     items,
		},
		BaseInfo: ilinkBaseInfo{ChannelVersion: "2.0.0"},
	}

	bodyJSON, err := json.Marshal(outMsg)
	if err != nil {
		return fmt.Errorf("marshal sendmessage: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+ilinkSendMessagePath, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("create sendmessage request: %w", err)
	}
	setWechatHeaders(req, token)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sendmessage request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sendmessage status=%d", resp.StatusCode)
	}
	var result struct {
		Ret     int    `json:"ret"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {

		debug.Log("wechat", "adapter=%s sendmessage response decode failed: %v", a.name, err)
		return nil
	}
	if result.Ret != 0 || result.ErrCode != 0 {

		return fmt.Errorf("sendmessage error: ret=%d errcode=%d errmsg=%s", result.Ret, result.ErrCode, result.ErrMsg)
	}
	debug.Log("wechat", "adapter=%s sendmessage OK", a.name)
	return nil
}

func (a *WechatAdapter) Send(ctx context.Context, binding ChannelBinding, event OutboundEvent) error {
	a.mu.RLock()
	token := a.botToken
	a.mu.RUnlock()

	contextToken := binding.ContextToken

	if token == "" {
		return fmt.Errorf("wechat adapter %q: no bot_token", a.name)
	}

	if contextToken != "" && !binding.ContextTokenUpdatedAt.IsZero() {
		if age := time.Since(binding.ContextTokenUpdatedAt); age > wechatContextTokenTTL {
			debug.Log("wechat", "adapter=%s Send: context_token expired (age=%s)", a.name, age.Truncate(time.Minute))
			return fmt.Errorf("wechat adapter %q: context_token expired (age %s > %s); send a message to the bot to refresh it", a.name, age.Truncate(time.Minute), wechatContextTokenTTL)
		}
	}

	toUserID := binding.ChannelID

	text := stripMarkdown(strings.TrimSpace(a.outboundText(event)))

	images, remainder := ExtractImagesFromText(text)
	text = stripMarkdown(strings.TrimSpace(remainder))
	sentImage := false
	attempted := 0
	sentImages := 0
	for _, img := range images {
		url := wechatImageURL(img)
		if url == "" {
			debug.Log("wechat", "adapter=%s image kind=%s not deliverable via iLink (needs public URL), skipped", a.name, img.Kind)
			continue
		}
		attempted++
		if err := a.sendSingleImage(ctx, token, toUserID, contextToken, url); err != nil {
			debug.Log("wechat", "adapter=%s image %s failed: %v", a.name, url, err)
			continue
		}
		sentImage = true
		sentImages++

		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	if text == "" {
		if sentImage || len(images) == 0 {
			debug.Log("wechat", "adapter=%s Send skipped: outboundText returned empty for kind=%s", a.name, event.Kind)
			return nil
		}

		if attempted > 0 {
			return fmt.Errorf("wechat: all %d image(s) failed to send via iLink", attempted)
		}
		return fmt.Errorf("wechat: %d image(s) not deliverable via iLink (need public URLs)", len(images))
	}

	debug.Log("wechat", "adapter=%s Send to=%s context_token=%s text_len=%d kind=%s",
		a.name, toUserID, redactSecret(contextToken), len(text), event.Kind)

	chunks := SplitMessageForPlatform(text, PlatformWechat)

	textQuota := wechatMaxChunksPerSend - sentImages
	if textQuota < 1 {
		textQuota = 1
	}
	if len(chunks) > textQuota {
		origChunks := len(chunks)

		last := chunks[textQuota-1]
		if maxBytes := PlatformLimits[PlatformWechat]; maxBytes > 0 && len(last)+len(wechatTruncateNotice) > maxBytes {
			last = truncateWechatBytes(last, maxBytes-len(wechatTruncateNotice))
		}
		chunks = append(chunks[:textQuota-1], last+wechatTruncateNotice)
		debug.Log("wechat", "adapter=%s Send: capped %d chunks to %d with truncation notice", a.name, origChunks, textQuota)
	}
	for i, chunk := range chunks {
		if err := a.sendSingleChunk(ctx, token, toUserID, contextToken, chunk); err != nil {
			debug.Log("wechat", "adapter=%s chunk %d/%d failed: %v", a.name, i+1, len(chunks), err)
			return err
		}

		if i < len(chunks)-1 {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	debug.Log("wechat", "adapter=%s sendmessage OK to=%s chunks=%d", a.name, toUserID, len(chunks))
	return nil
}

func wechatImageURL(img ExtractedImage) string {
	if img.Kind != "url" {
		return ""
	}
	if strings.HasPrefix(img.Data, "http://") || strings.HasPrefix(img.Data, "https://") {
		return img.Data
	}
	return ""
}

func (a *WechatAdapter) sendSingleImage(ctx context.Context, token, toUserID, contextToken, imageURL string) error {
	items := []ilinkItem{
		{Type: ilinkItemImage, ImageItem: &ilinkImageItem{ImageURL: imageURL}},
	}
	outMsg := ilinkSendMessageRequest{
		Msg: ilinkOutboundMessage{
			ToUserID:     toUserID,
			ClientID:     generateWechatClientID(),
			MessageType:  ilinkMsgTypeBot,
			MessageState: ilinkMsgStateFinish,
			ContextToken: contextToken,
			ItemList:     items,
		},
		BaseInfo: ilinkBaseInfo{ChannelVersion: "2.0.0"},
	}

	bodyJSON, err := json.Marshal(outMsg)
	if err != nil {
		return fmt.Errorf("marshal image sendmessage: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+ilinkSendMessagePath, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("create image sendmessage request: %w", err)
	}
	setWechatHeaders(req, token)
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("send image: %w", err)
	}
	defer resp.Body.Close()
	respData, _ := util.ReadAll(resp.Body, util.ReadLimitGeneral)

	var result struct {
		Ret     int    `json:"ret"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(respData, &result); err != nil {
		return fmt.Errorf("parse image sendmessage response: %w", err)
	}
	if result.Ret != 0 || result.ErrCode != 0 {
		return fmt.Errorf("WeChat image send [ret=%d errcode=%d]: %s", result.Ret, result.ErrCode, result.ErrMsg)
	}
	debug.Log("wechat", "adapter=%s image sendmessage OK url=%s", a.name, imageURL)
	return nil
}

func (a *WechatAdapter) sendSingleChunk(ctx context.Context, token, toUserID, contextToken, text string) error {
	items := []ilinkItem{
		{Type: ilinkItemText, TextItem: &ilinkTextItem{Text: text}},
	}
	outMsg := ilinkSendMessageRequest{
		Msg: ilinkOutboundMessage{
			ToUserID:     toUserID,
			ClientID:     generateWechatClientID(),
			MessageType:  ilinkMsgTypeBot,
			MessageState: ilinkMsgStateFinish,
			ContextToken: contextToken,
			ItemList:     items,
		},
		BaseInfo: ilinkBaseInfo{ChannelVersion: "2.0.0"},
	}

	bodyJSON, err := json.Marshal(outMsg)
	if err != nil {
		return fmt.Errorf("marshal sendmessage: %w", err)
	}

	debug.Log("wechat", "adapter=%s sendmessage body_len=%d has_context_token=%v",
		a.name, len(bodyJSON), contextToken != "")

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+ilinkSendMessagePath, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("create sendmessage request: %w", err)
	}
	setWechatHeaders(req, token)

	resp, err := a.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("sendmessage request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		debug.Log("wechat", "adapter=%s sendmessage failed: status=%d body=%s", a.name, resp.StatusCode, string(respBody))
		return fmt.Errorf("sendmessage failed: status=%d body=%s", resp.StatusCode, string(respBody))
	}
	var sendResp struct {
		Ret     int    `json:"ret"`
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sendResp); err != nil {
		debug.Log("wechat", "adapter=%s sendmessage response parse error (non-fatal): %v", a.name, err)
	} else if sendResp.Ret != 0 || sendResp.ErrCode != 0 {
		return fmt.Errorf("sendmessage error: ret=%d errcode=%d errmsg=%s", sendResp.Ret, sendResp.ErrCode, sendResp.ErrMsg)
	}
	return nil
}

func (a *WechatAdapter) seenMessageID(msgID int64) bool {
	if msgID == 0 {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil {
		a.seen = make(map[int64]time.Time)
	}
	now := time.Now()
	if len(a.seen) >= wechatSeenMsgCapacity {
		for id, seenAt := range a.seen {
			if now.Sub(seenAt) > wechatSeenMsgTTL {
				delete(a.seen, id)
			}
		}

		if len(a.seen) >= wechatSeenMsgCapacity {
			type aged struct {
				id int64
				t  time.Time
			}
			entries := make([]aged, 0, len(a.seen))
			for id, t := range a.seen {
				entries = append(entries, aged{id, t})
			}
			sort.Slice(entries, func(i, j int) bool { return entries[i].t.Before(entries[j].t) })
			for _, e := range entries[:len(entries)/2] {
				delete(a.seen, e.id)
			}
		}
	}
	if _, ok := a.seen[msgID]; ok {
		return true
	}
	a.seen[msgID] = now
	return false
}

func truncateWechatBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

// setWechatHeaders is the header set every iLink request carries, bot token or
// not (the QR login has no token yet).
func setWechatHeaders(req *http.Request, token string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AuthorizationType", "ilink_bot_token")
	var buf [4]byte
	_, _ = rand.Read(buf[:])
	uin := uint32(buf[0]) | uint32(buf[1])<<8 | uint32(buf[2])<<16 | uint32(buf[3])<<24
	req.Header.Set("X-WECHAT-UIN", base64.StdEncoding.EncodeToString([]byte(strconv.FormatUint(uint64(uin), 10))))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

func (a *WechatAdapter) publishState(healthy bool, status, lastErr string) {
	if a.manager == nil {
		return
	}
	a.manager.PublishAdapterState(AdapterState{
		Name:      a.name,
		Platform:  PlatformWechat,
		Healthy:   healthy,
		Status:    status,
		LastError: lastErr,
	})
}

func generateWechatClientID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("go-weixin-%x", b)
}

func (m *Manager) WechatAdapter() *WechatAdapter {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, sink := range m.sinks {
		if wa, ok := sink.(*WechatAdapter); ok {
			return wa
		}
	}
	return nil
}
