package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/topcheer/ggcode/internal/lsp"
)

type lspPathTool struct {
	name         string
	description  string
	WorkingDir   string
	sandboxCheck AllowedPathChecker
	exec         func(context.Context, string, string) (string, error)
}

type lspPositionTool struct {
	name         string
	description  string
	WorkingDir   string
	sandboxCheck AllowedPathChecker
	exec         func(context.Context, string, string, lsp.Position) (string, error)
}

type lspRangeTool struct {
	name         string
	description  string
	WorkingDir   string
	sandboxCheck AllowedPathChecker
	exec         func(context.Context, string, string, lsp.Range) (string, error)
}

type lspWorkspaceQueryTool struct {
	name        string
	description string
	WorkingDir  string
	exec        func(context.Context, string, string) (string, error)
}

type lspRenameTool struct {
	name         string
	description  string
	WorkingDir   string
	readSandbox  AllowedPathChecker
	writeSandbox AllowedPathChecker
	applyEdits   func(context.Context, string, string, lsp.Position, string) (string, error)
}

type lspCallHierarchyTool struct {
	name         string
	description  string
	WorkingDir   string
	sandboxCheck AllowedPathChecker
	exec         func(context.Context, string, string) (string, error)
}

func (t lspPathTool) Clone() Tool           { return t }
func (t lspPositionTool) Clone() Tool       { return t }
func (t lspRangeTool) Clone() Tool          { return t }
func (t lspWorkspaceQueryTool) Clone() Tool { return t }
func (t lspRenameTool) Clone() Tool         { return t }
func (t lspCallHierarchyTool) Clone() Tool  { return t }

const lspToolTimeout = 30 * time.Second

func (t lspPathTool) Name() string                  { return t.name }
func (t lspPathTool) Description() string           { return t.description }
func (t lspPositionTool) Name() string              { return t.name }
func (t lspPositionTool) Description() string       { return t.description }
func (t lspRangeTool) Name() string                 { return t.name }
func (t lspRangeTool) Description() string          { return t.description }
func (t lspWorkspaceQueryTool) Name() string        { return t.name }
func (t lspWorkspaceQueryTool) Description() string { return t.description }
func (t lspRenameTool) Name() string                { return t.name }
func (t lspRenameTool) Description() string         { return t.description }
func (t lspCallHierarchyTool) Name() string         { return t.name }
func (t lspCallHierarchyTool) Description() string  { return t.description }

func (t lspPathTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"path": {
			"type": "string",
			"description": "Path to the source file"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"path",
		"description"
	]
}`)
}

func (t lspPositionTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"path": {
			"type": "string",
			"description": "Path to the source file"
		},
		"line": {
			"type": "integer",
			"description": "1-based line number"
		},
		"character": {
			"type": "integer",
			"description": "1-based character number"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"path",
		"line",
		"character",
		"description"
	]
}`)
}

func (t lspRangeTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"path": {
			"type": "string",
			"description": "Path to the source file"
		},
		"start_line": {
			"type": "integer",
			"description": "1-based start line"
		},
		"start_character": {
			"type": "integer",
			"description": "1-based start character"
		},
		"end_line": {
			"type": "integer",
			"description": "1-based end line"
		},
		"end_character": {
			"type": "integer",
			"description": "1-based end character"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"path",
		"start_line",
		"start_character",
		"end_line",
		"end_character",
		"description"
	]
}`)
}

func (t lspWorkspaceQueryTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"query": {
			"type": "string",
			"description": "Workspace symbol query"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"query",
		"description"
	]
}`)
}

