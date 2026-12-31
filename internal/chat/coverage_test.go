package chat

import (
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
)

func TestFormatJSONResult(t *testing.T) {
	got := FormatJSONResult(`{"ID": "123", "Prompt": "test prompt"}`)
	if got == "" {
		t.Error("expected non-empty")
	}
	got = FormatJSONResult("not json")
	if got != "not json" {
		t.Errorf("expected passthrough, got %q", got)
	}
}

func TestFormatKVPair(t *testing.T) {
	tests := []struct {
		label string
		val   interface{}
		want  string
	}{
		{"Test", true, "Test: Yes"},
		{"Test", false, "Test: No"},
		{"Name", "hello", "Name: hello"},
		{"Name", "", "Name: -"},
		{"Count", 42, "Count: 42"},
	}
	for _, tt := range tests {
		got := formatKVPair(tt.label, tt.val)
		if got != tt.want {
			t.Errorf("formatKVPair(%q, %v) = %q, want %q", tt.label, tt.val, got, tt.want)
		}
	}
}

func TestPrettifyJSONKey(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"ID", "Job ID"},
		{"CronExpr", "Schedule"},
		{"NextFire", "Next Fire"},
		{"Subject", "Subject"},
	}
	for _, tt := range tests {
		got := prettifyJSONKey(tt.input)
		if got != tt.expected {
			t.Errorf("prettifyJSONKey(%q) = %q, want %q", tt.input, got, tt.expected)
		}
	}
}

func TestSwarmTaskCreateUsesMarkdownBody(t *testing.T) {
	if got := GetToolBodyBehavior("swarm_task_create"); got != BodyMarkdown {
		t.Fatalf("expected swarm_task_create markdown body, got %v", got)
	}
}

func TestBaseToolItemBasics(t *testing.T) {
	item := NewBaseToolItem("id-1", "test_tool", StatusPending, "{}", Styles{})
	if item.ID() != "id-1" {
		t.Errorf("expected 'id-1', got %q", item.ID())
	}
	if item.ToolName() != "test_tool" {
		t.Errorf("expected 'test_tool', got %q", item.ToolName())
	}
	if item.Status() != StatusPending {
		t.Error("expected pending status")
	}
	item.SetStatus(StatusSuccess)
	if item.Status() != StatusSuccess {
		t.Error("expected success status")
	}
}

func TestBashToolItem_Coverage(t *testing.T) {
	item := NewBashToolItem("id-1", "Bash", "echo hello", StatusRunning, Styles{})
	if item.ID() != "id-1" {
		t.Errorf("expected 'id-1', got %q", item.ID())
	}
}

func TestFileToolItem_Coverage(t *testing.T) {
	item := NewFileToolItem("id-1", "Edit", "/tmp/test.go", StatusPending, Styles{}, "en", "", "edit_file")
	if item.ID() != "id-1" {
		t.Errorf("expected 'id-1', got %q", item.ID())
	}
}

func TestSearchToolItem(t *testing.T) {
	item := NewSearchToolItem("id-1", "Grep", "TODO", StatusPending, Styles{})
	if item.ID() != "id-1" {
		t.Errorf("expected 'id-1', got %q", item.ID())
	}
}

func TestClassifyTool(t *testing.T) {
	tests := []struct {
		name string
		cat  toolCategory
	}{
		{"run_command", catBash},
		{"edit_file", catFile},
		{"read_file", catFile},
		{"grep", catSearch},
		{"list_directory", catList},
		{"web_fetch", catWeb},
		{"git_status", catGit},
		{"start_command", catCmd},
		{"lsp_definition", catLSP},
		{"unknown_tool", catGeneric},
	}
	for _, tt := range tests {
		got := classifyTool(tt.name)
		if got != tt.cat {
			t.Errorf("classifyTool(%q) = %d, want %d", tt.name, got, tt.cat)
		}
	}
}

func TestPrettifyToolName(t *testing.T) {
	got := PrettifyToolName("run_command")
	if got == "" {
		t.Error("expected non-empty")
	}
}

