package tool

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestDesktopHeuristicRisk(t *testing.T) {
	risky := []string{
		"Delete", "Move to Trash", "Format Disk...", "Reset All Settings", "Uninstall App",
		"Pay Now", "Buy Now", "Discard Changes", "Erase All Content", "Replace All",
		"删除所选项目", "格式化磁盘", "付款", "清空废纸篓", "移到废纸篓", "恢复出厂设置", "购买",
	}
	for _, label := range risky {
		reason, got := desktopHeuristicRisk(label)
		if !got {
			t.Errorf("%q: not risky, want confirm", label)
			continue
		}
		if !strings.Contains(reason, "irreversible") {
			t.Errorf("%q: reason %q lacks the irreversible wording", label, reason)
		}
	}

	safe := []string{
		"Save", "Open", "OK", "Done", "Submit", "Next", "Preset", "Rename",
		"Send Message", "Cancel", "取消", "No", "否", "Don't Allow", "不允许", "返回",
		"Keep Both", "保留两者", "Not Now", "暂不", "Close", "关闭",
	}
	for _, label := range safe {
		if reason, got := desktopHeuristicRisk(label); got {
			t.Errorf("%q: risky (%s), want allowed", label, reason)
		}
	}

	// A back-out button wins even when the dialog names the dangerous verb.
	for _, label := range []string{"Cancel Deletion", "取消删除", "Don't Delete", "不删除"} {
		if reason, got := desktopHeuristicRisk(label); got {
			t.Errorf("back-out label %q flagged risky (%s)", label, reason)
		}
	}

	if reason, got := desktopHeuristicRisk(""); got || reason != "" {
		t.Errorf("empty label: got %q risky=%v", reason, got)
	}
}

func TestDesktopTargetLabel(t *testing.T) {
	// desktopRefs is a package-level registry other tests fill; @d1 must be
	// unknown here on every iteration (-count>1), not only the first.
	resetDesktopRefs()
	cases := []struct {
		p    desktopParams
		want string
	}{
		{desktopParams{Action: "menu_select", Text: "File > Move to Trash"}, "Move to Trash"},
		{desktopParams{Action: "menu_select", Text: "文件 → 移到废纸篓"}, "移到废纸篓"},
		{desktopParams{Action: "find_and_click", Text: " 删除 "}, "删除"},
		{desktopParams{Action: "wait_and_click", Text: "Pay"}, "Pay"},
		{desktopParams{Action: "click", Ref: "@d999"}, ""},              // unknown ref
		{desktopParams{Action: "type", Text: "delete everything"}, ""},  // typing is reversible
		{desktopParams{Action: "right_click", Ref: "@d1"}, ""},          // unknown ref; a known one is gated (TestDesktopHeuristicGateCoversPressFamily)
		{desktopParams{Action: "drag", Text: "  Delete  "}, "Delete"},   // a drag names its start target
		{desktopParams{Action: "move", Ref: "@d1", Text: "Delete"}, ""}, // moving presses nothing
	}
	for _, c := range cases {
		if got := desktopTargetLabel(c.p); got != c.want {
			t.Errorf("%s %q: desktopTargetLabel = %q want %q", c.p.Action, c.p.Text, got, c.want)
		}
	}
}

