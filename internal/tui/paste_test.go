package tui

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/ggcode/internal/image"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

func setupModelForPaste() Model {
	m := NewModel(nil, nil)
	m.inputReady = true
	m.loading = false
	return m
}

func TestQQPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openQQPanel()
	m.qqPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "bot-token-abc123"})
	m = updated.(Model)

	if !strings.Contains(m.qqPanel.createInput, "bot-token-abc123") {
		t.Fatalf("expected createInput to contain pasted text, got %q", m.qqPanel.createInput)
	}
}

func TestQQPanelCreateModePasteAppends(t *testing.T) {
	m := setupModelForPaste()
	m.openQQPanel()
	m.qqPanel.createMode = true
	m.qqPanel.createInput = "prefix-"

	updated, _ := m.Update(tea.PasteMsg{Content: "suffix"})
	m = updated.(Model)

	if m.qqPanel.createInput != "prefix-suffix" {
		t.Fatalf("expected 'prefix-suffix', got %q", m.qqPanel.createInput)
	}
}

func TestQQPanelNotCreateModePasteFallsToMainInput(t *testing.T) {
	m := setupModelForPaste()
	m.openQQPanel()

	updated, _ := m.Update(tea.PasteMsg{Content: "should-go-to-main"})
	m = updated.(Model)

	if m.qqPanel.createInput != "" {
		t.Fatalf("expected empty createInput, got %q", m.qqPanel.createInput)
	}
	if !strings.Contains(m.input.Value(), "should-go-to-main") {
		t.Fatalf("expected paste to go to main input, got %q", m.input.Value())
	}
}

func TestTGPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openTGPanel()
	m.tgPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "tg-bot-token"})
	m = updated.(Model)

	if !strings.Contains(m.tgPanel.createInput, "tg-bot-token") {
		t.Fatalf("expected createInput to contain pasted text, got %q", m.tgPanel.createInput)
	}
}

func TestDiscordPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openDiscordPanel()
	m.discordPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "discord-webhook-url"})
	m = updated.(Model)

	if !strings.Contains(m.discordPanel.createInput, "discord-webhook-url") {
		t.Fatalf("expected createInput to contain pasted text, got %q", m.discordPanel.createInput)
	}
}

func TestSlackPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openSlackPanel()
	m.slackPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "slack-bot-token"})
	m = updated.(Model)

	if !strings.Contains(m.slackPanel.createInput, "slack-bot-token") {
		t.Fatalf("expected createInput to contain pasted text, got %q", m.slackPanel.createInput)
	}
}

func TestFeishuPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openFeishuPanel()
	m.feishuPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "feishu-app-secret"})
	m = updated.(Model)

	if !strings.Contains(m.feishuPanel.createInput, "feishu-app-secret") {
		t.Fatalf("expected createInput to contain pasted text, got %q", m.feishuPanel.createInput)
	}
}

func TestDingtalkPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openDingtalkPanel()
	m.dingtalkPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "dingtalk-webhook"})
	m = updated.(Model)

	if !strings.Contains(m.dingtalkPanel.createInput, "dingtalk-webhook") {
		t.Fatalf("expected createInput to contain pasted text, got %q", m.dingtalkPanel.createInput)
	}
}

func TestProviderPanelEditInputPaste(t *testing.T) {
	m := setupModelForPaste()
	m.SetConfig(&config.Config{
		Vendor:   "test",
		Endpoint: "default",
		Vendors: map[string]config.VendorConfig{
			"test": {
				Endpoints: map[string]config.EndpointConfig{
					"default": {Protocol: "openai"},
				},
			},
		},
	})
	m.openProviderPanel()

	ti := textinput.New()
	ti.Focus()
	m.providerPanel.editInput = ti
	m.providerPanel.editingField = "api_key"

	updated, _ := m.Update(tea.PasteMsg{Content: "sk-test-key-123"})
	m = updated.(Model)

	if !strings.Contains(m.providerPanel.editInput.Value(), "sk-test-key-123") {
		t.Fatalf("expected editInput to contain pasted text, got %q", m.providerPanel.editInput.Value())
	}
}

