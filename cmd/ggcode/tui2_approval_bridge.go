package main

import (
	"context"
	"strings"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/im"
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
	if b.emitter != nil {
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
			Kind: webui.InteractionKindApproval, ID: id, ToolName: toolName, Input: input,
		})
	}
}

func (b *tui2ApprovalBridge) ApprovalResolved(id, toolName, decision string) {
	if b == nil || strings.TrimSpace(id) == "" {
		return
	}
	lang := tui2IMLanguage(b.lang)
	if b.emitter != nil {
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

// tui2IMBridge is the IM -> tui2 inbound bridge. In the opentui frontend the
// daemon bridge is not installed, so without this the bound channels cannot
// answer approvals (or send prompts) at all.
type tui2IMBridge struct {
	shell   func() *tui2.Shell
	emitter *im.IMEmitter
	lang    string
}

func (b *tui2IMBridge) SubmitInboundMessage(ctx context.Context, msg im.InboundMessage) error {
	text := strings.TrimSpace(msg.Text)
	if text == "" {
		return nil
	}
	sh := b.shell()
	// A reply while a questionnaire is open answers it instead of starting a
	// new turn (which would queue behind the blocked run and never be seen).
	// Slash and shell commands keep their own meaning, as in legacy routing.
	if sh != nil && !strings.HasPrefix(text, "/") && !im.IsInboundShellCommand(text) {
		if handled, err := sh.ResolveAskUserFromText(text); handled {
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
	if decision, ok := im.ParseApprovalReply(text); ok {
		always := im.IsApprovalAlwaysReply(text)
		if sh != nil && sh.ResolveCurrentApproval(decision, always) {
			// ApprovalResolved already emitted the result to every surface;
			// do not send a duplicate confirmation here.
			return nil
		}
	}
	if sh != nil {
		sh.SubmitExternalFrom(msg.Envelope.Adapter, text)
	}
	return nil
}

func tui2IMLanguage(lang string) im.ToolLanguage {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if lang == "zh" || strings.HasPrefix(lang, "zh-") {
		return im.ToolLangZhCN
	}
	return im.ToolLangEn
}