func (t lspRenameTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"path": {
			"type": "string",
			"description": "Path to the source file"
		},
		"line": {
			"type": "integer",
			"description": "1-based line number"
		},
		"character": {
			"type": "integer",
			"description": "1-based character number"
		},
		"new_name": {
			"type": "string",
			"description": "Replacement symbol name"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"path",
		"line",
		"character",
		"new_name",
		"description"
	]
}`)
}

func (t lspCallHierarchyTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"item": {
			"type": "string",
			"description": "JSON-encoded call hierarchy item from a previous lsp_prepare_call_hierarchy result"
		},
		"description": {
			"type": "string",
			"description": "REQUIRED. Brief activity label shown in the UI, in the user's language."
		}
	},
	"required": [
		"item",
		"description"
	]
}`)
}

func (t lspPathTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	path, err := t.resolvePath(args.Path)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, lspToolTimeout)
	defer cancel()
	out, err := t.exec(ctx, t.WorkingDir, path)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: capLSPOutput(out)}, nil
}

func (t lspPositionTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path      string `json:"path"`
		Line      int    `json:"line"`
		Character int    `json:"character"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	path, err := t.resolvePath(args.Path)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, lspToolTimeout)
	defer cancel()
	out, err := t.exec(ctx, t.WorkingDir, path, lsp.Position{Line: args.Line, Character: args.Character})
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: capLSPOutput(out)}, nil
}

func (t lspRangeTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path           string `json:"path"`
		StartLine      int    `json:"start_line"`
		StartCharacter int    `json:"start_character"`
		EndLine        int    `json:"end_line"`
		EndCharacter   int    `json:"end_character"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	path, err := t.resolvePath(args.Path)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, lspToolTimeout)
	defer cancel()
	out, err := t.exec(ctx, t.WorkingDir, path, lsp.Range{
		Start: lsp.Position{Line: args.StartLine, Character: args.StartCharacter},
		End:   lsp.Position{Line: args.EndLine, Character: args.EndCharacter},
	})
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: capLSPOutput(out)}, nil
}

func (t lspWorkspaceQueryTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, lspToolTimeout)
	defer cancel()
	out, err := t.exec(ctx, t.WorkingDir, args.Query)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: capLSPOutput(out)}, nil
}

func (t lspRenameTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path      string `json:"path"`
		Line      int    `json:"line"`
		Character int    `json:"character"`
		NewName   string `json:"new_name"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	path, err := resolveLSPToolPath(args.Path, t.WorkingDir, t.readSandbox)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, lspToolTimeout)
	defer cancel()
	out, err := t.applyEdits(ctx, t.WorkingDir, path, lsp.Position{Line: args.Line, Character: args.Character}, args.NewName)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: capLSPOutput(out)}, nil
}

func (t lspCallHierarchyTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Item string `json:"item"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}
	if args.Item == "" {
		return Result{IsError: true, Content: "item is required"}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, lspToolTimeout)
	defer cancel()
	out, err := t.exec(ctx, t.WorkingDir, args.Item)
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}
	return Result{Content: capLSPOutput(out)}, nil
}

func (t lspPathTool) resolvePath(path string) (string, error) {
	return resolveLSPToolPath(path, t.WorkingDir, t.sandboxCheck)
}

func (t lspPositionTool) resolvePath(path string) (string, error) {
	return resolveLSPToolPath(path, t.WorkingDir, t.sandboxCheck)
}

func (t lspRangeTool) resolvePath(path string) (string, error) {
	return resolveLSPToolPath(path, t.WorkingDir, t.sandboxCheck)
}

const maxLSPOutputBytes = 20 * 1024

func capLSPOutput(s string) string {
	if len(s) <= maxLSPOutputBytes {
		return s
	}

	cut := maxLSPOutputBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "\n... [LSP output truncated]"
}

func resolveLSPToolPath(path, WorkingDir string, sandboxCheck AllowedPathChecker) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", fmt.Errorf("path is required")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(WorkingDir, path)
	}
	if sandboxCheck != nil && !sandboxCheck(path) {
		return "", fmt.Errorf("error: path not allowed by sandbox policy")
	}
	return path, nil
}