func TestProviderPanelNewVendorWizardPaste(t *testing.T) {
	m := setupModelForPaste()
	m.SetConfig(&config.Config{
		Vendor:   "test",
		Endpoint: "default",
		Vendors: map[string]config.VendorConfig{
			"test": {
				Endpoints: map[string]config.EndpointConfig{
					"default": {Protocol: "openai"},
				},
			},
		},
	})
	m.openProviderPanel()

	ti := textinput.New()
	ti.Focus()
	m.providerPanel.newVendorInput = ti
	m.providerPanel.newVendorStep = newVendorStepAPIKey

	updated, _ := m.Update(tea.PasteMsg{Content: "sk-test-key-123"})
	m = updated.(Model)

	if !strings.Contains(m.providerPanel.newVendorInput.Value(), "sk-test-key-123") {
		t.Fatalf("expected newVendorInput to contain pasted text, got %q", m.providerPanel.newVendorInput.Value())
	}
}

func TestProviderPanelNewEndpointWizardPaste(t *testing.T) {
	m := setupModelForPaste()
	m.SetConfig(&config.Config{
		Vendor:   "test",
		Endpoint: "default",
		Vendors: map[string]config.VendorConfig{
			"test": {
				Endpoints: map[string]config.EndpointConfig{
					"default": {Protocol: "openai"},
				},
			},
		},
	})
	m.openProviderPanel()

	ti := textinput.New()
	ti.Focus()
	m.providerPanel.newVendorInput = ti
	m.providerPanel.newEndpointStep = newEndpointStepAPIKey

	updated, _ := m.Update(tea.PasteMsg{Content: "sk-test-key-123"})
	m = updated.(Model)

	if !strings.Contains(m.providerPanel.newVendorInput.Value(), "sk-test-key-123") {
		t.Fatalf("expected newVendorInput to contain pasted text, got %q", m.providerPanel.newVendorInput.Value())
	}
}

func TestProviderPanelProtocolStepPasteIgnored(t *testing.T) {
	m := setupModelForPaste()
	m.SetConfig(&config.Config{
		Vendor:   "test",
		Endpoint: "default",
		Vendors: map[string]config.VendorConfig{
			"test": {
				Endpoints: map[string]config.EndpointConfig{
					"default": {Protocol: "openai"},
				},
			},
		},
	})
	m.openProviderPanel()

	m.providerPanel.newVendorStep = newVendorStepProtocol
	m.input.Focus()

	updated, _ := m.Update(tea.PasteMsg{Content: "should-not-crash"})
	m = updated.(Model)

	if !strings.Contains(m.input.Value(), "should-not-crash") {
		t.Fatalf("expected paste to fall through to main input, got %q", m.input.Value())
	}
}

func TestImpersonatePanelVersionInputPaste(t *testing.T) {
	m := setupModelForPaste()
	m.openImpersonatePanel()
	ti := textinput.New()
	ti.Focus()
	m.impersonatePanel.versionInput = ti

	updated, _ := m.Update(tea.PasteMsg{Content: "2024-01-01"})
	m = updated.(Model)

	if !strings.Contains(m.impersonatePanel.versionInput.Value(), "2024-01-01") {
		t.Fatalf("expected versionInput to contain pasted text, got %q", m.impersonatePanel.versionInput.Value())
	}
}

func TestPasteFallsToMainInput(t *testing.T) {
	m := setupModelForPaste()

	updated, _ := m.Update(tea.PasteMsg{Content: "hello world"})
	m = updated.(Model)

	if !strings.Contains(m.input.Value(), "hello world") {
		t.Fatalf("expected main input to contain pasted text, got %q", m.input.Value())
	}
}

func TestPasteAllowedWhenLoading(t *testing.T) {
	m := setupModelForPaste()
	m.loading = true

	updated, _ := m.Update(tea.PasteMsg{Content: "pasted-while-loading"})
	m = updated.(Model)

	if !strings.Contains(m.input.Value(), "pasted-while-loading") {
		t.Fatal("expected paste to be allowed during loading for interleaved messages")
	}
}

func TestPasteBlockedBeforeInputReady(t *testing.T) {
	m := NewModel(nil, nil)
	m.inputReady = false
	m.loading = false

	updated, _ := m.Update(tea.PasteMsg{Content: "should-be-ignored"})
	m = updated.(Model)

	if strings.Contains(m.input.Value(), "should-be-ignored") {
		t.Fatal("expected paste to be blocked before inputReady")
	}
}

func TestIMPanelPasteTakesPriorityOverMainInput(t *testing.T) {
	m := setupModelForPaste()
	m.openQQPanel()
	m.qqPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "bot-token"})
	m = updated.(Model)

	if !strings.Contains(m.qqPanel.createInput, "bot-token") {
		t.Fatal("expected QQ panel to receive paste")
	}

	if strings.Contains(m.input.Value(), "bot-token") {
		t.Fatal("expected main input to NOT receive paste when QQ panel is active")
	}
}

