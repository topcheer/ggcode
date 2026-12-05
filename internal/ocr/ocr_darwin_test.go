//go:build darwin

package ocr

import (
	"context"
	"os"
	"os/exec"
	"testing"
)

// TestRecognizeFileLive runs Vision on a real screen crop (top-left 800x400
// of the primary display) and checks that the boxes are in image pixels with
// a top-left origin. Only with GGCODE_DESKTOP_E2E=1 (needs a desktop session).
func TestRecognizeFileLive(t *testing.T) {
	if os.Getenv("GGCODE_DESKTOP_E2E") != "1" {
		t.Skip("set GGCODE_DESKTOP_E2E=1 for the live Vision test")
	}
	if err := exec.Command("screencapture", "-x", "-R", "0,0,800,400", "/tmp/ggcode-ocr-live.png").Run(); err != nil {
		t.Skipf("screencapture unavailable: %v", err)
	}
	lines, err := RecognizeFile(context.Background(), "/tmp/ggcode-ocr-live.png")
	if err != nil {
		t.Fatalf("RecognizeFile: %v", err)
	}
	if len(lines) == 0 {
		t.Skip("no text on screen crop")
	}
	for _, l := range lines {
		if l.X < 0 || l.Y < 0 || l.X+l.W > 801 || l.Y+l.H > 401 {
			t.Fatalf("box outside the 800x400 image: %+v", l)
		}
	}
	t.Logf("%d lines; first: %+v", len(lines), lines[0])
}
