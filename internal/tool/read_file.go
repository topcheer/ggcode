package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/extract"
	"github.com/topcheer/ggcode/internal/image"
)

type AllowedPathChecker func(path string) bool

type ReadFile struct {
	SandboxCheck AllowedPathChecker
	WorkingDir   string
}

func (t ReadFile) Name() string { return "read_file" }

func (t ReadFile) Description() string {
	return "Read file contents into the agent's context. ALWAYS read before editing. " +
		"Output is line-numbered (`cat -n` format); copy numbered lines into edit_file old_text as anchors. " +
		"Use offset/limit for large files. Supports text, images, PDF, Office docs, archives, and more."
}

func (t ReadFile) Parameters() json.RawMessage {
	return json.RawMessage(`{
	"type": "object",
	"properties": {
		"path": {
			"type": "string",
			"description": "Absolute path to the file to read."
		},
		"offset": {
			"type": "integer",
			"description": "1-based line number to start reading from. Only applies to text files and extracted documents."
		},
		"limit": {
			"type": "integer",
			"description": "Maximum number of lines to read. Output is capped at 2000 lines when no limit is supplied."
		},
		"description": {
			"type": "string",
			"description": "Optional. Brief activity label shown in the UI."
		}
	},
	"required": [
		"path"
	]
}`)
}

const maxFileSize = 10 * 1024 * 1024

// errFileTooLargeForEdit marks readWholeFileForEdit's size refusal so callers
// can tell it apart from an ordinary read error (missing file, directory,
// permissions).
var errFileTooLargeForEdit = errors.New("file too large for a whole-file edit")

// readWholeFileForEdit reads a file that is about to be modified in one
// piece, reusing the 10MB whole-file cap read_file applies. The cap is
// enforced on the read itself (not only on a Stat) so a file that grows
// between the size check and the read cannot bypass it, and so the edit
// tools never slurp an unbounded file into memory.
func readWholeFileForEdit(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileSize {
		return nil, fmt.Errorf(
			"%w: %s is %d MB (limit %d MB); read it with read_file offset/limit and edit a smaller region, or split it",
			errFileTooLargeForEdit, filepath.Base(path), len(data)/(1024*1024), maxFileSize/(1024*1024))
	}
	return data, nil
}

