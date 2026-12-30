package main

import (
	"context"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/webui"
)

// tui2ApprovalBridge mirrors the tui2 local approval modal to the workspace's
// bound IM channels and to the active mobile share. The local dialog remains
// the source of truth; remote answers call back into ResolveApproval*.
type tui2ApprovalBridge struct {
	shell   func() *tui2.Shell
	emitter *im.IMEmitter
	broker  func() *tunnel.Broker
	webui   *webui.TUIChatBridge
	lang    string
}

func (b *tui2ApprovalBridge) ApprovalRequested(id, toolName, input string) {
	if b == nil || strings.TrimSpace(id) == "" {
		return
	}
	lang := tui2IMLanguage(b.lang)
	// IM = Room (US9): with a fleet the request is numbered under the home
	// agent's name by the relay; the legacy prompt is the no-fleet path.
	if r := b.roomRelay(); r != nil {
		r.ApprovalRequested(homeAgentName, id, toolName, input)
	} else if b.emitter != nil {
		_ = b.emitter.EmitText(im.FormatApprovalRequest(lang, toolName, input))
	}
	if broker := b.broker(); broker != nil {
		agentruntime.PushTunnelApprovalRequest(broker, id, toolName, input, agentruntime.TunnelStateUpdate{
			HasStatus: true,
			Status:    tunnel.StatusBusy,
		})
	}
	if b.webui != nil {
		b.webui.PublishInteraction(webui.InteractionEvent{
			Agent: homeAgentName,
			Kind:  webui.InteractionKindApproval, ID: id, ToolName: toolName, Input: input,
		})
	}
}

func (b *tui2ApprovalBridge) ApprovalResolved(id, toolName, decision string) {
	if b == nil || strings.TrimSpace(id) == "" {
		return
	}
	lang := tui2IMLanguage(b.lang)
	if r := b.roomRelay(); r != nil {
		r.ApprovalResolved(homeAgentName, id, toolName, decision)
	} else if b.emitter != nil {
		if msg := im.FormatApprovalResult(lang, toolName, decision); msg != "" {
			_ = b.emitter.EmitText(msg)
		}
	}
	if broker := b.broker(); broker != nil {
		tunnelDecision := decision
		if tunnelDecision == "always" {
			tunnelDecision = tunnel.DecisionAlwaysAllow
		}
		update := agentruntime.TunnelStateUpdate{}
		if sh := b.shell(); sh != nil {
			busy, status := sh.TunnelRunState()
			update.HasStatus = true
			update.Status = tunnel.StatusIdle
			if busy {
				update.Status = tunnel.StatusBusy
			}
			update.StatusMsg = status
		}
		agentruntime.PushTunnelApprovalResult(broker, id, tunnelDecision, update)
	}
	if b.webui != nil {
		b.webui.ResolveInteraction(webui.InteractionKindApproval, id, decision)
	}
}

// roomRelay is the process's Room relay over IM when the startFleet hook
// installed one (fleet_im.go); the manager behind this bridge's emitter is
// the one every IM surface of the process shares. nil = no fleet.
func (b *tui2ApprovalBridge) roomRelay() *im.RoomRelay {
	if b == nil || b.emitter == nil {
		return nil
	}
	return b.emitter.Manager().Room()
}

// imRegistryKnows reports whether the IM registry (or its extended set in
// tui2_remote_commands.go) answers the command itself: those keep their
// receipts and gates; everything else goes to the host.
func imRegistryKnows(text string) bool {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return false
	}
	cmd := strings.ToLower(fields[0])
	if _, ok := im.LookupIMSlashCommand(strings.TrimPrefix(cmd, "/")); ok {
		return true
	}
	switch cmd {
	case "/help", "/?", "/commands", "/restart", "/provider", "/model", "/config":
		return true
	}
	return false
}

// tui2IMBridge is the IM -> tui2 inbound bridge. In the opentui frontend the
// daemon bridge is not installed, so without this the bound channels cannot
// answer approvals (or send prompts) at all.
// imTextEmitter is the outbound surface the bridge needs (im.IMEmitter
// satisfies it); an interface keeps the bridge unit-testable with a recorder.
type imTextEmitter interface {
	EmitText(text string) error
}

