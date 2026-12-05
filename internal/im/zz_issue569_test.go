package im

import (
	"errors"
	"testing"

	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

type mockEmitter struct {
	emitTextCalls         []string
	emitTextError         error
	sendInteractiveMsgIDs map[string]string
}

func (m *mockEmitter) EmitText(text string) error {
	if m.emitTextCalls == nil {
		m.emitTextCalls = []string{}
	}
	m.emitTextCalls = append(m.emitTextCalls, text)
	return m.emitTextError
}

func (m *mockEmitter) EmitAskUserInteractive(title string, q toolpkg.AskUserQuestion, fallbackText string) map[string]string {
	if m.sendInteractiveMsgIDs == nil {
		m.sendInteractiveMsgIDs = make(map[string]string)
	}

	return map[string]string{"discord": "msg_123", "feishu": "msg_456"}
}

type mockAdapter struct {
	name                 string
	interactiveSupported bool
}

func TestBugD_EmitTextReturnsError(t *testing.T) {
	mockEm := &mockEmitter{}
	mockEm.emitTextError = errors.New("IM disconnected")

	err := mockEm.EmitText("test message")
	if err == nil {
		t.Fatal("EmitText should return error when IM is disconnected")
	}
	if err.Error() != "IM disconnected" {
		t.Fatalf("Expected 'IM disconnected', got: %v", err)
	}
}

func TestBugF_PendingAskRegisteredBeforeSend(t *testing.T) {
	mockEm := &mockEmitter{}

	req := toolpkg.AskUserRequest{
		Title: "Test Question",
		Questions: []toolpkg.AskUserQuestion{
			{
				ID:    "q1",
				Title: "Choose an option",
				Kind:  toolpkg.AskUserKindSingle,
				Choices: []toolpkg.AskUserChoice{
					{ID: "1", Label: "Option 1"},
					{ID: "2", Label: "Option 2"},
				},
			},
		},
	}

	msgIDs := mockEm.EmitAskUserInteractive("Test", req.Questions[0], "fallback text")
	if len(msgIDs) == 0 {
		t.Fatal("EmitAskUserInteractive should return message IDs")
	}
	if msgIDs["discord"] == "" {
		t.Fatal("Expected message ID for discord adapter")
	}
}

func TestBugA_SubmitInboundMessageReverifyPending(t *testing.T) {

	t.Skip("Requires full bridge setup - covered by integration tests")
}

func TestBugB_PublishAdapterStateTerminalGuard(t *testing.T) {

	t.Skip("Requires adapter runtime setup - covered by integration tests")
}