func (t ReadFile) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var args struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := json.Unmarshal(input, &args); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid input: %v", err)}, nil
	}

	if msg := CheckRequired("path", args.Path); msg != "" {
		return Result{IsError: true, Content: "Error: " + msg}, nil
	}

	resolvedPath, err := resolveToolPath(args.Path, t.WorkingDir)
	if err != nil {
		return Result{IsError: true, Content: "Error: " + err.Error()}, nil
	}
	args.Path = resolvedPath

	if t.SandboxCheck != nil && !t.SandboxCheck(args.Path) {
		return Result{IsError: true, Content: "Error: path not allowed by sandbox policy"}, nil
	}

	info, err := os.Stat(args.Path)
	if err != nil {
		msg := fmt.Sprintf("error accessing file: %v", err)
		if os.IsNotExist(err) {
			if suggestion := suggestFilePath(args.Path); suggestion != "" {
				msg += suggestion
			}
			// Vacated-path hint (#5026): this tracked path disappeared during a
			// run_command in this session. Enrich not-found with the move hint
			// and clear the vacancy marker so a subsequent intentional write
			// proceeds as fresh creation (the acknowledgment route).
			if defaultFileTracker.VacancyCheck(args.Path) {
				defaultFileTracker.ClearVacated(args.Path)
				msg += "\nNote: this path was vacated by a move/rm during this session (see recent run_command renames). The vacancy has been acknowledged; writing here again will create a fresh file."
			}
		}
		return Result{IsError: true, Content: msg}, nil
	}
	if info.Size() > maxFileSize {

		if image.IsImageFile(args.Path) {
			return Result{IsError: true, Content: fmt.Sprintf(
				"%s is an image (%d MB) - too large for multimodal decode; image range reading is not supported. Downscale the file externally if you need its contents.",
				filepath.Base(args.Path), info.Size()/(1024*1024))}, nil
		}
		if extract.IsDocumentFile(args.Path) {
			return Result{IsError: true, Content: fmt.Sprintf(
				"%s is a document (%s, %d MB) - too large for text extraction; range reading is not supported for extracted documents. Extract the relevant section externally first.",
				filepath.Base(args.Path), filepath.Ext(args.Path), info.Size()/(1024*1024))}, nil
		}
		if args.Offset > 0 || args.Limit > 0 {

			text, err := readFileRangeStreaming(args.Path, args.Offset, args.Limit, readFileRangeOptions{
				defaultLimit: maxOutputLines,
				moreHint:     "Use read_file with offset/limit for more.",
			})
			if err != nil {
				return Result{IsError: true, Content: err.Error()}, nil
			}

			defaultFileTracker.RecordRead(args.Path)
			text += CheckContentForConflicts(text)
			return Result{Content: text}, nil
		}

		lineCount := countFileLines(args.Path)
		return Result{IsError: true, Content: fmt.Sprintf(
			"file too large (%d MB, ~%d lines). Use read_file with offset and limit for range reading (e.g. offset=1 limit=500 to read the first 500 lines).",
			info.Size()/(1024*1024), lineCount,
		)}, nil
	}

	data, err := os.ReadFile(args.Path)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("error reading file: %v", err)}, nil
	}

	if image.IsImageFile(args.Path) {
		img, err := image.Decode(data)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("error decoding image: %v", err)}, nil
		}
		// Model-bound copy: long edge capped, JPEG (see image.FitForModel).
		img = image.FitForModel(img)
		b64 := image.EncodeBase64(img)
		return Result{
			Content: image.Placeholder(filepath.Base(args.Path), img),
			Images: []ResultImage{{
				MIME:       img.MIME,
				Base64:     b64,
				Width:      img.Width,
				Height:     img.Height,
				SourcePath: args.Path,
			}},
		}, nil
	}

	text, err := readTextContentFromBytes(args.Path, data, args.Offset, args.Limit, readFileRangeOptions{
		defaultLimit: maxOutputLines,
		moreHint:     "Use read_file with offset/limit for more.",
	})
	if err != nil {
		return Result{IsError: true, Content: err.Error()}, nil
	}

	defaultFileTracker.RecordRead(args.Path)

	text += CheckContentForConflicts(string(data))

	return Result{Content: text}, nil
}

func detectIndentStyle(content string) string {
	tabs, spaces := 0, 0
	lines := strings.Split(content, "\n")
	limit := len(lines)
	if limit > 200 {
		limit = 200
	}
	for _, line := range lines[:limit] {
		if len(line) == 0 || (line[0] != ' ' && line[0] != '\t') {
			continue
		}
		if line[0] == '\t' {
			tabs++
		} else {
			i := 0
			for i < len(line) && line[i] == ' ' {
				i++
			}
			if i >= 2 {
				spaces++
			}
		}
	}
	total := tabs + spaces
	if total == 0 {
		return ""
	}
	if tabs > spaces {
		return "indent: tab"
	}

	widths := map[int]int{}
	for _, line := range lines[:limit] {
		if len(line) == 0 || line[0] != ' ' {
			continue
		}
		i := 0
		for i < len(line) && line[i] == ' ' {
			i++
		}
		if i >= 2 {
			widths[i]++
		}
	}
	if len(widths) == 0 {
		return "indent: spaces"
	}

	allWidths := make([]int, 0, len(widths))
	for w := range widths {
		allWidths = append(allWidths, w)
	}
	g := allWidths[0]
	for _, w := range allWidths[1:] {
		g = gcd(g, w)
	}
	if g < 2 {
		g = 2
	}
	return fmt.Sprintf("indent: %d spaces", g)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func detectEncoding(data []byte) string {
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		return "encoding: UTF-8 BOM"
	}
	for _, b := range data[:min(len(data), 512)] {
		if b == 0 {
			return "encoding: binary/UTF-16"
		}
	}
	return ""
}