type tui2IMBridge struct {
	shell   func() *tui2.Shell
	emitter imTextEmitter
	lang    string
	// remote runs IM slash commands through the shared im registry (gated
	// /mode, channel receipts, TUI-only commands refused). When nil, slash
	// commands fall through to the local dispatcher as before.
	remote *tui2RemoteSlash
	// fleetCommand runs a slash the IM registry does not know on the host when a
	// Room is up (room view audit 2026-12-28): /room, /agent, /continue and
	// the process commands (/webui, /share, /et...) as in the TUI. It returns
	// the receipt to emit, "" when the command ran (its answer is a Room row
	// the relay carries). nil: the registry's "Unknown command" stays.
	fleetCommand func(adapter, text string) string
	// private marks a Room agent's own chat: its messages take this shell's
	// prompt and approval paths, never the Room relay (a chat bound to the
	// agent's session is the agent's, not a human Room post).
	private bool
}

func (b *tui2IMBridge) SubmitInboundMessage(ctx context.Context, msg im.InboundMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" && len(msg.Attachments) == 0 {
		return nil
	}
	sh := b.shell()
	promptText := imPromptText(msg, text)
	// A reply while a questionnaire is open answers it instead of starting a
	// new turn (which would queue behind the blocked run and never be seen).
	// Slash and shell commands keep their own meaning, as in legacy routing.
	if sh != nil && !strings.HasPrefix(text, "/") && !im.IsInboundShellCommand(text) {
		if handled, err := sh.ResolveAskUserFromText(promptText); handled {
			if err != nil && b.emitter != nil {
				if tui2IMLanguage(b.lang) == im.ToolLangZhCN {
					_ = b.emitter.EmitText("没有识别出有效的问卷答案，请直接回复选项编号或文本答案。")
				} else {
					_ = b.emitter.EmitText("I couldn't parse that questionnaire answer. Reply with choice numbers or plain text.")
				}
			}
			return nil
		}
	}
	// Slash commands never reach the local dispatcher: the shared registry
	// answers on the channel, keeps the im.remote_dangerous_commands gate on
	// /mode, and refuses TUI-only commands (a remote /quit must not exit the
	// TUI). Unknown commands get the registry's "Unknown command" receipt.
	// The Room's own commands (/agents, /all) come first when a fleet is up;
	// the source adapter goes along so /all echoes to the other adapters only.
	room := b.roomRelay()
	if room != nil && room.HandleSlashFrom(text, msg.Envelope.Adapter) {
		return nil
	}
	// The Room's other commands and the process commands the IM registry
	// does not know run on the host as in the TUI (the answers are Room
	// rows, relayed); the registry's own set (/help, /model, /config...)
	// keeps its path below.
	if room != nil && b.fleetCommand != nil && strings.HasPrefix(text, "/") && !imRegistryKnows(text) {
		if receipt := b.fleetCommand(msg.Envelope.Adapter, text); receipt != "" && b.emitter != nil {
			_ = b.emitter.EmitText(receipt)
		}
		return nil
	}
	if strings.HasPrefix(text, "/") && !im.IsInboundShellCommand(text) && b.remote != nil {
		if receipt, handled := b.remote.handle(text, msg.Envelope.Adapter); handled {
			if receipt != "" && b.emitter != nil {
				_ = b.emitter.EmitText(receipt)
			}
			return nil
		}
	}
	// IM = Room (US9): with a fleet the chat is the human's Room composer -
	// numbered approvals, reply tokens and Room posts - instead of the home
	// agent's prompt path; a questionnaire answer above still wins.
	if room != nil && !b.private && room.HandleInbound(ctx, msg) {
		return nil
	}
	if decision, ok := im.ParseApprovalReply(text); ok {
		if b.rejectStaleApprovalReply(sh, msg) {
			return nil
		}
		always := im.IsApprovalAlwaysReply(text)
		if sh != nil && sh.ResolveCurrentApproval(decision, always) {
			// ApprovalResolved already emitted the result to every surface;
			// do not send a duplicate confirmation here.
			return nil
		}
	}
	if sh != nil {
		// Image attachments travel with the prompt; the non-image blocks carry
		// voice transcripts and file path hints, which used to be dropped for
		// text messages and silently lost for attachment-only messages.
		blocks := msg.ProviderContent()
		if reason := sh.SubmitExternalContent(msg.Envelope.Adapter, promptText, imageBlocksOnly(blocks)); reason != "" && b.emitter != nil {
			_ = b.emitter.EmitText(reason)
		}
	}
	return nil
}

