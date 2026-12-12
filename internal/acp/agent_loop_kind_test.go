package acp

import (
	"testing"

	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/tool"
)

func TestToolKindCoversRealWriteTools(t *testing.T) {
	// "write" is not a ToolKind the ACP schema knows: with it, a standard
	// client rejects the whole tool_call update and the call never shows up.
	cases := map[string]string{
		"write_file":      "edit",
		"edit_file":       "edit",
		"multi_edit_file": "edit",
		"batch_replace":   "edit",
		"diff_apply":      "edit",
		"read_file":       "read",
		"grep":            "search",
		"run_command":     "execute",
		"git_commit":      "execute",
	}
	for name, want := range cases {
		if got := toolKind(name); got != want {
			t.Errorf("toolKind(%q) = %q, want %q", name, got, want)
		}
	}
}

// TestToolKindOnlySchemaValues pins the ToolKind union of the ACP schema and
// checks every built-in tool against it, including ones registered later.
func TestToolKindOnlySchemaValues(t *testing.T) {
	valid := map[string]bool{
		"read": true, "edit": true, "delete": true, "move": true, "search": true,
		"execute": true, "think": true, "fetch": true, "switch_mode": true, "other": true,
	}
	registry := tool.NewRegistry()
	policy := permission.NewConfigPolicyWithMode(nil, nil, permission.AutoMode)
	if err := tool.RegisterBuiltinTools(registry, policy, t.TempDir(), nil, nil); err != nil {
		t.Fatalf("register builtin tools: %v", err)
	}
	for _, name := range registry.ToolNames() {
		if got := toolKind(name); !valid[got] {
			t.Errorf("toolKind(%q) = %q, which is outside the ACP ToolKind union", name, got)
		}
	}
	for _, value := range toolKindTable {
		if !valid[value] {
			t.Errorf("toolKindTable has a value outside the ACP ToolKind union: %q", value)
		}
	}
	if got := toolKind("switch_mode"); got != "switch_mode" {
		t.Errorf("toolKind(switch_mode) = %q, want switch_mode", got)
	}
}

func TestProviderToACPMessagePreservesImageBlocks(t *testing.T) {
	msgs := []provider.Message{{
		Role: "user",
		Content: []provider.ContentBlock{
			provider.TextBlock("look at this"),
			provider.ImageBlock("image/png", "aGVsbG8="),
		},
	}}

	acpMsgs := providerToACPMessage(msgs)
	if len(acpMsgs) != 1 || len(acpMsgs[0].Content) != 2 {
		t.Fatalf("unexpected message shape: %+v", acpMsgs)
	}
	img := acpMsgs[0].Content[1]
	if img.Type != "image" {
		t.Fatalf("block 1 type = %q, want image", img.Type)
	}
	if img.ImageMIME != "image/png" || img.ImageData != "aGVsbG8=" {
		t.Fatalf("image fields lost in conversion: MIME=%q data=%q", img.ImageMIME, img.ImageData)
	}

	back := acpToProviderContent(acpMsgs[0].Content)
	if len(back) != 2 {
		t.Fatalf("roundtrip dropped blocks: %+v", back)
	}
	if back[1].ImageMIME != "image/png" || back[1].ImageData != "aGVsbG8=" {
		t.Fatalf("image fields lost in roundtrip: %+v", back[1])
	}
}