var _ im.AdapterState

func TestProviderPanelModelFilterPaste(t *testing.T) {
	m := setupModelForPaste()
	m.SetConfig(&config.Config{
		Vendor:   "test",
		Endpoint: "default",
		Vendors: map[string]config.VendorConfig{
			"test": {
				Endpoints: map[string]config.EndpointConfig{
					"default": {
						Protocol: "openai",
						Models:   []string{"gpt-4", "gpt-4o", "gpt-4o-mini"},
					},
				},
			},
		},
	})
	m.openProviderPanel()
	m.providerPanel.modelFilter.Focus()

	updated, _ := m.Update(tea.PasteMsg{Content: "gpt-4o"})
	m = updated.(Model)

	if !strings.Contains(m.providerPanel.modelFilter.Value(), "gpt-4o") {
		t.Fatalf("expected modelFilter to contain pasted text, got %q", m.providerPanel.modelFilter.Value())
	}
}

func TestModelPanelFilterPaste(t *testing.T) {
	m := setupModelForPaste()
	m.modelPanel = &modelPanelState{
		models:   []string{"gpt-4", "gpt-4o", "gpt-4o-mini"},
		selected: 0,
	}
	ti := textinput.New()
	ti.Focus()
	m.modelPanel.filter = ti

	updated, _ := m.Update(tea.PasteMsg{Content: "gpt-4o"})
	m = updated.(Model)

	if !strings.Contains(m.modelPanel.filter.Value(), "gpt-4o") {
		t.Fatalf("expected modelPanel filter to contain pasted text, got %q", m.modelPanel.filter.Value())
	}
}

func TestImpersonatePanelHeaderKeyInputPaste(t *testing.T) {
	m := setupModelForPaste()
	m.openImpersonatePanel()
	ti := textinput.New()
	ti.Focus()
	m.impersonatePanel.headerKeyInput = ti
	m.impersonatePanel.editingHeader = 0

	updated, _ := m.Update(tea.PasteMsg{Content: "Authorization"})
	m = updated.(Model)

	if !strings.Contains(m.impersonatePanel.headerKeyInput.Value(), "Authorization") {
		t.Fatalf("expected headerKeyInput to contain pasted text, got %q", m.impersonatePanel.headerKeyInput.Value())
	}
}

func TestImpersonatePanelHeaderValueInputPaste(t *testing.T) {
	m := setupModelForPaste()
	m.openImpersonatePanel()

	m.impersonatePanel.headerKeyInput = textinput.New()
	vi := textinput.New()
	vi.Focus()
	m.impersonatePanel.headerValueInput = vi
	m.impersonatePanel.editingHeader = 0

	updated, _ := m.Update(tea.PasteMsg{Content: "Bearer sk-xxx"})
	m = updated.(Model)

	if !strings.Contains(m.impersonatePanel.headerValueInput.Value(), "Bearer sk-xxx") {
		t.Fatalf("expected headerValueInput to contain pasted text, got %q", m.impersonatePanel.headerValueInput.Value())
	}
}

func TestQuestionnaireInputPaste(t *testing.T) {
	m := setupModelForPaste()
	ti := textinput.New()
	ti.Focus()
	m.pendingQuestionnaire = &questionnaireState{
		request: toolpkg.AskUserRequest{
			Questions: []toolpkg.AskUserQuestion{
				{ID: "q1", Title: "Test", Prompt: "Enter value", Kind: "text", AllowFreeform: true},
			},
		},
		input: ti,
	}

	m.pendingQuestionnaire.answers = make([]questionnaireAnswerState, 1)
	m.pendingQuestionnaire.answers[0].selected = make(map[string]struct{})

	updated, _ := m.Update(tea.PasteMsg{Content: "answer-from-clipboard"})
	m = updated.(Model)

	if !strings.Contains(m.pendingQuestionnaire.input.Value(), "answer-from-clipboard") {
		t.Fatalf("expected questionnaire input to contain pasted text, got %q", m.pendingQuestionnaire.input.Value())
	}
}

func TestQQPanelEditModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openQQPanel()
	m.qqPanel.editState = imAdapterEditState{
		mode:        imEditInput,
		adapterName: "test-qq",
		editField:   "token",
		editInput:   "old_",
	}

	updated, _ := m.Update(tea.PasteMsg{Content: "pasted-secret-value"})
	m = updated.(Model)

	if !strings.Contains(m.qqPanel.editState.editInput, "pasted-secret-value") {
		t.Fatalf("expected QQ edit input to contain pasted text, got %q", m.qqPanel.editState.editInput)
	}
	if strings.Contains(m.input.Value(), "pasted-secret-value") {
		t.Fatal("expected main input to NOT receive paste when QQ edit mode is active")
	}
}

func TestTGPanelEditModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openTGPanel()
	m.tgPanel.editState = imAdapterEditState{
		mode:        imEditInput,
		adapterName: "test-tg",
		editField:   "token",
		editInput:   "",
	}

	updated, _ := m.Update(tea.PasteMsg{Content: "123456:ABC"})
	m = updated.(Model)

	if !strings.Contains(m.tgPanel.editState.editInput, "123456:ABC") {
		t.Fatalf("expected TG edit input to contain pasted text, got %q", m.tgPanel.editState.editInput)
	}
	if strings.Contains(m.input.Value(), "123456:ABC") {
		t.Fatal("expected main input to NOT receive paste when TG edit mode is active")
	}
}

func TestMCPPanelInstallModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openMCPPanel()
	m.mcpPanel.installMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "server -t http https://example.com/mcp"})
	m = updated.(Model)

	if !strings.Contains(m.mcpPanel.installInput, "https://example.com/mcp") {
		t.Fatalf("expected MCP install input to contain pasted text, got %q", m.mcpPanel.installInput)
	}
	if strings.Contains(m.input.Value(), "https://example.com/mcp") {
		t.Fatal("expected main input to NOT receive paste when MCP install mode is active")
	}
}

func TestWechatPanelEditModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openWechatPanel()
	m.wechatPanel.editState = imAdapterEditState{
		mode:        imEditInput,
		adapterName: "test-wechat",
		editField:   "bot_token",
		editInput:   "old_",
	}

	updated, _ := m.Update(tea.PasteMsg{Content: "wechat-token"})
	m = updated.(Model)

	if !strings.Contains(m.wechatPanel.editState.editInput, "wechat-token") {
		t.Fatalf("expected WeChat edit input to contain pasted text, got %q", m.wechatPanel.editState.editInput)
	}
	if strings.Contains(m.input.Value(), "wechat-token") {
		t.Fatal("expected main input to NOT receive paste when WeChat edit mode is active")
	}
}

func TestPCPanelCreateModePaste(t *testing.T) {
	m := setupModelForPaste()
	m.openPCPanel()
	m.pcPanel.createMode = true

	updated, _ := m.Update(tea.PasteMsg{Content: "session-label"})
	m = updated.(Model)

	if !strings.Contains(m.pcPanel.createInput, "session-label") {
		t.Fatalf("expected PC panel create input to contain pasted text, got %q", m.pcPanel.createInput)
	}
	if strings.Contains(m.input.Value(), "session-label") {
		t.Fatal("expected main input to NOT receive paste when PC panel create mode is active")
	}
}

func clipboardTestImage(name string, w, h int) imageAttachedMsg {
	img := image.Image{Data: []byte{0x89, 0x50, 0x4E, 0x47}, MIME: image.MIMEPNG, Width: w, Height: h}
	return imageAttachedMsg{
		placeholder: image.Placeholder(name, img),
		img:         img,
		filename:    name,
		sourcePath:  "clipboard",
	}
}

func TestHandleClipboardPasteFallback_AttachesImage(t *testing.T) {
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) {
		return []imageAttachedMsg{clipboardTestImage("ggcode-image-cafe.png", 10, 10)}, nil
	}

	cmd := m.handleClipboardPasteFallback(tea.PasteMsg{Content: ""})
	if cmd == nil {
		t.Fatal("expected fallback command")
	}
	msg := cmd()
	attached, ok := msg.(imagesAttachedMsg)
	if !ok {
		t.Fatalf("expected imagesAttachedMsg, got %T", msg)
	}
	if len(attached.images) != 1 || attached.images[0].filename != "ggcode-image-cafe.png" {
		t.Fatalf("unexpected attachment list %+v", attached.images)
	}
}