// roomRelay is the process's Room relay over IM when the startFleet hook
// installed one on the manager behind the emitter (fleet_im.go). The
// production emitter is *im.IMEmitter; a test recorder has no manager, so
// the bridge behaves as without a fleet. nil = no fleet.
func (b *tui2IMBridge) roomRelay() *im.RoomRelay {
	if b == nil || b.emitter == nil {
		return nil
	}
	if m, ok := b.emitter.(interface{ Manager() *im.Manager }); ok {
		return m.Manager().Room()
	}
	return nil
}

// imPromptText folds the non-image provider blocks into the prompt. Text
// blocks are the media transcripts and attachment path hints built by
// InboundMessage.ProviderContent; the first one normally repeats msg.Text and
// is skipped so a caption is not duplicated.
func imPromptText(msg im.InboundMessage, text string) string {
	text = strings.TrimSpace(text)
	var extra []string
	skippedText := false
	for _, blk := range msg.ProviderContent() {
		if blk.Type != "text" {
			continue
		}
		part := strings.TrimSpace(blk.Text)
		if part == "" {
			continue
		}
		if !skippedText && text != "" && part == text {
			skippedText = true
			continue
		}
		extra = append(extra, part)
	}
	if len(extra) == 0 {
		return text
	}
	var all []string
	if text != "" {
		all = append(all, text)
	}
	all = append(all, extra...)
	return strings.Join(all, "\n\n")
}

// imageBlocksOnly keeps the image blocks of an inbound message's provider
// content (the text and hint blocks are folded into the prompt separately).
func imageBlocksOnly(blocks []provider.ContentBlock) []provider.ContentBlock {
	var out []provider.ContentBlock
	for _, blk := range blocks {
		if blk.Type == "image" {
			out = append(out, blk)
		}
	}
	return out
}

// imStaleReplyWindow mirrors the legacy daemon bridge: reply-shaped text that
// arrives right after an approval was resolved or expired is dropped, so a
// late "y"/"yes" cannot approve the next request. A var so tests can shorten
// it.
var imStaleReplyWindow = 5 * time.Second

// imReplyClockSkew tolerates clock differences between the IM platform's
// receive time and the local approval open time.
const imReplyClockSkew = 2 * time.Second

// rejectStaleApprovalReply reports whether an approval-shaped reply answers an
// earlier prompt: it was received before the current approval opened, or no
// approval is open and the previous one closed within the stale window. The
// sender is told so on the channel.
func (b *tui2IMBridge) rejectStaleApprovalReply(sh *tui2.Shell, msg im.InboundMessage) bool {
	if sh == nil {
		return false
	}
	open, openedAt, resolvedAt := sh.ApprovalTimeline()
	sent := msg.Envelope.ReceivedAt
	stale := false
	switch {
	case open && !sent.IsZero() && openedAt.Sub(sent) > imReplyClockSkew:
		stale = true
	case !open && !resolvedAt.IsZero() && time.Since(resolvedAt) < imStaleReplyWindow:
		stale = true
	}
	if !stale {
		return false
	}
	debug.Log("im", "tui2 bridge dropped stale approval reply adapter=%s: %.60q", msg.Envelope.Adapter, strings.TrimSpace(msg.Text))
	if b.emitter != nil {
		if tui2IMLanguage(b.lang) == im.ToolLangZhCN {
			_ = b.emitter.EmitText("⏱ 这条回复像是针对已过期的审批提示，已忽略。请针对当前的审批请求重新回复。")
		} else {
			_ = b.emitter.EmitText("⏱ That looked like a reply to an expired approval prompt, so it was ignored. Please resend it for the current request.")
		}
	}
	return true
}

func tui2IMLanguage(lang string) im.ToolLanguage {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "zh" || strings.HasPrefix(lang, "zh-") {
		return im.ToolLangZhCN
	}
	return im.ToolLangEn
}
