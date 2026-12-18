package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/image"
)

type ScreenshotTool struct {
	// SandboxCheck gates output_path / raw_output_path (write face) against
	// the workspace sandbox policy; nil = fail-open when no policy is
	// configured, matching sandboxFor semantics.
	SandboxCheck AllowedPathChecker
}

type screenshotParams struct {
	Action        string            `json:"action"`
	Window        string            `json:"window"`
	Display       int               `json:"display"`
	Region        *screenshotRegion `json:"region"`
	Cursor        bool              `json:"cursor"`
	DelayMs       int               `json:"delay_ms"`
	Format        string            `json:"format"`
	Quality       int               `json:"quality"`
	OutputPath    string            `json:"output_path"`
	RawOutputPath string            `json:"raw_output_path"`
	MaxWidth      int               `json:"max_width"`
	WaitChangeMs  int               `json:"wait_change_ms"`
	SinceSeq      uint64            `json:"since_seq"`
	Diff          bool              `json:"diff"`
}

type screenshotRegion struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

func (ScreenshotTool) Name() string { return "screenshot" }

// checkOutputPaths is the write-face gate for output_path / raw_output_path.
// Pure so it is unit-testable without capturing the screen. Nil checker =
// fail-open (no policy configured).
func (t ScreenshotTool) checkOutputPaths(params screenshotParams) (string, bool) {
	if t.SandboxCheck == nil {
		return "", false
	}
	for _, p := range []string{params.OutputPath, params.RawOutputPath} {
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		if !t.SandboxCheck(abs) {
			return fmt.Sprintf("screenshot output_path blocked by workspace sandbox: %s "+
				"(use a path inside the workspace)", abs), true
		}
	}
	return "", false
}

func (ScreenshotTool) Description() string {
	return "Capture a screenshot: full screen, specific display, window (by title/app), or region. Use action=list_displays or list_windows to discover targets. Returned as image for visual analysis. Change-aware options: wait_change_ms waits for the screen to change before capturing, diff adds a change summary against the previous watched frame, and since_seq waits for a change relative to an earlier watched capture's seq (both report a seq to pass to since_seq next time)."
}

