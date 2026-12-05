//go:build darwin

package ocr

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// macOS: the Vision framework's VNRecognizeTextRequest through JXA. Vision
// gives whole-line boxes with zh-Hans / en-US out of the box (no language
// pack to install), ~0.6 s for a small crop and ~2 s for a full 1080p
// screen. The CGImage cannot be bridged from JXA, so the request handler is
// built from the file URL instead.

const visionScript = `
ObjC.import('AppKit');
ObjC.import('Vision');
(function() {
  var path = %q;
  var ns = $.NSImage.alloc.initWithContentsOfFile(path);
  if (!ns) return JSON.stringify({error: 'cannot load image'});
  // Normalized boxes must be scaled by PIXEL dimensions: NSImage.size is in
  // points (a 144-DPI 2x screenshot reports half its pixel size).
  var W = ns.size.width, H = ns.size.height;
  try { var rep = ns.representations.objectAtIndex(0); if (rep.pixelsWide > 0) { W = rep.pixelsWide; H = rep.pixelsHigh; } } catch (e) {}
  var req = $.VNRecognizeTextRequest.alloc.init;
  req.recognitionLevel = 1; // accurate
  req.usesLanguageCorrection = true;
  req.recognitionLanguages = $(['zh-Hans', 'en-US']);
  var handler = $.VNImageRequestHandler.alloc.initWithURLOptions($.NSURL.fileURLWithPath(path), $({}));
  var ok = handler.performRequestsError($([req]), $());
  var results = req.results;
  var n = Number(results.count);
  var out = [];
  for (var i = 0; i < n && i < 400; i++) {
    try {
      var r = results.objectAtIndex(i);
      var bb = r.boundingBox;
      var cand = r.topCandidates(1).objectAtIndex(0);
      out.push({t: cand.string.js, c: Number(cand.confidence),
                x: bb.origin.x * W, y: (1 - bb.origin.y - bb.size.height) * H,
                w: bb.size.width * W, h: bb.size.height * H});
    } catch (e) {}
  }
  return JSON.stringify({ok: ok, lines: out});
})();
`

func available() bool { return true }

func recognizeFile(ctx context.Context, path string) ([]Line, error) {
	script := fmt.Sprintf(visionScript, strings.ReplaceAll(path, `\`, `\\`))
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "osascript", "-l", "JavaScript", "-e", script).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("vision ocr: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		Lines []struct {
			T string  `json:"t"`
			C float64 `json:"c"`
			X float64 `json:"x"`
			Y float64 `json:"y"`
			W float64 `json:"w"`
			H float64 `json:"h"`
		} `json:"lines"`
	}
	if err := json.Unmarshal(trimOutput(out), &res); err != nil {
		return nil, fmt.Errorf("vision ocr: decode: %w", err)
	}
	if res.Error != "" {
		return nil, fmt.Errorf("vision ocr: %s", res.Error)
	}
	lines := make([]Line, 0, len(res.Lines))
	for _, l := range res.Lines {
		if strings.TrimSpace(l.T) == "" {
			continue
		}
		lines = append(lines, Line{Text: l.T, Confidence: l.C, X: l.X, Y: l.Y, W: l.W, H: l.H})
	}
	return lines, nil
}