func runLSPPositionFallback[T any](path string, pos lsp.Position, exec func(lsp.Position) (T, error), ok func(T) bool) (T, error) {
	result, err := exec(pos)
	if err != nil || ok(result) {
		return result, err
	}
	for _, candidate := range nearbyIdentifierPositions(path, pos) {
		if candidate == pos {
			continue
		}
		next, err := exec(candidate)
		if err != nil {
			return result, err
		}
		if ok(next) {
			return next, nil
		}
	}
	return result, nil
}

func nearbyIdentifierPositions(path string, pos lsp.Position) []lsp.Position {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(content), "\n")
	lineIndex := pos.Line - 1
	if lineIndex < 0 || lineIndex >= len(lines) {
		return nil
	}
	runes := []rune(lines[lineIndex])
	if len(runes) == 0 {
		return nil
	}

	u16 := make([]int, len(runes)+1)
	for i, r := range runes {
		u16[i+1] = u16[i] + utf16.RuneLen(r)
	}
	lineLen := u16[len(runes)]
	charU16 := pos.Character - 1
	if charU16 < 0 {
		charU16 = 0
	}
	if charU16 > lineLen {
		charU16 = lineLen
	}

	charIndex := 0
	for i := 1; i <= len(runes) && u16[i] <= charU16; i++ {
		charIndex = i
	}
	type span struct {
		start    int
		startU16 int
		end      int
		dist     int
	}
	var spans []span
	for i := 0; i < len(runes); {
		if !isIdentifierRune(runes[i]) {
			i++
			continue
		}
		start := i
		for i < len(runes) && isIdentifierRune(runes[i]) {
			i++
		}
		end := i
		dist := 0
		switch {
		case charIndex < start:
			dist = start - charIndex
		case charIndex >= end:
			dist = charIndex - (end - 1)
		}
		spans = append(spans, span{start: start, startU16: u16[start], end: end, dist: dist})
	}
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].dist != spans[j].dist {
			return spans[i].dist < spans[j].dist
		}
		rightI := spans[i].start >= charIndex
		rightJ := spans[j].start >= charIndex
		if rightI != rightJ {
			return rightI
		}
		if rightI {
			return spans[i].start < spans[j].start
		}
		return spans[i].start > spans[j].start
	})
	positions := make([]lsp.Position, 0, len(spans))
	seen := make(map[lsp.Position]struct{}, len(spans))
	for _, candidate := range spans {
		position := lsp.Position{Line: pos.Line, Character: candidate.startU16 + 1}
		if _, ok := seen[position]; ok {
			continue
		}
		seen[position] = struct{}{}
		positions = append(positions, position)
	}
	return positions
}