func TestDesktopHeuristicGateInExecute(t *testing.T) {
	tool := DesktopControlTool{}
	ctx := context.Background()

	// A destructive menu item refuses without confirm_risky...
	res, err := tool.Execute(ctx, driveMode(t, `{"action":"menu_select","text":"File > Move to Trash"}`))
	if err != nil {
		t.Fatalf("Execute: unexpected error %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "irreversible") || !strings.Contains(res.Content, "confirm_risky=true") {
		t.Errorf("destructive menu item: got %+v want a confirm_risky refusal", res)
	}

	// ...and so does a finder that clicks a destructive label.
	res, err = tool.Execute(ctx, driveMode(t, `{"action":"find_and_click","text":"删除"}`))
	if err != nil {
		t.Fatalf("Execute: unexpected error %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "confirm_risky=true") {
		t.Errorf("destructive find_and_click: got %+v want a confirm_risky refusal", res)
	}

	// A benign menu item is not gated (it fails later for platform reasons,
	// but never with the confirm hint).
	res, err = tool.Execute(ctx, driveMode(t, `{"action":"menu_select","text":"File > Save","dry_run":true}`))
	if err != nil || res.IsError {
		t.Fatalf("benign dry_run: err=%v res=%+v", err, res)
	}
	if strings.Contains(res.Content, "target risk") {
		t.Errorf("benign menu item carries a target risk: %q", res.Content)
	}

	// dry_run previews the target risk instead of refusing.
	res, err = tool.Execute(ctx, driveMode(t, `{"action":"menu_select","text":"File > Move to Trash","dry_run":true}`))
	if err != nil || res.IsError {
		t.Fatalf("destructive dry_run: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "target risk: would require confirm_risky") {
		t.Errorf("dry_run lacks the target risk preview: %q", res.Content)
	}
}

func TestDesktopHeuristicGateViaRef(t *testing.T) {
	tool := DesktopControlTool{}
	ctx := context.Background()
	resetDesktopRefs()
	els := storeDesktopRefs([]desktopElement{
		{Role: "button", Label: "删除所选项目", X: 10, Y: 10, W: 80, H: 20},
		{Role: "button", Label: "保存", X: 10, Y: 40, W: 80, H: 20},
		{Role: "button", Label: "Cancel", X: 10, Y: 70, W: 80, H: 20},
	})
	if els[0].Ref != "@d1" || els[1].Ref != "@d2" || els[2].Ref != "@d3" {
		t.Fatalf("refs: %q %q %q", els[0].Ref, els[1].Ref, els[2].Ref)
	}

	res, err := tool.Execute(ctx, driveMode(t, `{"action":"click","ref":"@d1","dry_run":true}`))
	if err != nil || res.IsError {
		t.Fatalf("dry_run destructive ref: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "target risk: would require confirm_risky") {
		t.Errorf("destructive ref lacks the target risk: %q", res.Content)
	}
	for _, ref := range []string{"@d2", "@d3"} {
		res, err = tool.Execute(ctx, driveMode(t, `{"action":"click","ref":"`+ref+`","dry_run":true}`))
		if err != nil || res.IsError {
			t.Fatalf("dry_run %s: err=%v res=%+v", ref, err, res)
		}
		if strings.Contains(res.Content, "target risk") {
			t.Errorf("%s carries a target risk: %q", ref, res.Content)
		}
	}

	// The real click on the destructive ref is refused before anything posts.
	res, err = tool.Execute(ctx, driveMode(t, `{"action":"click","ref":"@d1"}`))
	if err != nil {
		t.Fatalf("Execute: unexpected error %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "confirm_risky=true") {
		t.Errorf("destructive ref click: got %+v want a confirm_risky refusal", res)
	}
}

// TestDesktopHeuristicGateCoversPressFamily: a press is a click however it is
// spelled. mouse_down / mouse_up, drag, right_click and middle_click must be
// gated on the irreversible label of the element they point at exactly like
// click, or a "Delete" button is reachable by renaming the action. The
// dry_run preview shows the verdict without posting anything; one real
// call per family proves the refusal happens before anything posts.
func TestDesktopHeuristicGateCoversPressFamily(t *testing.T) {
	tool := DesktopControlTool{}
	ctx := context.Background()
	resetDesktopRefs()
	els := storeDesktopRefs([]desktopElement{
		{Role: "button", Label: "Delete All", X: 10, Y: 10, W: 80, H: 20},
		{Role: "button", Label: "Save", X: 10, Y: 40, W: 80, H: 20},
	})
	if els[0].Ref != "@d1" || els[1].Ref != "@d2" {
		t.Fatalf("refs: %q %q", els[0].Ref, els[1].Ref)
	}
	del, save := els[0].Ref, els[1].Ref

	preview := func(action, ref string) Result {
		t.Helper()
		// modifier_click needs a modifier spec to plan; drag a destination.
		input := fmt.Sprintf(`{"action":%q,"ref":%q,"dry_run":true,"text":"cmd","to_x":50,"to_y":50}`, action, ref)
		res, err := tool.Execute(ctx, driveMode(t, input))
		if err != nil || res.IsError {
			t.Fatalf("dry_run %s %s: err=%v res=%+v", action, ref, err, res)
		}
		return res
	}
	for _, action := range []string{"click", "double_click", "triple_click", "modifier_click", "right_click", "middle_click", "mouse_down", "mouse_up", "drag"} {
		if !desktopActionAcceptsRef(action) {
			t.Fatalf("%s does not accept a ref; the test needs another way to name its target", action)
		}
		if res := preview(action, del); !strings.Contains(res.Content, "target risk: would require confirm_risky") {
			t.Errorf("%s on a Delete ref carries no target risk (gate bypass): %q", action, res.Content)
		}
		if res := preview(action, save); strings.Contains(res.Content, "target risk") {
			t.Errorf("%s on a Save ref is gated: %q", action, res.Content)
		}
	}

	// Without confirm_risky the press-family call is refused before anything
	// posts - the same refusal click gets.
	for _, action := range []string{"right_click", "mouse_down", "mouse_up", "drag"} {
		res, err := tool.Execute(ctx, driveMode(t, fmt.Sprintf(`{"action":%q,"ref":%q,"to_x":50,"to_y":50}`, action, del)))
		if err != nil {
			t.Fatalf("Execute %s: unexpected error %v", action, err)
		}
		if !res.IsError || !strings.Contains(res.Content, "confirm_risky=true") {
			t.Errorf("%s on a Delete ref: got %+v want a confirm_risky refusal", action, res)
		}
	}
	resetDesktopRefs()
}
