package main

import (
	"strings"

	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/permission"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/ggcode/internal/webui"
)

// tui2AskUserBridge mirrors the tui2 questionnaire dialog to the workspace's
// remote surfaces: the run mirror's IM cards, the active mobile share and the
// browser tabs. The local dialog remains the source of truth; structured
// remote answers call back into ResolveAskUserRemote.
type tui2AskUserBridge struct {
	im     *tui2IMMirror
	broker func() *tunnel.Broker
	webui  func() *webui.TUIChatBridge
	shell  func() *tui2.Shell
	// notify arms the delayed "input needed" bell when the questionnaire
	// opens and cancels it when the questionnaire is resolved (tui2
	// notifications).
	notify *tui2Notifier
}

// Asked is the Shell OnAskUserQuestion hook: the IM mirror pushes every
// question as it becomes current, the mobile share and browser tabs receive
// the whole questionnaire once (when the first question opens).
func (b *tui2AskUserBridge) Asked(id string, req toolpkg.AskUserRequest, idx int) {
	if b == nil {
		return
	}
	if idx == 0 && b.notify != nil {
		b.notify.InputNeeded(inputKindQuestion, "Question: "+req.Title)
	}
	b.im.AskUserQuestion(req, idx)
	if idx != 0 {
		return
	}
	if broker := b.broker(); broker != nil {
		broker.PushAskUserRequest(id, req.Title, agentruntime.BuildTunnelAskUserQuestions(req))
	}
	if w := b.webui(); w != nil {
		reqCopy := req
		w.PublishInteraction(webui.InteractionEvent{
			Kind: webui.InteractionKindAskUser, ID: id, Request: &reqCopy,
		})
	}
}

// Resolved is the Shell OnAskUserResolved hook (submitted or cancelled): IM
// channels get the answer summary, the phone and browser tabs are told the
// interaction is closed.
func (b *tui2AskUserBridge) Resolved(id string, req toolpkg.AskUserRequest, resp toolpkg.AskUserResponse) {
	if b == nil {
		return
	}
	if b.notify != nil {
		b.notify.InputAnswered()
	}
	b.im.AskUserResolved(req, resp)
	if broker := b.broker(); broker != nil {
		broker.PushAskUserResponse(id, resp.Status, agentruntime.BuildTunnelAskUserAnswers(resp))
	}
	if w := b.webui(); w != nil {
		decision := webui.InteractionDecisionCancelled
		if resp.Status == toolpkg.AskUserStatusSubmitted {
			decision = "answered"
		}
		w.ResolveInteraction(webui.InteractionKindAskUser, id, decision)
	}
}

// newTUI2InteractionResponder answers browser-tab interaction responses. It
// runs on the websocket read goroutine and only marshals into the shell.
func newTUI2InteractionResponder(sh tui2WebUIShell) webui.InteractionResponder {
	return func(resp webui.InteractionResponse) {
		if sh == nil {
			return
		}
		switch resp.Decision {
		case webui.InteractionDecisionAllow:
			sh.ResolveApprovalByID(resp.ID, permission.Allow, false)
		case webui.InteractionDecisionAlwaysAllow:
			sh.ResolveApprovalByID(resp.ID, permission.Allow, true)
		case webui.InteractionDecisionDeny:
			sh.ResolveApprovalByID(resp.ID, permission.Deny, false)
		case webui.InteractionDecisionCancelled:
			sh.ResolveAskUserRemote(resp.ID, toolpkg.AskUserResponse{Status: toolpkg.AskUserStatusCancelled})
		default:
			// "answered": apply the structured answers to the matching open questionnaire.
			pendingID, req, ok := sh.PendingAskUser()
			if !ok || (pendingID != "" && pendingID != resp.ID) {
				return
			}
			sh.ResolveAskUserRemote(resp.ID, agentruntime.BuildAskUserResponseFromTunnel(req, toolpkg.AskUserStatusSubmitted, resp.Answers))
		}
	}
}

// answerFromTunnel resolves the open questionnaire from a mobile answer. A
// stale or unknown id is ignored so it cannot answer the next questionnaire.
func (b *tui2AskUserBridge) answerFromTunnel(id, status string, answers []tunnel.AskUserAnswer) {
	sh := b.shell()
	if sh == nil || strings.TrimSpace(id) == "" {
		return
	}
	pendingID, req, ok := sh.PendingAskUser()
	if !ok || (pendingID != "" && pendingID != id) {
		return
	}
	sh.ResolveAskUserRemote(id, agentruntime.BuildAskUserResponseFromTunnel(req, status, answers))
}
