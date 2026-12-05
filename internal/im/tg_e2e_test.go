//go:build integration_service

package im

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
	"runtime"
)

func findTGAdapterConfig(t *testing.T, cfg *config.Config) (string, config.IMAdapterConfig, bool) {
	t.Helper()
	for name, adapter := range cfg.IM.Adapters {
		if adapter.Platform == "telegram" && adapter.Enabled {
			return name, adapter, true
		}
	}
	return "", config.IMAdapterConfig{}, false
}

func TestE2ETGBotGetMe(t *testing.T) {
	if os.Getenv("GGCODE_E2E") == "" {
		t.Skip("GGCODE_E2E not set, skipping")
	}

	cfg := loadE2EConfig(t)
	if cfg == nil {
		t.Skip("config not found")
	}

	adapterName, adapterCfg, found := findTGAdapterConfig(t, cfg)
	if !found {
		t.Skip("no enabled Telegram adapter")
	}

	adapter, err := newTGAdapter(adapterName, cfg.IM, adapterCfg, nil)
	if err != nil {
		t.Fatalf("create TG adapter: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	result, err := adapter.getMe(ctx)
	if err != nil {
		t.Fatalf("getMe: %v", err)
	}

	username := ""
	if sub, ok := result["result"].(map[string]any); ok {
		username, _ = sub["username"].(string)
	}
	if username == "" {

		username, _ = result["username"].(string)
	}
	if username == "" {
		t.Errorf("getMe returned no username: %v", result)
	}
	t.Logf("Bot @%s connected (adapter=%s, apiBase=%s)", username, adapterName, adapter.apiBase)
}

func TestE2ETGSendTextMessages(t *testing.T) {
	if os.Getenv("GGCODE_E2E") == "" {
		t.Skip("GGCODE_E2E not set, skipping")
	}

	cfg := loadE2EConfig(t)
	if cfg == nil {
		t.Skip("config not found")
	}

	adapterName, adapterCfg, found := findTGAdapterConfig(t, cfg)
	if !found {
		t.Skip("no enabled Telegram adapter")
	}

	adapter, err := newTGAdapter(adapterName, cfg.IM, adapterCfg, nil)
	if err != nil {
		t.Fatalf("create TG adapter: %v", err)
	}

	chatID := os.Getenv("GGCODE_E2E_TG_CHAT_ID")
	if chatID == "" {
		t.Skip("GGCODE_E2E_TG_CHAT_ID not set (set to a Telegram chat ID to send test messages to)")
	}

	adapter.mu.Lock()
	adapter.connected = true
	adapter.mu.Unlock()

	ctx := context.Background()

	if _, err := adapter.getMe(ctx); err != nil {
		t.Fatalf("getMe failed: %v", err)
	}

	scenarios := []struct {
		name    string
		content string
	}{
		{
			name:    "01_plain_text",
			content: "E2E 测试 #1：纯文本消息",
		},
		{
			name:    "02_multiline",
			content: "E2E 测试 #2：多行消息\n第二行\n第三行\n完成。",
		},
		{
			name:    "03_code_block",
			content: "E2E 测试 #3：代码块\n\n```go\nfunc main() {\n    fmt.Println(\"hello\")\n}\n```\n\n结束。",
		},
		{
			name:    "04_emoji_unicode",
			content: "E2E 测试 #4：Emoji ✅🎉🚀💡 你好世界 こんにちは",
		},
		{
			name:    "05_long_text",
			content: "E2E 测试 #5：长文本消息。" + strings.Repeat("这是重复内容。", 50),
		},
	}

	passed := 0
	failed := 0
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			binding := ChannelBinding{
				ChannelID: chatID,
				Adapter:   adapterName,
			}

			sendErr := adapter.Send(ctx, binding, OutboundEvent{
				Kind: OutboundEventText,
				Text: sc.content,
			})
			if sendErr != nil {
				t.Errorf("Send failed: %v", sendErr)
				failed++
				return
			}
			passed++
			t.Logf("Sent OK (%d bytes)", len(sc.content))

			time.Sleep(2 * time.Second)
		})
	}

	t.Logf("\n=== TG E2E Results: %d/%d passed, %d failed ===", passed, len(scenarios), failed)
	if failed > 0 {
		t.Errorf("%d scenarios failed", failed)
	}
}

