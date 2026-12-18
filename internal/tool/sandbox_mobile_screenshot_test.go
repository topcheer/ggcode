package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
)

// Regression: send_file_to_mobile (arbitrary file read handed to the phone)
// and screenshot output_path/raw_output_path (arbitrary file write) were
// registered bare in builtin.go and ignored the workspace sandbox policy.

type recordingMobileSender struct {
	calls []string
}

func (s *recordingMobileSender) SendFileToMobile(_ context.Context, path, _ string) (MobileFileSendResult, error) {
	s.calls = append(s.calls, path)
	return MobileFileSendResult{Filename: filepath.Base(path), Mime: "text/plain", Size: 1, Chunks: 1}, nil
}

func TestSendFileToMobile_SandboxGatesPath(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(filepath.Dir(dir), "sandbox-probe-secret.txt")
	if err := os.WriteFile(outside, []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("nil checker fails open", func(t *testing.T) {
		sender := &recordingMobileSender{}
		tool := MobileFileTool{Sender: sender}
		if res, _ := tool.Execute(context.Background(), jsonArgs(t, map[string]any{"path": outside})); res.IsError {
			t.Fatalf("nil checker must fail open, got %q", res.Content)
		}
		if len(sender.calls) != 1 {
			t.Fatalf("sender calls=%d, want 1", len(sender.calls))
		}
	})

	t.Run("policy denies outside, allows inside", func(t *testing.T) {
		sender := &recordingMobileSender{}
		// AllowedPathForTool enforces the path sandbox in plan mode.
		policy := permission.NewConfigPolicyWithMode(nil, []string{dir}, permission.PlanMode)
		tool := MobileFileTool{Sender: sender, SandboxCheck: func(p string) bool {
			return policy.AllowedPathForTool("send_file_to_mobile", p)
		}}
		res, _ := tool.Execute(context.Background(), jsonArgs(t, map[string]any{"path": outside}))
		if !res.IsError || !strings.Contains(res.Content, "workspace sandbox") || !strings.Contains(res.Content, outside) {
			t.Errorf("outside path must be denied by sandbox, got isErr=%v %q", res.IsError, res.Content)
		}
		if len(sender.calls) != 0 {
			t.Errorf("denied path must not reach the sender, calls=%v", sender.calls)
		}
		res, _ = tool.Execute(context.Background(), jsonArgs(t, map[string]any{"path": "notes.txt"}))
		if res.IsError {
			t.Fatalf("in-workspace path must pass: %q", res.Content)
		}
		if len(sender.calls) != 1 || sender.calls[0] != "notes.txt" {
			t.Errorf("in-workspace path must be sent, calls=%v", sender.calls)
		}
	})
}

// End-to-end through RegisterBuiltinTools: both tools must come out of the
// registry with the policy wired in, and deny out-of-sandbox paths.
func TestBuiltinRegistryWiresSandboxIntoMobileAndScreenshot(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	reg := NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, []string{dir}, permission.PlanMode)
	if err := RegisterBuiltinTools(reg, policy, dir, nil, nil); err != nil {
		t.Fatal(err)
	}

	outside := filepath.Join(filepath.Dir(dir), "sandbox-probe-outside.txt")

	mf, ok := reg.Get("send_file_to_mobile")
	if !ok {
		t.Fatal("send_file_to_mobile not registered")
	}
	mobile, ok := mf.(MobileFileTool)
	if !ok {
		t.Fatalf("send_file_to_mobile is %T, want MobileFileTool", mf)
	}
	if mobile.SandboxCheck == nil {
		t.Fatal("send_file_to_mobile registered without a sandbox checker")
	}
	sender := &recordingMobileSender{}
	mobile.Sender = sender
	res, _ := mobile.Execute(context.Background(), jsonArgs(t, map[string]any{"path": outside}))
	if !res.IsError || !strings.Contains(res.Content, "workspace sandbox") {
		t.Errorf("registered send_file_to_mobile must deny out-of-sandbox path, got isErr=%v %q", res.IsError, res.Content)
	}
	if len(sender.calls) != 0 {
		t.Errorf("denied path must not reach the sender, calls=%v", sender.calls)
	}

	st, ok := reg.Get("screenshot")
	if !ok {
		t.Fatal("screenshot not registered")
	}
	shot, ok := st.(ScreenshotTool)
	if !ok {
		t.Fatalf("screenshot is %T, want ScreenshotTool", st)
	}
	if shot.SandboxCheck == nil {
		t.Fatal("screenshot registered without a sandbox checker")
	}
	// The denial happens before any capture is attempted.
	res, _ = st.Execute(context.Background(), json.RawMessage(`{"action":"capture","output_path":`+jsonString(outside)+`}`))
	if !res.IsError || !strings.Contains(res.Content, "workspace sandbox") || !strings.Contains(res.Content, outside) {
		t.Errorf("registered screenshot must deny out-of-sandbox output_path, got isErr=%v %q", res.IsError, res.Content)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("denied output_path must not be written")
	}
	// In-workspace paths pass the gate (pure check; no screen capture needed).
	if _, blocked := shot.checkOutputPaths(screenshotParams{OutputPath: filepath.Join(dir, "shot.png"), RawOutputPath: "raw.png"}); blocked {
		t.Error("in-workspace output paths must pass the sandbox gate")
	}
	if _, blocked := shot.checkOutputPaths(screenshotParams{}); blocked {
		t.Error("no output paths must pass")
	}
}

func TestScreenshotTool_SandboxCheckers(t *testing.T) {
	deny := ScreenshotTool{SandboxCheck: func(string) bool { return false }}
	if _, blocked := deny.checkOutputPaths(screenshotParams{OutputPath: "/etc/hostconfig"}); !blocked {
		t.Error("deny-all checker must block output_path")
	}
	if _, blocked := deny.checkOutputPaths(screenshotParams{RawOutputPath: "/etc/hostconfig"}); !blocked {
		t.Error("deny-all checker must block raw_output_path")
	}
	allow := ScreenshotTool{SandboxCheck: func(string) bool { return true }}
	if _, blocked := allow.checkOutputPaths(screenshotParams{OutputPath: "/anywhere.png"}); blocked {
		t.Error("allow-all checker must pass")
	}
	bare := ScreenshotTool{}
	if _, blocked := bare.checkOutputPaths(screenshotParams{OutputPath: "/anywhere.png"}); blocked {
		t.Error("nil checker must fail open")
	}
}