func (ScreenshotTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "properties": {
    "action": {
      "type": "string",
      "enum": ["capture", "list_displays", "list_windows"],
      "description": "capture: take a screenshot (default). list_displays: list available monitors. list_windows: list capturable windows.",
      "default": "capture"
    },
    "window": {
      "type": "string",
      "description": "Capture this window. Matched by window title substring or application name (case-insensitive). Example: \"Safari\", \"VS Code\", \"terminal\". Use action=list_windows to find available windows."
    },
    "display": {
      "type": "integer",
      "description": "Monitor index (1-based). Default: primary display. Use action=list_displays to see available monitors.",
      "minimum": 1
    },
    "region": {
      "type": "object",
      "description": "Capture a specific screen region instead of full screen.",
      "properties": {
        "x": {"type": "integer", "minimum": 0},
        "y": {"type": "integer", "minimum": 0},
        "width": {"type": "integer", "minimum": 1},
        "height": {"type": "integer", "minimum": 1}
      },
      "required": ["x", "y", "width", "height"]
    },
    "cursor": {
      "type": "boolean",
      "description": "Include the mouse cursor in the capture. Default: false (cursor excluded).",
      "default": false
    },
    "delay_ms": {
      "type": "integer",
      "description": "Delay before capture in milliseconds. Useful for capturing UI states that change on hover or focus.",
      "minimum": 0,
      "default": 0
    },
    "format": {
      "type": "string",
      "enum": ["png", "jpeg"],
      "description": "Output image format. PNG is lossless (larger). JPEG is compressed (smaller, better for context efficiency). Default: png.",
      "default": "png"
    },
    "quality": {
      "type": "integer",
      "minimum": 1,
      "maximum": 100,
      "description": "JPEG quality (1-100). Only used when format=jpeg. Default: 85.",
      "default": 85
    },
    "output_path": {
      "type": "string",
      "description": "Save the finalized screenshot (after resize/format conversion) to this file path. If omitted, the screenshot is only returned inline for analysis."
    },
    "raw_output_path": {
      "type": "string",
      "description": "Save the raw, unprocessed screenshot (full resolution, original format) to this file path. Useful when a high-fidelity copy is needed alongside the compressed version sent to the LLM."
    },
    "max_width": {
      "type": "integer",
      "description": "Maximum width in pixels. If the screenshot is wider, it is auto-resized (maintaining aspect ratio). Default: 1920.",
      "default": 1920,
      "minimum": 100
    },
    "wait_change_ms": {
      "type": "integer",
      "description": "Wait up to this many milliseconds for the screen to change before capturing (polls the display, captures as soon as a change is detected). Useful right after an action instead of guessing a delay.",
      "minimum": 0,
      "default": 0
    },
    "since_seq": {
      "type": "integer",
      "description": "Wait for a change relative to an earlier watched screenshot's seq (seq is reported in the result). Implies waiting; uses wait_change_ms as the timeout (default 2000).",
      "minimum": 0
    },
    "diff": {
      "type": "boolean",
      "description": "Attach a change summary (changed / score / changed rectangle) against the previous watched frame. Captures with diff=true, wait_change_ms or since_seq report a seq you can pass to since_seq next time.",
      "default": false
    }
  }
}`)
}

func (t ScreenshotTool) Execute(ctx context.Context, input json.RawMessage) (Result, error) {
	var params screenshotParams
	if err := json.Unmarshal(input, &params); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("invalid parameters: %v", err)}, nil
	}

	action := params.Action
	if action == "" {
		action = "capture"
	}

	switch action {
	case "list_displays":
		return t.executeListDisplays()
	case "list_windows":
		return t.executeListWindows()
	case "capture":
		return t.executeCapture(ctx, params)
	default:
		return Result{IsError: true, Content: fmt.Sprintf("unknown action %q (use capture, list_displays, or list_windows)", action)}, nil
	}
}

func (t ScreenshotTool) executeCapture(ctx context.Context, params screenshotParams) (Result, error) {
	// Gate the write face before anything touches the screen: both output
	// paths are arbitrary file writes without it.
	if msg, blocked := t.checkOutputPaths(params); blocked {
		return Result{IsError: true, Content: msg}, nil
	}
	opts := image.ScreenshotOptions{
		Window:        params.Window,
		Display:       params.Display,
		Cursor:        params.Cursor,
		DelayMs:       params.DelayMs,
		Format:        params.Format,
		Quality:       params.Quality,
		OutputPath:    params.OutputPath,
		RawOutputPath: params.RawOutputPath,
		MaxWidth:      params.MaxWidth,
	}
	if params.Region != nil {
		opts.Region = &image.ScreenshotRegion{
			X:      params.Region.X,
			Y:      params.Region.Y,
			Width:  params.Region.Width,
			Height: params.Region.Height,
		}
	}

	// Screen-change watching: wait_change_ms / since_seq / diff.
	watch := params.WaitChangeMs > 0 || params.SinceSeq > 0 || params.Diff
	var watchBase *screenFrameRec
	var waitRes *watchWaitResult
	if watch && (params.WaitChangeMs > 0 || params.SinceSeq > 0) {
		if params.SinceSeq > 0 {
			rec, found := screenWatch.get(params.SinceSeq)
			if !found {
				latest := uint64(0)
				if last, has := screenWatch.latest(); has {
					latest = last.Seq
				}
				return Result{IsError: true, Content: fmt.Sprintf("since_seq %d is not in the frame history (latest seq %d); take a screenshot with diff=true first", params.SinceSeq, latest)}, nil
			}
			watchBase = &rec
		} else {
			// Baseline: the screen as it is right now, before waiting.
			thumb, w, h, pok := screenWatchProbeFn(ctx)
			if pok {
				watchBase = &screenFrameRec{At: time.Now(), Thumb: thumb, W: w, H: h}
			}
		}
		if watchBase != nil {
			wait := time.Duration(params.WaitChangeMs) * time.Millisecond
			if wait <= 0 {
				wait = screenWatchDefaultWait
			}
			res := screenWaitForChange(ctx, watchBase.Thumb, wait)
			waitRes = &res
		}
	}

	// In-process ScreenCaptureKit grab when available (darwin + Screen
	// Recording); window lookups and delays keep the screencapture CLI.
	result, ok := nativeScreenshotCapture(params, opts)
	if !ok {
		var err error
		result, err = image.CaptureScreen(opts)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("screenshot failed: %v", err)}, nil
		}
	}

	contentParts := []string{
		fmt.Sprintf("Screenshot captured: %dx%d %s",
			result.Image.Width, result.Image.Height, strings.ToUpper(result.Image.MIME)),
	}
	if params.Window != "" {
		contentParts = append(contentParts, fmt.Sprintf("window: %q", params.Window))
	}
	if params.Display > 0 {
		contentParts = append(contentParts, fmt.Sprintf("display: %d", params.Display))
	}
	if result.SavedPath != "" {
		contentParts = append(contentParts, fmt.Sprintf("saved: %s", result.SavedPath))
	}
	if params.RawOutputPath != "" {
		contentParts = append(contentParts, fmt.Sprintf("raw saved: %s", params.RawOutputPath))
	}

	// Register the watched frame so a follow-up call can pass its seq.
	watchNote := ""
	if watch {
		thumb, w, h := []uint8(nil), 0, 0
		if waitRes != nil && len(waitRes.Thumb) > 0 {
			thumb, w, h = waitRes.Thumb, waitRes.W, waitRes.H
		} else if t, tw, th, pok := screenWatchProbeFn(ctx); pok {
			thumb, w, h = t, tw, th
		}
		if watchBase == nil {
			if prev, has := screenWatch.latest(); has {
				watchBase = &prev
			}
		}
		seq := screenWatch.add(thumb, w, h, time.Now())
		watchNote = strings.TrimPrefix(watchSummary(seq, watchBase, thumb, w, h, waitRes), "\n")
	}

	img := result.Image
	b64 := image.EncodeBase64(img)
	resultImages := []ResultImage{{
		MIME:       img.MIME,
		Base64:     b64,
		Width:      img.Width,
		Height:     img.Height,
		SourcePath: result.SavedPath,
	}}

	content := strings.Join(contentParts, ", ")
	if watchNote != "" {
		content += "\n" + watchNote
	}
	return Result{
		Content: content,
		Images:  resultImages,
	}, nil
}

func (t ScreenshotTool) executeListDisplays() (Result, error) {
	displays, err := image.ListDisplays()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("listing displays failed: %v", err)}, nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Found %d display(s):\n\n", len(displays)))
	for _, d := range displays {
		primary := ""
		if d.IsPrimary {
			primary = " (primary)"
		}
		sb.WriteString(fmt.Sprintf("  Display %d%s: %dx%d at (%d,%d)", d.Index, primary, d.Width, d.Height, d.X, d.Y))
		if d.Name != "" {
			sb.WriteString(fmt.Sprintf(" — %s", d.Name))
		}
		sb.WriteString("\n")
	}

	return Result{Content: sb.String()}, nil
}

func (t ScreenshotTool) executeListWindows() (Result, error) {
	windows, err := image.ListWindows()
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("listing windows failed: %v", err)}, nil
	}

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Found %d capturable window(s):\n\n", len(windows)))
	for _, w := range windows {
		sb.WriteString(fmt.Sprintf("  [%d] %s — %s", w.ID, w.App, w.Title))
		if w.Width > 0 {
			sb.WriteString(fmt.Sprintf(" (%dx%d at %d,%d)", w.Width, w.Height, w.X, w.Y))
		}
		sb.WriteString("\n")
	}
	sb.WriteString("\nUse the window title or app name with the \"window\" parameter to capture it.")

	return Result{Content: sb.String()}, nil
}