func TestE2ETGSendStatusAndApproval(t *testing.T) {
	if os.Getenv("GGCODE_E2E") == "" {
		t.Skip("GGCODE_E2E not set, skipping")
	}

	cfg := loadE2EConfig(t)
	if cfg == nil {
		t.Skip("config not found")
	}

	adapterName, adapterCfg, found := findTGAdapterConfig(t, cfg)
	if !found {
		t.Skip("no enabled Telegram adapter")
	}

	adapter, err := newTGAdapter(adapterName, cfg.IM, adapterCfg, nil)
	if err != nil {
		t.Fatalf("create TG adapter: %v", err)
	}

	chatID := os.Getenv("GGCODE_E2E_TG_CHAT_ID")
	if chatID == "" {
		t.Skip("GGCODE_E2E_TG_CHAT_ID not set")
	}

	adapter.mu.Lock()
	adapter.connected = true
	adapter.mu.Unlock()

	ctx := context.Background()

	scenarios := []struct {
		name  string
		event OutboundEvent
	}{
		{
			name:  "status_thinking",
			event: OutboundEvent{Kind: OutboundEventStatus, Status: "🤔 正在思考..."},
		},
		{
			name:  "status_working",
			event: OutboundEvent{Kind: OutboundEventStatus, Status: "⚡ 正在执行 bash 命令..."},
		},
		{
			name: "approval_request",
			event: OutboundEvent{
				Kind: OutboundEventApprovalRequest,
				Approval: &ApprovalRequest{
					ID:       "appr-001",
					ToolName: "bash",
					Input:    "rm -rf /tmp/test",
				},
			},
		},
		{
			name: "approval_result",
			event: OutboundEvent{
				Kind: OutboundEventApprovalResult,
				Result: &ApprovalResult{
					Decision:    1,
					RespondedBy: "test-user",
				},
			},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			binding := ChannelBinding{
				ChannelID: chatID,
				Adapter:   adapterName,
			}

			sendErr := adapter.Send(ctx, binding, sc.event)
			if sendErr != nil {
				t.Errorf("Send failed: %v", sendErr)
				return
			}
			t.Logf("Sent OK: %s", sc.name)
			time.Sleep(2 * time.Second)
		})
	}
}

func TestE2ETGSendSplitMessage(t *testing.T) {
	if os.Getenv("GGCODE_E2E") == "" {
		t.Skip("GGCODE_E2E not set, skipping")
	}

	cfg := loadE2EConfig(t)
	if cfg == nil {
		t.Skip("config not found")
	}

	adapterName, adapterCfg, found := findTGAdapterConfig(t, cfg)
	if !found {
		t.Skip("no enabled Telegram adapter")
	}

	adapter, err := newTGAdapter(adapterName, cfg.IM, adapterCfg, nil)
	if err != nil {
		t.Fatalf("create TG adapter: %v", err)
	}

	chatID := os.Getenv("GGCODE_E2E_TG_CHAT_ID")
	if chatID == "" {
		t.Skip("GGCODE_E2E_TG_CHAT_ID not set")
	}

	adapter.mu.Lock()
	adapter.connected = true
	adapter.mu.Unlock()

	ctx := context.Background()

	longText := fmt.Sprintf("E2E 测试：长消息分割（共 %d 字符）\n\n", 5000)
	for i := 1; i <= 100; i++ {
		longText += fmt.Sprintf("第 %d 行：这是一段很长的消息内容，用于测试 Telegram 消息分割功能是否正常工作。\n", i)
	}
	t.Logf("Message length: %d chars", len(longText))

	binding := ChannelBinding{
		ChannelID: chatID,
		Adapter:   adapterName,
	}

	sendErr := adapter.Send(ctx, binding, OutboundEvent{
		Kind: OutboundEventText,
		Text: longText,
	})
	if sendErr != nil {
		t.Fatalf("Send long message failed: %v", sendErr)
	}
	t.Log("Long message split and sent OK")
}

func TestE2ETGBotWithCustomAPIRoot(t *testing.T) {
	if os.Getenv("GGCODE_E2E") == "" {
		t.Skip("GGCODE_E2E not set, skipping")
	}

	cfg := loadE2EConfig(t)
	if cfg == nil {
		t.Skip("config not found")
	}

	adapterName, adapterCfg, found := findTGAdapterConfig(t, cfg)
	if !found {
		t.Skip("no enabled Telegram adapter")
	}

	adapter, err := newTGAdapter(adapterName, cfg.IM, adapterCfg, nil)
	if err != nil {
		t.Fatalf("create TG adapter: %v", err)
	}

	t.Logf("API base: %s (default: %s)", adapter.apiBase, tgDefaultAPIBase)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	result, err := adapter.getMe(ctx)
	if err != nil {
		t.Fatalf("getMe with apiBase=%s: %v", adapter.apiBase, err)
	}

	username := ""
	if sub, ok := result["result"].(map[string]any); ok {
		username, _ = sub["username"].(string)
	}
	t.Logf("Bot @%s reachable via %s", username, adapter.apiBase)
}

const tgTestPngBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8/5+hHgAHggJ/PchI7wAAAABJRU5ErkJggg=="

func tgSetupAdapter(t *testing.T) (*tgAdapter, string, string) {
	t.Helper()
	if os.Getenv("GGCODE_E2E") == "" {
		t.Skip("GGCODE_E2E not set, skipping")
	}

	cfg := loadE2EConfig(t)
	if cfg == nil {
		t.Skip("config not found")
	}

	adapterName, adapterCfg, found := findTGAdapterConfig(t, cfg)
	if !found {
		t.Skip("no enabled Telegram adapter")
	}

	adapter, err := newTGAdapter(adapterName, cfg.IM, adapterCfg, nil)
	if err != nil {
		t.Fatalf("create TG adapter: %v", err)
	}

	chatID := os.Getenv("GGCODE_E2E_TG_CHAT_ID")
	if chatID == "" {
		t.Skip("GGCODE_E2E_TG_CHAT_ID not set")
	}

	adapter.mu.Lock()
	adapter.connected = true
	adapter.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := adapter.getMe(ctx); err != nil {
		t.Fatalf("getMe: %v", err)
	}

	return adapter, adapterName, chatID
}

func TestE2ETGSendDataUrlImage(t *testing.T) {
	adapter, adapterName, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	content := fmt.Sprintf("E2E 图片测试 #1：data URL 图片\n\n![test](data:image/png;base64,%s)\n\n图片已发送。", tgTestPngBase64)

	binding := ChannelBinding{ChannelID: chatID, Adapter: adapterName}
	if err := adapter.Send(ctx, binding, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("Send data URL image: %v", err)
	}
	t.Log("Data URL image sent OK")
}

func TestE2ETGSendTextWithMultipleImages(t *testing.T) {
	adapter, adapterName, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	content := fmt.Sprintf("E2E 图片测试 #2：多张图片\n\n![img1](data:image/png;base64,%s)\n\n![img2](data:image/png;base64,%s)\n\n两张图片发送完毕。", tgTestPngBase64, tgTestPngBase64)

	binding := ChannelBinding{ChannelID: chatID, Adapter: adapterName}
	if err := adapter.Send(ctx, binding, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("Send multiple images: %v", err)
	}
	t.Log("Multiple images sent OK")
}

func TestE2ETGSendImagePlusText(t *testing.T) {
	adapter, adapterName, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	content := fmt.Sprintf("E2E 图片测试 #3：图片+文字\n\n分析结果：数据呈上升趋势。\n\n![chart](data:image/png;base64,%s)\n\n以上是分析图表，请查看。", tgTestPngBase64)

	binding := ChannelBinding{ChannelID: chatID, Adapter: adapterName}
	if err := adapter.Send(ctx, binding, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("Send image+text: %v", err)
	}
	t.Log("Image + text sent OK")
}

func TestE2ETGSendPhotoByUpload(t *testing.T) {
	adapter, _, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	pngData, err := base64.StdEncoding.DecodeString(tgTestPngBase64)
	if err != nil {
		t.Fatalf("decode test PNG: %v", err)
	}

	if err := adapter.sendPhotoByUpload(ctx, chatID, pngData, "test_image.png", "E2E 测试：直接上传图片", ""); err != nil {
		t.Fatalf("sendPhotoByUpload: %v", err)
	}
	t.Log("Photo upload sent OK")
}

