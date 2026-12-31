package tool

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

func TestClipboardTool_NameAndSchema(t *testing.T) {
	tool := ClipboardTool{}
	if tool.Name() != "clipboard" {
		t.Errorf("Name() = %q, want %q", tool.Name(), "clipboard")
	}
	if tool.Description() == "" {
		t.Error("Description() should not be empty")
	}
	params := tool.Parameters()
	var schema map[string]any
	if err := json.Unmarshal(params, &schema); err != nil {
		t.Fatalf("Parameters() is not valid JSON: %v", err)
	}
	if schema["type"] != "object" {
		t.Errorf("schema type = %v, want object", schema["type"])
	}
}

func TestClipboardTool_InvalidAction(t *testing.T) {
	tool := ClipboardTool{}
	input, _ := json.Marshal(map[string]string{
		"action":      "delete",
		"description": "test",
	})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error for invalid action")
	}
	if !strings.Contains(res.Content, "unknown action") {
		t.Errorf("error should mention unknown action, got: %s", res.Content)
	}
}

func TestClipboardTool_WriteMissingText(t *testing.T) {
	tool := ClipboardTool{}
	input, _ := json.Marshal(map[string]string{
		"action":      "write",
		"description": "test",
	})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error for write without text")
	}
	if !strings.Contains(res.Content, "requires non-empty") {
		t.Errorf("error should mention missing text, got: %s", res.Content)
	}
}

func TestClipboardTool_WriteTooLarge(t *testing.T) {
	tool := ClipboardTool{}
	input, _ := json.Marshal(map[string]string{
		"action":      "write",
		"text":        strings.Repeat("x", clipboardMaxChars+1),
		"description": "test",
	})
	res, err := tool.Execute(context.Background(), input)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error for oversized text")
	}
	if !strings.Contains(res.Content, "exceeds maximum") {
		t.Errorf("error should mention size limit, got: %s", res.Content)
	}
}

func TestClipboardTool_InvalidJSON(t *testing.T) {
	tool := ClipboardTool{}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{bad json`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !res.IsError {
		t.Error("expected error for invalid JSON")
	}
}

// The read/write helpers pick a platform command (pbpaste/pbcopy, xclip/xsel,
// wl-copy) or report that none is installed. Either way the (cmd, err) pair
// must agree: a nil cmd with a nil error would make Execute start a nil
// *exec.Cmd. Cannot assert which helper wins - that depends on the host - so
// the contract is the consistency, on every platform.
func TestClipboardCmdsResolveConsistently(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name  string
		build func(context.Context) (*exec.Cmd, error)
	}{
		{"read", clipboardReadCmd},
		{"write", clipboardWriteCmd},
	} {
		cmd, err := c.build(ctx)
		if (cmd == nil) != (err != nil) {
			t.Errorf("%s: cmd=%v err=%v, want both nil or both set", c.name, cmd, err)
			continue
		}
		if cmd != nil && cmd.Path == "" {
			t.Errorf("%s: resolved command has an empty Path", c.name)
		}
	}
}