// A multi-select copy in Finder / Photos puts several images on the clipboard;
// one Ctrl+V must attach all of them, in order, to the same submission.
func TestHandleClipboardPaste_AttachesAllClipboardImages(t *testing.T) {
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) {
		return []imageAttachedMsg{
			clipboardTestImage("ggcode-image-0001.png", 4, 4),
			clipboardTestImage("ggcode-image-0002.png", 5, 5),
			clipboardTestImage("ggcode-image-0003.png", 6, 6),
		}, nil
	}

	cmd := m.handleClipboardPaste()
	if cmd == nil {
		t.Fatal("expected paste command")
	}
	msg := cmd()
	attached, ok := msg.(imagesAttachedMsg)
	if !ok {
		t.Fatalf("expected imagesAttachedMsg, got %T", msg)
	}
	if len(attached.images) != 3 {
		t.Fatalf("expected 3 attached images, got %d", len(attached.images))
	}

	updated, _ := m.Update(msg)
	m = updated.(Model)
	if len(m.pendingImages) != 3 {
		t.Fatalf("expected 3 pending images after Update, got %d", len(m.pendingImages))
	}
	for i, want := range []string{"ggcode-image-0001.png", "ggcode-image-0002.png", "ggcode-image-0003.png"} {
		if m.pendingImages[i].filename != want {
			t.Fatalf("pending image %d = %q, want %q", i, m.pendingImages[i].filename, want)
		}
	}
}

func TestHandleClipboardPasteFallback_FallsBackToText(t *testing.T) {
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) {
		return nil, image.ErrClipboardImageUnavailable
	}

	cmd := m.handleClipboardPasteFallback(tea.PasteMsg{Content: "hello from clipboard"})
	if cmd == nil {
		t.Fatal("expected fallback command")
	}
	msg := cmd()
	fallback, ok := msg.(textPasteMsg)
	if !ok {
		t.Fatalf("expected textPasteMsg, got %T", msg)
	}
	if fallback.Content != "hello from clipboard" {
		t.Fatalf("expected text content preserved, got %q", fallback.Content)
	}
}

func TestHandleClipboardPasteFallback_EmptyResultFallsBackToText(t *testing.T) {
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) { return nil, nil }

	cmd := m.handleClipboardPasteFallback(tea.PasteMsg{Content: "hello from clipboard"})
	if cmd == nil {
		t.Fatal("expected fallback command")
	}
	msg := cmd()
	fallback, ok := msg.(textPasteMsg)
	if !ok {
		t.Fatalf("expected textPasteMsg for an empty image list, got %T", msg)
	}
	if fallback.Content != "hello from clipboard" {
		t.Fatalf("expected text content preserved, got %q", fallback.Content)
	}
}

func TestHandleClipboardPasteFallback_SaveErrorFallsBackToText(t *testing.T) {
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) {
		return nil, fmt.Errorf("writing attached image: disk full")
	}

	cmd := m.handleClipboardPasteFallback(tea.PasteMsg{Content: "hello from clipboard"})
	if cmd == nil {
		t.Fatal("expected fallback command")
	}
	msg := cmd()
	fallback, ok := msg.(textPasteMsg)
	if !ok {
		t.Fatalf("expected textPasteMsg on save error with text content, got %T", msg)
	}
	if fallback.Content != "hello from clipboard" {
		t.Fatalf("expected text content preserved, got %q", fallback.Content)
	}
}

func TestHandleClipboardPasteFallback_SaveErrorEmptyContentNotifies(t *testing.T) {
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) {
		return nil, fmt.Errorf("writing attached image: disk full")
	}

	cmd := m.handleClipboardPasteFallback(tea.PasteMsg{Content: ""})
	if cmd == nil {
		t.Fatal("expected fallback command")
	}
	msg := cmd()
	notify, ok := msg.(systemNotifyMsg)
	if !ok {
		t.Fatalf("expected systemNotifyMsg on save error with empty content, got %T", msg)
	}
	if notify.Text == "" {
		t.Fatal("expected non-empty notify text")
	}
}

func TestHandleClipboardPaste_NoImageNotifiesOnNonWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows branch has its own message")
	}
	m := setupModelForPaste()
	m.clipboardLoader = func() ([]imageAttachedMsg, error) {
		return nil, image.ErrClipboardImageUnavailable
	}

	cmd := m.handleClipboardPaste()
	if cmd == nil {
		t.Fatal("expected paste command")
	}
	msg := cmd()
	notify, ok := msg.(systemNotifyMsg)
	if !ok {
		t.Fatalf("expected systemNotifyMsg instead of silent nil, got %T", msg)
	}
	if notify.Text == "" {
		t.Fatal("expected non-empty notify text")
	}
}

func TestTextPasteMsgHandledByUpdate(t *testing.T) {
	m := setupModelForPaste()

	updated, _ := m.Update(textPasteMsg{Content: "pasted text fallback"})
	m = updated.(Model)

	if !strings.Contains(m.input.Value(), "pasted text fallback") {
		t.Fatalf("expected main input to contain text paste fallback, got %q", m.input.Value())
	}
}