func TestTruncateTailByWidth(t *testing.T) {
	got := truncateTailByWidth("hello world", 5)
	if got == "" {
		t.Error("expected non-empty")
	}
}

func TestTodoToolItemRenderKeepsActiveTaskUTF8Valid(t *testing.T) {
	item := NewTodoToolItem("todo-1", []TodoTask{
		{ID: "1", Content: "定位 TUI 面板和主输入框粘贴处理中文截断问题", Status: "in_progress"},
	}, DefaultStyles(), "en")

	rendered := item.Render(60)
	if !utf8.ValidString(rendered) {
		t.Fatalf("expected valid UTF-8 render, got %q", rendered)
	}
	if strings.ContainsRune(rendered, utf8.RuneError) {
		t.Fatalf("expected no replacement rune in render, got %q", rendered)
	}
}

func TestToolIconAnimationFrames(t *testing.T) {
	s := Styles{}

	SetToolAnimFrame(0)
	frame0 := s.ToolIcon(StatusRunning)
	SetToolAnimFrame(1)
	frame1 := s.ToolIcon(StatusRunning)
	SetToolAnimFrame(2)
	frame2 := s.ToolIcon(StatusRunning)
	SetToolAnimFrame(3)
	frame3 := s.ToolIcon(StatusRunning)

	if frame0 == "" || frame1 == "" || frame2 == "" || frame3 == "" {
		t.Fatal("expected non-empty animation frames")
	}
	if frame0 == frame1 || frame1 == frame2 || frame2 == frame3 {
		t.Errorf("expected distinct animation frames, got %q %q %q %q", frame0, frame1, frame2, frame3)
	}

	SetToolAnimFrame(4)
	if got := s.ToolIcon(StatusRunning); got != frame0 {
		t.Errorf("expected frame wrap to %q, got %q", frame0, got)
	}

	pendingIcon := s.ToolIcon(StatusPending)
	if pendingIcon != "○" {
		t.Errorf("expected pending icon ○, got %q", pendingIcon)
	}

	if frame0 == pendingIcon {
		t.Errorf("running icon %q should differ from pending %q", frame0, pendingIcon)
	}
}

// ToolIconStyle wraps the status icon in its status colour - success 82, error
// 196, pending/running 214, canceled 241 - and hands an unknown status its bare
// icon, so every status renders a non-empty icon. Folds the former
// TestToolIconCoverage (running icon non-empty) and TestToolIconStyleCoverage.
func TestToolIconStyleByStatus(t *testing.T) {
	s := Styles{}
	tests := []struct {
		name   string
		status ToolStatus
		color  string // lipgloss colour of the styled icon; "" = bare icon
	}{
		{"Success", StatusSuccess, "82"},
		{"Error", StatusError, "196"},
		{"Pending", StatusPending, "214"},
		{"Running", StatusRunning, "214"},
		{"Canceled", StatusCanceled, "241"},
		{"UnknownStatus", ToolStatus(99), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			icon := s.ToolIcon(tt.status)
			if icon == "" {
				t.Fatalf("expected a non-empty icon for %v", tt.status)
			}
			want := icon
			if tt.color != "" {
				want = lipgloss.NewStyle().Foreground(lipgloss.Color(tt.color)).Render(icon)
			}
			if got := s.ToolIconStyle(tt.status); got != want {
				t.Fatalf("ToolIconStyle(%v) = %q, want %q", tt.status, got, want)
			}
		})
	}
}

func TestGetToolBodyBehaviorCoverage(t *testing.T) {
	bh := GetToolBodyBehavior("run_command")
	_ = bh
	bh = GetToolBodyBehavior("unknown_tool")
	_ = bh
	if got := GetToolBodyBehavior("team_create"); got == BodySuppress {
		t.Fatalf("team_create body should remain visible, got %v", got)
	}
	if got := GetToolBodyBehavior("teammate_spawn"); got == BodySuppress {
		t.Fatalf("teammate_spawn body should remain visible, got %v", got)
	}
}
