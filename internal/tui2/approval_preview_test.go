package tui2

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

func TestApprovalPreviewEditFileDiffAndWriteFile(t *testing.T) {
	label, preview, ok := approvalPreview("edit_file", `{"file_path":"demo.go","old_text":"old line\n","new_text":"new line\n"}`)
	if !ok || label != "demo.go" || !strings.Contains(preview, "- old line") || !strings.Contains(preview, "+ new line") {
		t.Fatalf("edit preview = %q %q ok=%v", label, preview, ok)
	}
	label, preview, ok = approvalPreview("write_file", `{"path":"new.txt","content":"hello\nworld\n"}`)
	if !ok || label != "new.txt" || !strings.Contains(preview, "+ hello") || !strings.Contains(preview, "+ world") {
		t.Fatalf("write preview = %q %q ok=%v", label, preview, ok)
	}
	if _, _, ok := approvalPreview("bash", `{"command":"ls"}`); ok {
		t.Fatal("bash should not produce a file preview")
	}
	label, preview, ok = approvalPreview("multi_edit_file", `{"file_path":"multi.go","edits":[{"old_text":"a\n","new_text":"b\n"},{"old_text":"c\n","new_text":"d\n"}]}`)
	if !ok || label != "multi.go" || !strings.Contains(preview, "- a") || !strings.Contains(preview, "+ d") {
		t.Fatalf("multi edit preview = %q %q ok=%v", label, preview, ok)
	}
	label, preview, ok = approvalPreview("multi_file_edit", `{"files":[{"path":"a.go","edits":[{"old_text":"x\n","new_text":"y\n"}]},{"path":"b.go","edits":[{"old_text":"p\n","new_text":"q\n"}]}]}`)
	if !ok || label != "2 files" || !strings.Contains(preview, "--- a.go") || !strings.Contains(preview, "--- b.go") {
		t.Fatalf("multi file preview = %q %q ok=%v", label, preview, ok)
	}
	label, preview, ok = approvalPreview("apply_patch", `{"type":"update_file","path":"patch.go","diff":"@@ -1 +1 @@\n-old\n+new"}`)
	if !ok || label != "patch.go" || !strings.Contains(preview, "+new") {
		t.Fatalf("apply_patch preview = %q %q ok=%v", label, preview, ok)
	}
	label, preview, ok = approvalPreview("apply_patch", `{"type":"delete_file","path":"gone.go"}`)
	if !ok || label != "gone.go" || preview != "(delete file)" {
		t.Fatalf("apply_patch delete preview = %q %q ok=%v", label, preview, ok)
	}
	// Existing tool presentation helper still gives friendly labels.
	if got := toolDisplayLabel("edit_file", `{"file_path":"demo.go"}`); !strings.Contains(got, "demo.go") || !(strings.Contains(got, "Edit") || strings.Contains(got, "Create")) {
		t.Fatalf("toolDisplayLabel edit_file = %q", got)
	}
}

