package tui2

import (
	"encoding/json"
	"fmt"
	"strings"

	diffpkg "github.com/topcheer/ggcode/internal/diff"
	"github.com/topcheer/ggcode/internal/tool"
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
	// #6195: the args here may be the streamed call's, before the agent's
	// admission-time rewrite (the transcript tool row's are), so read edit key
	// aliases (oldText / old_string ...) as old_text / new_text. Without this a
	// camelCase multi_file_edit showed an EMPTY diff in the approval dialog while
	// the edit itself would have applied - the user approved blind.
	input = string(tool.NormalizeEditKeyAliases([]byte(input)))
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
	return approvalMultiEditPreview(toolName, input)
}

// toolDiffPreview exposes the approval diff generator to the transcript tool
// row renderer. It is a thin wrapper: the approval dialog keeps using
// approvalPreview directly, so its behavior is unchanged.
func toolDiffPreview(toolName, args string) (label, diff string, ok bool) {
	return approvalPreview(toolName, args)
}

type approvalEditPair struct {
	OldText string `json:"old_text"`
	NewText string `json:"new_text"`
}

func approvalEditsDiff(edits []approvalEditPair) string {
	parts := make([]string, 0, len(edits))
	for _, e := range edits {
		if d := diffpkg.UnifiedDiff(e.OldText, e.NewText, 2); strings.TrimSpace(d) != "" {
			parts = append(parts, strings.TrimSpace(d))
		}
	}
	return strings.Join(parts, "\n")
}

func approvalFilesPreview(files []struct {
	Path    string
	Content string
	Edits   []approvalEditPair
}) (string, bool) {
	if len(files) == 0 {
		return "", false
	}
	var b strings.Builder
	shown := 0
	for _, f := range files {
		body := ""
		if len(f.Edits) > 0 {
			body = approvalEditsDiff(f.Edits)
		} else if f.Content != "" {
			body = diffpkg.UnifiedDiff("", f.Content, 2)
		}
		if strings.TrimSpace(body) == "" {
			continue
		}
		if len(files) > 1 {
			fmt.Fprintf(&b, "--- %s\n", firstApprovalPath(f.Path, ""))
		}
		b.WriteString(strings.TrimSpace(body))
		b.WriteString("\n")
		shown++
	}
	if shown == 0 {
		return "", false
	}
	return b.String(), true
}

func approvalMultiEditPreview(toolName, input string) (label, preview string, ok bool) {
	switch toolName {
	case "multi_edit_file":
		var args struct {
			FilePath string             `json:"file_path"`
			Path     string             `json:"path"`
			Edits    []approvalEditPair `json:"edits"`
		}
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "", "", false
		}
		d := approvalEditsDiff(args.Edits)
		if d == "" {
			return "", "", false
		}
		path := firstApprovalPath(args.FilePath, args.Path)
		if path == "" {
			path = "multi_edit_file"
		}
		return path, clampApprovalPreview(d), true
	case "multi_file_edit":
		var args struct {
			Files []struct {
				Path  string             `json:"path"`
				Edits []approvalEditPair `json:"edits"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "", "", false
		}
		files := make([]struct {
			Path    string
			Content string
			Edits   []approvalEditPair
		}, 0, len(args.Files))
		for _, f := range args.Files {
			files = append(files, struct {
				Path    string
				Content string
				Edits   []approvalEditPair
			}{Path: f.Path, Edits: f.Edits})
		}
		d, ok := approvalFilesPreview(files)
		if !ok {
			return "", "", false
		}
		label := fmt.Sprintf("%d files", len(args.Files))
		if len(args.Files) == 1 {
			label = args.Files[0].Path
		}
		return label, clampApprovalPreview(d), true
	case "multi_file_write":
		var args struct {
			Files []struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "", "", false
		}
		files := make([]struct {
			Path    string
			Content string
			Edits   []approvalEditPair
		}, 0, len(args.Files))
		for _, f := range args.Files {
			files = append(files, struct {
				Path    string
				Content string
				Edits   []approvalEditPair
			}{Path: f.Path, Content: f.Content})
		}
		d, ok := approvalFilesPreview(files)
		if !ok {
			return "", "", false
		}
		label := fmt.Sprintf("%d files", len(args.Files))
		if len(args.Files) == 1 {
			label = args.Files[0].Path
		}
		return label, clampApprovalPreview(d), true
	case "apply_patch":
		var args struct {
			Type      string `json:"type"`
			Path      string `json:"path"`
			Diff      string `json:"diff"`
			Operation struct {
				Type string `json:"type"`
				Path string `json:"path"`
				Diff string `json:"diff"`
			} `json:"operation"`
		}
		if err := json.Unmarshal([]byte(input), &args); err != nil {
			return "", "", false
		}
		path, typ, d := args.Path, args.Type, args.Diff
		if path == "" {
			path, typ, d = args.Operation.Path, args.Operation.Type, args.Operation.Diff
		}
		if path == "" {
			return "", "", false
		}
		if strings.TrimSpace(d) == "" {
			if strings.EqualFold(typ, "delete_file") {
				return path, "(delete file)", true
			}
			return "", "", false
		}
		return path, clampApprovalPreview(strings.TrimSpace(d)), true
	}
	return "", "", false
}
