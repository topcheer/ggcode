// Package ocr runs local, on-device text recognition on a screenshot and
// returns text boxes in image pixels. It is the fallback the desktop_control
// observation uses when an application exposes a sparse accessibility tree
// (Electron, Chromium, custom-rendered UIs).
package ocr

import (
	"context"
	"strings"
)

// Line is one recognized text run. X/Y/W/H are in IMAGE pixels with a
// top-left origin, so they map 1:1 onto the observation screenshot.
type Line struct {
	Text       string
	Confidence float64
	X, Y, W, H float64
}

// Available reports whether this platform has an OCR backend at all. It is
// cheap (binary lookup, no process launch) and safe to call per observation.
func Available() bool { return available() }

// RecognizeFile runs OCR on an image file. An empty result with a nil error
// means the image has no text; an error means the backend is missing or
// failed, which callers treat as "no OCR data", never as a failed action.
func RecognizeFile(ctx context.Context, path string) ([]Line, error) {
	return recognizeFile(ctx, path)
}

// GroupWordsByLine merges word boxes that share a baseline into one line box
// (Windows/Linux backends report words; Vision reports whole lines).
func GroupWordsByLine(words []Line) []Line {
	if len(words) == 0 {
		return nil
	}
	// Sort by Y then X with a simple insertion sort: word counts are small.
	for i := 1; i < len(words); i++ {
		for j := i; j > 0 && (words[j].Y < words[j-1].Y || (words[j].Y == words[j-1].Y && words[j].X < words[j-1].X)); j-- {
			words[j], words[j-1] = words[j-1], words[j]
		}
	}
	var out []Line
	for _, w := range words {
		if strings.TrimSpace(w.Text) == "" {
			continue
		}
		if n := len(out); n > 0 {
			last := &out[n-1]
			// Same line: vertical overlap of at least half of the shorter box
			// and the new word starts to the right of the previous one.
			if overlapRatio(last.Y, last.H, w.Y, w.H) >= 0.5 && w.X >= last.X {
				last.Text += " " + w.Text
				last.W = maxF(last.X+last.W, w.X+w.W) - last.X
				if w.Y < last.Y {
					last.Y = w.Y
				}
				last.H = maxF(last.Y+last.H, w.Y+w.H) - last.Y
				last.Confidence = (last.Confidence + w.Confidence) / 2
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

func overlapRatio(y1, h1, y2, h2 float64) float64 {
	top := maxF(y1, y2)
	bottom := minF(y1+h1, y2+h2)
	if bottom <= top {
		return 0
	}
	return (bottom - top) / minF(h1, h2)
}

func trimOutput(b []byte) []byte { return []byte(strings.TrimSpace(string(b))) }

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
