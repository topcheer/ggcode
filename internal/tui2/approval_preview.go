package tui2

import (
	"encoding/json"
	"strings"

	diffpkg "github.com/topcheer/ggcode/internal/diff"
)

const (
	maxApprovalPreviewLines = 240
	maxApprovalPreviewRunes = 16000
)

func clampApprovalPreview(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) > maxApprovalPreviewLines {
		lines = append(lines[:maxApprovalPreviewLines], "\u2026")
	}
	s = strings.Join(lines, "\n")
	r := []rune(s)
	if len(r) > maxApprovalPreviewRunes {
		s = string(r[:maxApprovalPreviewRunes]) + "\n\u2026"
	}
	return s
}

func firstApprovalPath(filePath, path string) string {
	if strings.TrimSpace(filePath) != "" {
		return strings.TrimSpace(filePath)
	}
	return strings.TrimSpace(path)
}

// approvalPreview returns a readable diff/content preview for edit and write
// tool approvals, so users can review changes before allowing the call.
func approvalPreview(toolName, input string) (label, preview string, ok bool) {
	switch toolName {
	case "edit_file":
		var args struct {
			FilePath string `json:"file_path"`
			Path     string `json:"path"`
			OldText  string `json:"old_text"`
			NewText  string `json:"new_text"`
		}
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "", "", false
		}
		path := firstApprovalPath(args.FilePath, args.Path)
		if strings.TrimSpace(args.OldText) == "" && strings.TrimSpace(args.NewText) == "" {
			return "", "", false
		}
		d := diffpkg.UnifiedDiff(args.OldText, args.NewText, 2)
		if d == "" {
			return "", "", false
		}
		if path == "" {
			path = "edit_file"
		}
		return path, clampApprovalPreview(d), true
	case "write_file":
		var args struct {
			FilePath string `json:"file_path"`
			Path     string `json:"path"`
			Content  string `json:"content"`
		}
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "", "", false
		}
		path := firstApprovalPath(args.FilePath, args.Path)
		if path == "" && args.Content == "" {
			return "", "", false
		}
		d := diffpkg.UnifiedDiff("", args.Content, 2)
		if d == "" {
			if path == "" {
				path = "write_file"
			}
			return path, "(empty file)", true
		}
		if path == "" {
			path = "write_file"
		}
		return path, clampApprovalPreview(d), true
	}
	return "", "", false
}