// #6195: the arguments the preview is handed may carry the camelCase /
// Anthropic aliases - the streamed call's do (the transcript tool row's, and
// before the agent's admission-time rewrite the approval dialog's). Read as
// old_text / new_text they must produce the same diff as a canonical payload;
// before, a camelCase multi_file_edit showed an EMPTY diff in the approval
// dialog while the edit itself would have applied - the user approved blind.
func TestApprovalPreviewReadsEditKeyAliases(t *testing.T) {
	label, preview, ok := approvalPreview("edit_file", `{"file_path":"demo.go","oldText":"old line\n","newText":"new line\n"}`)
	if !ok || label != "demo.go" || !strings.Contains(preview, "- old line") || !strings.Contains(preview, "+ new line") {
		t.Fatalf("camelCase edit_file preview = %q %q ok=%v", label, preview, ok)
	}
	label, preview, ok = approvalPreview("edit_file", `{"file_path":"demo.go","old_string":"a\n","new_string":"b\n"}`)
	if !ok || label != "demo.go" || !strings.Contains(preview, "- a") || !strings.Contains(preview, "+ b") {
		t.Fatalf("old_string/new_string edit_file preview = %q %q ok=%v", label, preview, ok)
	}
	// A canonical key present always wins over the alias.
	_, preview, ok = approvalPreview("edit_file", `{"file_path":"demo.go","old_text":"canon\n","oldText":"alias\n","newText":"new\n"}`)
	if !ok || !strings.Contains(preview, "- canon") || strings.Contains(preview, "- alias") {
		t.Fatalf("canonical-over-alias edit_file preview = %q ok=%v", preview, ok)
	}
	label, preview, ok = approvalPreview("multi_edit_file", `{"file_path":"multi.go","edits":[{"oldText":"a\n","newText":"b\n"},{"old_string":"c\n","new_string":"d\n"}]}`)
	if !ok || label != "multi.go" || !strings.Contains(preview, "- a") || !strings.Contains(preview, "+ d") {
		t.Fatalf("aliased multi_edit_file preview = %q %q ok=%v", label, preview, ok)
	}
	const multiFile = `{"files":[{"path":"a.go","edits":[{"oldText":"x\n","newText":"y\n"}]}]}`
	label, preview, ok = approvalPreview("multi_file_edit", multiFile)
	if !ok || label != "a.go" || !strings.Contains(preview, "- x") || !strings.Contains(preview, "+ y") {
		t.Fatalf("camelCase multi_file_edit preview = %q %q ok=%v", label, preview, ok)
	}
	// The transcript tool row renders the streamed (raw) arguments through the
	// same generator.
	if _, diff, ok := toolDiffPreview("multi_file_edit", multiFile); !ok || !strings.Contains(diff, "+ y") {
		t.Fatalf("toolDiffPreview for a camelCase multi_file_edit = %q ok=%v", diff, ok)
	}
}

func TestApprovalDialogShowsEditDiffPreview(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 1)
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		d := req.OnApproval(ctx, "edit_file", `{"file_path":"demo.go","old_text":"old line\n","new_text":"new line\n"}`)
		decisions <- d
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	New(Options{App: app, SessionName: "approval", Backend: backend})
	startRun(t, app)
	typeAndEnter(sim, "edit it")
	text := waitText(t, app, sim, "Permission required")
	for _, want := range []string{"Allow edit_file to run?", "Changes to demo.go", "- old line", "+ new line"} {
		if !strings.Contains(text, want) {
			t.Fatalf("approval dialog missing %q:\n%s", want, text)
		}
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	select {
	case d := <-decisions:
		if d != permission.Deny {
			t.Fatalf("decision = %v want deny", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Esc did not resolve approval")
	}
}

func TestApprovalDialogPreviewKeyboardScrolls(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	decisions := make(chan permission.Decision, 1)
	var oldText, newText strings.Builder
	for i := 0; i < 40; i++ {
		oldText.WriteString("old line " + string(rune('A'+i%26)) + "\n")
		newText.WriteString("new line " + string(rune('A'+i%26)) + "\n")
	}
	input := `{"file_path":"big.go","old_text":` + quoteJSON(oldText.String()) + `,"new_text":` + quoteJSON(newText.String()) + `}`
	backend := &fakeBackend{info: SessionInfo{Model: "demo", Mode: "supervised"}}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		d := req.OnApproval(ctx, "edit_file", input)
		decisions <- d
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventText, Text: "done"})
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "approval", Backend: backend})
	startRun(t, app)
	typeAndEnter(sim, "edit big")
	waitText(t, app, sim, "Permission required")
	waitForUI(t, app, "approval preview scrollable", func() bool {
		return sh.approval != nil && sh.approval.scroll != nil && sh.approval.scroll.MaxOffset() > 0
	})
	sim.InjectKey(tcell.KeyPgDn, 0, 0)
	waitForUI(t, app, "pgdn scrolls approval preview", func() bool {
		return sh.approval != nil && sh.approval.scroll.Offset() > 0
	})
	before := uiEval(t, app, func() int { return sh.approval.scroll.Offset() })
	sim.InjectKey(tcell.KeyRune, 'j', 0)
	waitForUI(t, app, "j scrolls approval preview", func() bool {
		return sh.approval != nil && sh.approval.scroll.Offset() == before+1
	})
	// Approval decisions still work while preview is scrolled.
	sim.InjectKey(tcell.KeyRune, 'y', 0)
	select {
	case d := <-decisions:
		if d != permission.Allow {
			t.Fatalf("decision = %v want allow", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("y did not resolve approval after scrolling")
	}
}

func quoteJSON(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