func isIdentifierRune(r rune) bool {
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

func NewLSPTools(WorkingDir string, readSandbox, writeSandbox AllowedPathChecker) []Tool {
	return []Tool{
		lspPositionTool{
			name:         "lsp_hover",
			description:  "Get hover/type information for the symbol at a specific file position. Prefer this over text search for semantic questions.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, pos lsp.Position) (string, error) {
				text, err := runLSPPositionFallback(path, pos, func(candidate lsp.Position) (string, error) {
					return lsp.Hover(ctx, workspace, path, candidate)
				}, func(result string) bool {
					return strings.TrimSpace(result) != ""
				})
				if err != nil {
					return "", err
				}
				if strings.TrimSpace(text) == "" {
					return "No hover information returned.", nil
				}
				return text, nil
			},
		},
		lspPositionTool{
			name:         "lsp_definition",
			description:  "Go to definition for the symbol at a specific file position. Prefer this over text search for supported languages.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, pos lsp.Position) (string, error) {
				locations, err := runLSPPositionFallback(path, pos, func(candidate lsp.Position) ([]lsp.Location, error) {
					return lsp.Definition(ctx, workspace, path, candidate)
				}, func(result []lsp.Location) bool {
					return len(result) > 0
				})
				if err != nil {
					return "", err
				}
				if len(locations) == 0 {
					return "No definition found.", nil
				}
				lines := make([]string, 0, len(locations))
				for _, loc := range locations {
					lines = append(lines, fmt.Sprintf("%s:%d:%d", loc.Path, loc.Range.Start.Line, loc.Range.Start.Character))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspPositionTool{
			name:         "lsp_references",
			description:  "Find references for the symbol at a specific file position.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, pos lsp.Position) (string, error) {
				locations, err := runLSPPositionFallback(path, pos, func(candidate lsp.Position) ([]lsp.Location, error) {
					return lsp.References(ctx, workspace, path, candidate)
				}, func(result []lsp.Location) bool {
					return len(result) > 0
				})
				if err != nil {
					return "", err
				}
				if len(locations) == 0 {
					return "No references found.", nil
				}
				lines := make([]string, 0, len(locations))
				for _, loc := range locations {
					lines = append(lines, fmt.Sprintf("%s:%d:%d", loc.Path, loc.Range.Start.Line, loc.Range.Start.Character))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspPositionTool{
			name:         "lsp_document_highlights",
			description:  "Find all occurrences of the symbol at a specific position within the CURRENT file, classified as read/write/text. Faster and more precise than lsp_references or grep for local edits - use this when you need to understand how a variable/function is used within one file.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, pos lsp.Position) (string, error) {
				highlights, err := runLSPPositionFallback(path, pos, func(candidate lsp.Position) ([]lsp.DocumentHighlight, error) {
					return lsp.DocumentHighlights(ctx, workspace, path, candidate)
				}, func(result []lsp.DocumentHighlight) bool {
					return len(result) > 0
				})
				if err != nil {
					return "", err
				}
				if len(highlights) == 0 {
					return "No document highlights returned.", nil
				}
				lines := make([]string, 0, len(highlights))
				for _, hl := range highlights {
					kind := "text"
					switch hl.Kind {
					case 1:
						kind = "text"
					case 2:
						kind = "read"
					case 3:
						kind = "write"
					}
					lines = append(lines, fmt.Sprintf("L%d:%d [%s]", hl.Range.Start.Line, hl.Range.Start.Character, kind))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspPathTool{
			name:         "lsp_symbols",
			description:  "List document symbols for a source file.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string) (string, error) {
				symbols, err := lsp.DocumentSymbols(ctx, workspace, path)
				if err != nil {
					return "", err
				}
				if len(symbols) == 0 {
					return "No symbols returned.", nil
				}
				lines := make([]string, 0, len(symbols))
				for _, sym := range symbols {
					lines = append(lines, fmt.Sprintf("%s (%d) %d:%d-%d:%d", sym.Name, sym.Kind, sym.Range.Start.Line, sym.Range.Start.Character, sym.Range.End.Line, sym.Range.End.Character))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspWorkspaceQueryTool{
			name:        "lsp_workspace_symbols",
			description: "Search workspace symbols instead of broad text search when semantic symbol lookup is available.",
			WorkingDir:  WorkingDir,
			exec: func(ctx context.Context, workspace, query string) (string, error) {
				symbols, err := lsp.WorkspaceSymbols(ctx, workspace, query)
				if err != nil {
					return "", err
				}
				if len(symbols) == 0 {
					return "No workspace symbols returned.", nil
				}
				lines := make([]string, 0, len(symbols))
				for _, sym := range symbols {
					lines = append(lines, fmt.Sprintf("%s:%d:%d %s (%d)", sym.Path, sym.Range.Start.Line, sym.Range.Start.Character, sym.Name, sym.Kind))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspPathTool{
			name:         "lsp_diagnostics",
			description:  "Get diagnostics for a source file, including publishDiagnostics when the server pushes them.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string) (string, error) {
				diagnostics, err := lsp.Diagnostics(ctx, workspace, path)
				if err != nil {

					if errors.Is(err, lsp.ErrDiagnosticsNotReady) {
						return "Diagnostics not ready yet: the server has not published results within the wait window (analysis may still be running). Retry shortly.", nil
					}
					return "", err
				}
				if len(diagnostics) == 0 {
					return "No diagnostics returned.", nil
				}
				lines := make([]string, 0, len(diagnostics))
				for _, diag := range diagnostics {
					line := fmt.Sprintf("L%d:%d [%s] %s", diag.Range.Start.Line, diag.Range.Start.Character, lspSeverityLabel(diag.Severity), diag.Message)
					if strings.TrimSpace(diag.Source) != "" {
						line += " (" + diag.Source + ")"
					}
					lines = append(lines, line)
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspRangeTool{
			name:         "lsp_code_actions",
			description:  "List available code actions for a source range.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, rng lsp.Range) (string, error) {
				actions, err := lsp.CodeActions(ctx, workspace, path, rng)
				if err != nil {
					return "", err
				}
				if len(actions) == 0 {
					return "No code actions returned.", nil
				}
				lines := make([]string, 0, len(actions))
				for _, action := range actions {
					line := action.Title
					if strings.TrimSpace(action.Kind) != "" {
						line += " [" + action.Kind + "]"
					}
					if len(action.Edits) > 0 {
						line += fmt.Sprintf(" edits=%d", len(action.Edits))
					}
					if strings.TrimSpace(action.Command) != "" {
						line += " command=" + action.Command
					}
					lines = append(lines, line)
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspRenameTool{
			name:         "lsp_rename",
			description:  "Rename a symbol and apply the returned workspace edits to allowed files. When the rename touches 3+ files (high blast-radius), the result includes a prominent warning with the total file and edit count.",
			WorkingDir:   WorkingDir,
			readSandbox:  readSandbox,
			writeSandbox: writeSandbox,
			applyEdits: func(ctx context.Context, workspace, path string, pos lsp.Position, newName string) (string, error) {
				edits, note, err := lsp.RenameEdits(ctx, workspace, path, pos, newName)
				if err != nil {
					return "", err
				}
				if len(edits) == 0 {

					if note != "" {
						return fmt.Sprintf("No rename edits returned - the server replied with an unsupported change form (%s). Manual refactoring or a different rename strategy is needed.", note), nil
					}
					return "No rename edits returned.", nil
				}
				return applyLSPFileEdits(ctx, edits, writeSandbox)
			},
		},
		lspPositionTool{
			name:         "lsp_implementation",
			description:  "Find implementations of an interface or abstract method at a specific file position.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, pos lsp.Position) (string, error) {
				locations, err := runLSPPositionFallback(path, pos, func(candidate lsp.Position) ([]lsp.Location, error) {
					return lsp.Implementation(ctx, workspace, path, candidate)
				}, func(result []lsp.Location) bool {
					return len(result) > 0
				})
				if err != nil {
					return "", err
				}
				if len(locations) == 0 {
					return "No implementations found.", nil
				}
				lines := make([]string, 0, len(locations))
				for _, loc := range locations {
					lines = append(lines, fmt.Sprintf("%s:%d:%d", loc.Path, loc.Range.Start.Line, loc.Range.Start.Character))
				}
				return strings.Join(lines, "\n"), nil
			},
		},
		lspPositionTool{
			name:         "lsp_prepare_call_hierarchy",
			description:  "Prepare call hierarchy items for the symbol at a specific file position. Returns items that can be used with lsp_incoming_calls and lsp_outgoing_calls.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, path string, pos lsp.Position) (string, error) {
				items, err := runLSPPositionFallback(path, pos, func(candidate lsp.Position) ([]lsp.CallHierarchyItem, error) {
					return lsp.PrepareCallHierarchy(ctx, workspace, path, candidate)
				}, func(result []lsp.CallHierarchyItem) bool {
					return len(result) > 0
				})
				if err != nil {
					return "", err
				}
				if len(items) == 0 {
					return "No call hierarchy items found.", nil
				}
				out := make([]string, 0, len(items))
				for _, item := range items {
					entry := fmt.Sprintf("%s:%d:%d %s", item.Path, item.Range.Start.Line, item.Range.Start.Character, item.Name)
					if item.Detail != "" {
						entry += " - " + item.Detail
					}
					data, _ := json.Marshal(item)
					out = append(out, entry+"\n"+string(data))
				}
				return strings.Join(out, "\n\n"), nil
			},
		},
		lspCallHierarchyTool{
			name:         "lsp_incoming_calls",
			description:  "Get incoming calls (callers) for a call hierarchy item. The item JSON must come from a previous lsp_prepare_call_hierarchy result.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, itemJSON string) (string, error) {
				var item lsp.CallHierarchyItem
				if err := json.Unmarshal([]byte(itemJSON), &item); err != nil {
					return "", fmt.Errorf("invalid call hierarchy item JSON: %w", err)
				}
				calls, err := lsp.IncomingCalls(ctx, workspace, item)
				if err != nil {
					return "", err
				}
				if len(calls) == 0 {
					return "No incoming calls found.", nil
				}
				out := make([]string, 0, len(calls))
				for _, call := range calls {
					entry := fmt.Sprintf("%s:%d:%d %s", call.From.Path, call.From.Range.Start.Line, call.From.Range.Start.Character, call.From.Name)
					if call.From.Detail != "" {
						entry += " - " + call.From.Detail
					}
					out = append(out, entry)
				}
				return strings.Join(out, "\n"), nil
			},
		},
		lspCallHierarchyTool{
			name:         "lsp_outgoing_calls",
			description:  "Get outgoing calls (callees) for a call hierarchy item. The item JSON must come from a previous lsp_prepare_call_hierarchy result.",
			WorkingDir:   WorkingDir,
			sandboxCheck: readSandbox,
			exec: func(ctx context.Context, workspace, itemJSON string) (string, error) {
				var item lsp.CallHierarchyItem
				if err := json.Unmarshal([]byte(itemJSON), &item); err != nil {
					return "", fmt.Errorf("invalid call hierarchy item JSON: %w", err)
				}
				calls, err := lsp.OutgoingCalls(ctx, workspace, item)
				if err != nil {
					return "", err
				}
				if len(calls) == 0 {
					return "No outgoing calls found.", nil
				}
				out := make([]string, 0, len(calls))
				for _, call := range calls {
					entry := fmt.Sprintf("%s:%d:%d %s", call.To.Path, call.To.Range.Start.Line, call.To.Range.Start.Character, call.To.Name)
					if call.To.Detail != "" {
						entry += " - " + call.To.Detail
					}
					out = append(out, entry)
				}
				return strings.Join(out, "\n"), nil
			},
		},
	}
}

const renameBlastRadiusThreshold = 3

func applyLSPFileEdits(ctx context.Context, edits []lsp.FileEdit, sandboxCheck AllowedPathChecker) (string, error) {
	summaries := make([]string, 0, len(edits))
	totalEdits := 0
	for _, fileEdit := range edits {
		if strings.TrimSpace(fileEdit.Path) == "" {
			continue
		}
		if sandboxCheck != nil && !sandboxCheck(fileEdit.Path) {
			return "", fmt.Errorf("error: path not allowed by sandbox policy: %s", fileEdit.Path)
		}
		content, err := os.ReadFile(fileEdit.Path)
		if err != nil {
			return "", err
		}
		next, count, err := applyTextEdits(string(content), fileEdit.Edits)
		if err != nil {
			return "", fmt.Errorf("%s: %w", fileEdit.Path, err)
		}
		if err := atomicWriteFile(ctx, fileEdit.Path, []byte(next), 0o644); err != nil {
			return "", err
		}
		totalEdits += count
		summaries = append(summaries, fmt.Sprintf("%s (%d edits)", fileEdit.Path, count))
	}
	if len(summaries) == 0 {
		return "No editable workspace changes returned.", nil
	}
	sort.Strings(summaries)
	var sb strings.Builder

	if len(summaries) >= renameBlastRadiusThreshold {
		sb.WriteString(fmt.Sprintf("WARNING: High blast-radius rename -- %d files changed (%d total edits).\n", len(summaries), totalEdits))
		sb.WriteString("This rename touched many files. Verify all changes are correct before proceeding.\n\n")
	}
	sb.WriteString("Applied workspace edits:\n")
	sb.WriteString(strings.Join(summaries, "\n"))
	return sb.String(), nil
}

func applyTextEdits(content string, edits []lsp.TextEdit) (string, int, error) {
	type replacement struct {
		start   int
		end     int
		newText string
		idx     int
	}
	repls := make([]replacement, 0, len(edits))
	for i, edit := range edits {
		start, err := offsetForPosition(content, edit.Range.Start)
		if err != nil {
			return "", 0, err
		}
		end, err := offsetForPosition(content, edit.Range.End)
		if err != nil {
			return "", 0, err
		}
		if end < start {
			return "", 0, fmt.Errorf("invalid edit range %v", edit.Range)
		}
		repls = append(repls, replacement{start: start, end: end, newText: edit.NewText, idx: i})
	}

	sort.Slice(repls, func(i, j int) bool {
		if repls[i].start != repls[j].start {
			return repls[i].start > repls[j].start
		}
		if repls[i].end != repls[j].end {
			return repls[i].end > repls[j].end
		}
		return repls[i].idx > repls[j].idx
	})

	for k := 1; k < len(repls); k++ {
		if repls[k-1].start < repls[k].end {
			return "", 0, fmt.Errorf("overlapping edits detected (edit #%d range [%d,%d) overlaps edit #%d end %d) - refusing to apply",
				repls[k-1].idx, repls[k-1].start, repls[k-1].end, repls[k].idx, repls[k].end)
		}
	}
	next := content
	for _, repl := range repls {
		next = next[:repl.start] + repl.newText + next[repl.end:]
	}
	return next, len(repls), nil
}

func offsetForPosition(content string, pos lsp.Position) (int, error) {
	if pos.Line < 1 || pos.Character < 1 {
		return 0, fmt.Errorf("invalid position %d:%d", pos.Line, pos.Character)
	}
	offset := 0
	line := 1
	for offset < len(content) && line < pos.Line {
		r, size := utf8.DecodeRuneInString(content[offset:])
		offset += size
		if r == '\n' {
			line++
		}
	}
	if line != pos.Line {
		if line == pos.Line-1 && offset == len(content) {
			return len(content), nil
		}
		return 0, fmt.Errorf("line %d out of range", pos.Line)
	}
	targetUnits := pos.Character - 1
	units := 0
	for idx := offset; idx < len(content); {
		r, size := utf8.DecodeRuneInString(content[idx:])
		if r == '\n' {
			break
		}
		if units == targetUnits {
			return idx, nil
		}
		width := len(utf16.Encode([]rune{r}))
		if units+width > targetUnits {
			return idx, nil
		}
		units += width
		idx += size
		if units == targetUnits {
			return idx, nil
		}
	}
	if units == targetUnits {
		return offset + len(strings.SplitN(content[offset:], "\n", 2)[0]), nil
	}
	return 0, fmt.Errorf("character %d out of range on line %d", pos.Character, pos.Line)
}

func lspSeverityLabel(sev int) string {
	switch sev {
	case 1:
		return "Error"
	case 2:
		return "Warning"
	case 3:
		return "Info"
	case 4:
		return "Hint"
	default:
		return fmt.Sprintf("severity-%d", sev)
	}
}