func TestE2ETGSendPhotoByURL(t *testing.T) {
	adapter, _, chatID := tgSetupAdapter(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	imageURL := "https://httpbin.org/image/png"
	if err := adapter.sendPhotoByURL(ctx, chatID, imageURL, "E2E 测试：URL 图片", ""); err != nil {
		t.Fatalf("sendPhotoByURL: %v", err)
	}
	t.Log("Photo by URL sent OK")
}

func TestE2ETGSendLocalFileImage(t *testing.T) {
	adapter, adapterName, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	tmpDir := t.TempDir()
	pngPath := filepath.Join(tmpDir, "local_test.png")
	pngData, _ := base64.StdEncoding.DecodeString(tgTestPngBase64)
	if err := os.WriteFile(pngPath, pngData, 0o644); err != nil {
		t.Fatalf("write temp PNG: %v", err)
	}

	content := fmt.Sprintf("E2E 图片测试 #4：本地文件图片\n\n![local](%s)\n\n本地文件图片已发送。", pngPath)

	binding := ChannelBinding{ChannelID: chatID, Adapter: adapterName}
	if err := adapter.Send(ctx, binding, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("Send local file image: %v", err)
	}
	t.Logf("Local file image sent OK (path=%s)", pngPath)
}

func TestE2ETGSendMixedContent(t *testing.T) {
	adapter, adapterName, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	content := fmt.Sprintf("E2E 图片测试 #5：混合内容\n\n1. 纯文本段落\n2. 代码: `x = 42`\n3. 图片:\n\n![first](data:image/png;base64,%s)\n\n4. 另一张图片:\n\n![second](data:image/png;base64,%s)\n\n✅ 所有内容测试完成！", tgTestPngBase64, tgTestPngBase64)

	binding := ChannelBinding{ChannelID: chatID, Adapter: adapterName}
	if err := adapter.Send(ctx, binding, OutboundEvent{Kind: OutboundEventText, Text: content}); err != nil {
		t.Fatalf("Send mixed content: %v", err)
	}
	t.Log("Mixed content sent OK")
}

func TestE2ETGSend10ImageScenarios(t *testing.T) {
	adapter, adapterName, chatID := tgSetupAdapter(t)
	ctx := context.Background()

	scenarios := []struct {
		name    string
		content string
	}{
		{
			name:    "01_plain_text",
			content: "TG E2E 测试 #1：纯文本消息（无图片）",
		},
		{
			name:    "02_data_url_image",
			content: fmt.Sprintf("TG E2E 测试 #2：data URL 图片\n\n![test](data:image/png;base64,%s)\n\n完成。", tgTestPngBase64),
		},
		{
			name:    "03_multiline_text",
			content: "TG E2E 测试 #3：多行文本\n第二行内容\n第三行内容\n完成。",
		},
		{
			name:    "04_text_with_code_block",
			content: "TG E2E 测试 #4：包含代码块\n\n```go\nfunc main() {\n    fmt.Println(\"hello\")\n}\n```\n\n代码结束。",
		},
		{
			name:    "05_image_plus_text",
			content: fmt.Sprintf("TG E2E 测试 #5：图片+文字\n分析结果如下：\n\n![chart](data:image/png;base64,%s)\n\n以上是分析图表。", tgTestPngBase64),
		},
		{
			name:    "06_chinese_special_chars",
			content: "TG E2E 测试 #6：中文特殊字符 ~!@#$%%^&*()_+-={}[]|\\:\";'<>?,./",
		},
		{
			name:    "07_long_text",
			content: "TG E2E 测试 #7：长文本消息。" + strings.Repeat(" 重复内容。", 20),
		},
		{
			name:    "08_emoji_unicode",
			content: "TG E2E 测试 #8：Emoji ✅🎉🚀💡 你好世界 こんにちは 안녕하세요",
		},
		{
			name:    "09_multiple_images",
			content: fmt.Sprintf("TG E2E 测试 #9：多张图片\n\n![img1](data:image/png;base64,%s)\n\n![img2](data:image/png;base64,%s)\n\n两张图。", tgTestPngBase64, tgTestPngBase64),
		},
		{
			name:    "10_mixed_content",
			content: fmt.Sprintf("TG E2E 测试 #10：混合内容\n\n1. 纯文本\n2. 代码: `x = 42`\n3. 图片:\n\n![final](data:image/png;base64,%s)\n\n✅ 完成！", tgTestPngBase64),
		},
	}

	passed := 0
	failed := 0
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			binding := ChannelBinding{ChannelID: chatID, Adapter: adapterName}

			if err := adapter.Send(ctx, binding, OutboundEvent{Kind: OutboundEventText, Text: sc.content}); err != nil {
				t.Errorf("Send failed: %v", err)
				failed++
				return
			}
			passed++
			t.Logf("Sent OK (%d bytes)", len(sc.content))
			time.Sleep(2 * time.Second)
		})
	}

	t.Logf("\n=== TG E2E 10 Scenarios: %d/%d passed, %d failed ===", passed, len(scenarios), failed)
	if failed > 0 {
		t.Errorf("%d scenarios failed", failed)
	}
}
