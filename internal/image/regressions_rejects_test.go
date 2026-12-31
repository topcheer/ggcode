// rejects regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package image

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- from zz_issue3013_test.go ----

func TestIssue3013_GnomeGateRejectsExplicitDisplayIndexes(t *testing.T) {
	for _, display := range []int{1, 2, 3} {
		err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{Display: display})
		if err == nil {
			t.Fatalf("explicit Display=%d must be rejected for gnome-screenshot", display)
		}
		if !strings.Contains(err.Error(), "cannot select a display by index") {
			t.Fatalf("Display=%d error must name the per-display limitation, got: %v", display, err)
		}
	}
}

func TestIssue3013_GnomeGateAllowsImplicitDefault(t *testing.T) {

	if err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{Display: 0}); err != nil {
		t.Fatalf("implicit Display=0 must stay allowed, got: %v", err)
	}
}

func TestIssue3013_GnomeGateStillRejectsRegion(t *testing.T) {
	err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{
		Region: &ScreenshotRegion{X: 0, Y: 0, Width: 100, Height: 100},
	})
	if err == nil || !strings.Contains(err.Error(), "cannot capture a region") {
		t.Fatalf("explicit Region must keep being rejected, got: %v", err)
	}
}

// ---- from zz_issue555_test.go ----

func makeValidPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIssue555DecodeRejectsTruncatedPNG(t *testing.T) {
	valid := makeValidPNG(t, 64, 32)

	truncated := valid[:53]
	img, err := Decode(truncated)
	if err == nil {
		t.Fatalf("Decode accepted a truncated PNG (header ok, body corrupt): got %+v", img)
	}
	if !strings.Contains(err.Error(), "corrupt") && !strings.Contains(err.Error(), "truncated") {
		t.Errorf("expected corrupt/truncated error, got: %v", err)
	}
}

func TestIssue555DecodeAcceptsValidPNG(t *testing.T) {
	img, err := Decode(makeValidPNG(t, 64, 32))
	if err != nil {
		t.Fatalf("Decode rejected a valid PNG: %v", err)
	}
	if img.Width != 64 || img.Height != 32 {
		t.Errorf("dimensions = %dx%d, want 64x32", img.Width, img.Height)
	}
}

func TestIssue555DecodeRejectsCorruptPNGBody(t *testing.T) {
	valid := makeValidPNG(t, 16, 16)
	corrupt := make([]byte, len(valid))
	copy(corrupt, valid)

	for i := len(corrupt) / 2; i < len(corrupt)/2+16 && i < len(corrupt); i++ {
		corrupt[i] ^= 0xFF
	}
	if _, err := Decode(corrupt); err == nil {
		t.Fatal("Decode accepted a PNG with a corrupted body")
	}
}

func TestIssue555ReadFileFIFORejectsOversized(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "huge.png")
	if err := mkFifo(fifoPath); err != nil {
		t.Skipf("cannot create FIFO on this platform: %v", err)
	}

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		f, err := os.OpenFile(fifoPath, os.O_WRONLY, 0)
		if err != nil {
			return
		}
		defer f.Close()
		chunk := make([]byte, 512*1024)
		deadline := time.Now().Add(10 * time.Second)
		for written := 0; written < MaxSize+2*512*1024; {
			if time.Now().After(deadline) {
				return
			}
			n, err := f.Write(chunk)
			written += n
			if err != nil {
				return
			}
		}
	}()

	start := time.Now()
	_, err := ReadFile(fifoPath)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected too-large error for oversized FIFO")
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Errorf("expected too-large error, got: %v", err)
	}

	if elapsed > 8*time.Second {
		t.Errorf("ReadFile took %v to reject oversized FIFO; bounded read regressed", elapsed)
	}
	select {
	case <-writerDone:
	case <-time.After(2 * time.Second):

	}
}

func TestIssue555ReadFileFIFOAcceptsSmall(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "small.png")
	if err := mkFifo(fifoPath); err != nil {
		t.Skipf("cannot create FIFO on this platform: %v", err)
	}
	valid := makeValidPNG(t, 8, 8)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			f, err := os.OpenFile(fifoPath, os.O_WRONLY, 0)
			if err != nil {
				return
			}
			f.Write(valid)
			f.Close()
			return
		}
	}()

	img, err := ReadFile(fifoPath)
	wg.Wait()
	if err != nil {
		t.Fatalf("ReadFile rejected a small valid PNG via FIFO: %v", err)
	}
	if img.MIME != MIMEPNG || img.Width != 8 || img.Height != 8 {
		t.Errorf("image via FIFO = %+v, want 8x8 PNG", img)
	}
}

func TestIssue555DisplayScreenIndex(t *testing.T) {

	if idx, ok := displayScreenIndex(0); ok || idx != 0 {
		t.Errorf("displayScreenIndex(0) = %d,%v; want 0,false", idx, ok)
	}
	if idx, ok := displayScreenIndex(1); ok || idx != 0 {
		t.Errorf("displayScreenIndex(1) = %d,%v; want 0,false", idx, ok)
	}
	if idx, ok := displayScreenIndex(2); !ok || idx != 1 {
		t.Errorf("displayScreenIndex(2) = %d,%v; want 1,true", idx, ok)
	}
	if idx, ok := displayScreenIndex(3); !ok || idx != 2 {
		t.Errorf("displayScreenIndex(3) = %d,%v; want 2,true", idx, ok)
	}
}

func TestIssue555MatchWindowQueryExactFirst(t *testing.T) {
	windows := []WindowInfo{
		{ID: 10, Title: "Terminal", App: "gnome-terminal-server"},
		{ID: 20, Title: "Terminal — Drafts", App: "code"},
		{ID: 30, Title: "Report", App: "Terminal"},
	}

	id, err := matchWindowQuery(windows, "terminal")
	if err != nil {
		t.Fatal(err)
	}
	if id != 10 {
		t.Errorf("matchWindowQuery exact-title = %d, want 10", id)
	}

	if id, _ := matchWindowQuery(windows, "drafts"); id != 20 {
		t.Errorf("matchWindowQuery substring = %d, want 20", id)
	}

	if id, _ := matchWindowQuery(windows, "report"); id != 30 {
		t.Errorf("matchWindowQuery exact-title 'report' = %d, want 30", id)
	}

	if _, err := matchWindowQuery(windows, "nope"); err == nil {
		t.Error("expected error for unmatched query")
	}
}

// ---- from zz_issue975_test.go ----

const wmctrlLxOutput = "0x03c00007  0 hostname Navigator.firefox   Mozilla Firefox\n" +
	"0x04a0000b -1 hostname kitty                   kitty - main.go\n" +
	"0x05200003  0 hostname gnome-calculator.Gnome-calculator Calculator\n" +
	"0x0600000a  0 N/A\n" +
	"\n"

func TestParseWmctrlOutputPaddedColumns(t *testing.T) {
	windows := parseWmctrlOutput(wmctrlLxOutput)
	if len(windows) != 3 {
		t.Fatalf("got %d windows, want 3 (malformed lines dropped): %+v", len(windows), windows)
	}

	firefox := windows[0]
	if firefox.ID != 0x03c00007 {
		t.Errorf("firefox ID = %#x, want 0x03c00007", firefox.ID)
	}
	if firefox.App != "firefox" {
		t.Errorf("firefox App = %q, want \"firefox\" (double-space desktop padding)", firefox.App)
	}
	if firefox.Title != "Mozilla Firefox" {
		t.Errorf("firefox Title = %q, want \"Mozilla Firefox\"", firefox.Title)
	}

	kitty := windows[1]
	if kitty.ID != 0x04a0000b {
		t.Errorf("kitty ID = %#x, want 0x04a0000b", kitty.ID)
	}
	if kitty.App != "kitty" {
		t.Errorf("kitty App = %q, want \"kitty\"", kitty.App)
	}
	if kitty.Title != "kitty - main.go" {
		t.Errorf("kitty Title = %q, want \"kitty - main.go\" (class padding must not leak in)", kitty.Title)
	}

	calc := windows[2]
	if calc.App != "Gnome-calculator" {
		t.Errorf("calc App = %q, want \"Gnome-calculator\"", calc.App)
	}
	if calc.Title != "Calculator" {
		t.Errorf("calc Title = %q, want \"Calculator\"", calc.Title)
	}
}

func TestParseWmctrlLineSingleSpaceLine(t *testing.T) {

	w, ok := parseWmctrlLine("0x01a00001 0 host Term.term Title with  double  spaces")
	if !ok {
		t.Fatal("single-space line not parsed")
	}
	if w.App != "term" || w.Title != "Title with  double  spaces" {
		t.Errorf("App = %q, Title = %q; want term / preserved spacing", w.App, w.Title)
	}
}

const wlrrandrOutput = "eDP-1\n" +
	"  Position: 0,0\n" +
	"  Modes:\n" +
	"    1920x1080 px, 60.000000 Hz (preferred, current)\n" +
	"    1920x1080 px, 120.000000 Hz\n" +
	"DP-1\n" +
	"  Position: 1920,0\n" +
	"  Modes:\n" +
	"    2560x1440 px, 59.951000 Hz (current)\n" +
	"    3840x2160 px, 60.000000 Hz (preferred)\n" +
	"HDMI-A-1\n" +
	"  Physical size: 340x190 mm\n" +
	"  Modes:\n" +
	"    1280x720 px, 60.000000 Hz (preferred)\n" +
	"    1024x768 px, 60.000000 Hz\n"

func TestParseWlrrandrOutputModesBlock(t *testing.T) {
	displays := parseWlrrandrOutput(wlrrandrOutput)
	if len(displays) != 3 {
		t.Fatalf("got %d displays, want 3: %+v", len(displays), displays)
	}

	edp := displays[0]
	if edp.Name != "eDP-1" || edp.Index != 1 {
		t.Errorf("display 0 = %+v, want eDP-1 index 1", edp)
	}
	if edp.Width != 1920 || edp.Height != 1080 {
		t.Errorf("eDP-1 = %dx%d, want 1920x1080 (current mode preferred over first listed)", edp.Width, edp.Height)
	}
	if edp.X != 0 || edp.Y != 0 {
		t.Errorf("eDP-1 position = %d,%d, want 0,0", edp.X, edp.Y)
	}

	dp := displays[1]

	if dp.Width != 2560 || dp.Height != 1440 {
		t.Errorf("DP-1 = %dx%d, want 2560x1440 ((current) beats (preferred))", dp.Width, dp.Height)
	}
	if dp.X != 1920 || dp.Y != 0 {
		t.Errorf("DP-1 position = %d,%d, want 1920,0", dp.X, dp.Y)
	}

	hdmi := displays[2]

	if hdmi.Width != 1280 || hdmi.Height != 720 {
		t.Errorf("HDMI-A-1 = %dx%d, want 1280x720 (preferred fallback)", hdmi.Width, hdmi.Height)
	}
}

func TestParseWlrrandrModeLineRejectsNonModes(t *testing.T) {
	for _, line := range []string{
		"Modes:",
		"  Physical size: 340x190 mm",
		"Position: 1920,0",
		"Transform: normal",
		"1920x1080 px",
	} {
		if line == "1920x1080 px" {
			continue
		}
		if _, _, _, _, ok := parseWlrrandrModeLine(line); ok {
			t.Errorf("parseWlrrandrModeLine(%q) accepted a non-mode line", line)
		}
	}
	if _, _, isCurrent, isPreferred, ok := parseWlrrandrModeLine("1920x1080 px, 60.000000 Hz (preferred, current)"); !ok || !isCurrent || !isPreferred {
		t.Errorf("parseWlrrandrModeLine failed on a real mode line (ok=%v current=%v preferred=%v)", ok, isCurrent, isPreferred)
	}
}

func TestGnomeScreenshotUnsupportedOpts(t *testing.T) {
	if err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{}); err != nil {
		t.Errorf("plain full-screen capture must be allowed, got %v", err)
	}

	if err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{Display: 1}); err == nil {
		t.Error("explicit Display=1 must fail explicitly (cannot select output by index)")
	} else if !strings.Contains(err.Error(), "gnome-screenshot") {
		t.Errorf("Display=1 error should name the tool, got: %v", err)
	}
	if err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{Display: 0}); err != nil {
		t.Errorf("Display=0 (implicit primary default) must be allowed, got %v", err)
	}
	if err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{Display: 2}); err == nil {
		t.Error("Display>1 must fail explicitly (cannot select output by index)")
	} else if !strings.Contains(err.Error(), "gnome-screenshot") {
		t.Errorf("Display>1 error should name the tool, got: %v", err)
	}
	region := &ScreenshotRegion{X: 0, Y: 0, Width: 100, Height: 100}
	if err := gnomeScreenshotUnsupportedOpts(ScreenshotOptions{Region: region}); err == nil {
		t.Error("Region must fail explicitly (no non-interactive region capture)")
	}
}

func TestCreateTempScreenshotPathMkdirTempError(t *testing.T) {

	badDir := "/dev/null/ggcode-test"
	if filepath.Separator == '\\' {
		badDir = `Z:\definitely\not\a\dir`
	}
	t.Setenv("TMPDIR", badDir)

	rawPath, cleanup, err := createTempScreenshotPath(ScreenshotOptions{})
	if err == nil {
		cleanup()
		t.Fatalf("expected MkdirTemp failure with TMPDIR=%q, got path %q", badDir, rawPath)
	}
	if rawPath != "" {
		t.Errorf("rawPath = %q on error, want \"\" (old code returned a path under an empty dir)", rawPath)
	}
	cleanup()
}

func TestCreateTempScreenshotPathOutputPathShortCircuit(t *testing.T) {

	badDir := "/dev/null/ggcode-test"
	if filepath.Separator == '\\' {
		badDir = `Z:\definitely\not\a\dir`
	}
	t.Setenv("TMPDIR", badDir)

	rawPath, cleanup, err := createTempScreenshotPath(ScreenshotOptions{OutputPath: "/tmp/out.png"})
	if err != nil {
		t.Fatalf("OutputPath path should not touch TMPDIR, got %v", err)
	}
	if rawPath != "/tmp/out.png" {
		t.Errorf("rawPath = %q, want /tmp/out.png", rawPath)
	}
	cleanup()
}

func TestCreateTempScreenshotPathSuccess(t *testing.T) {
	rawPath, cleanup, err := createTempScreenshotPath(ScreenshotOptions{Format: "jpeg"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer cleanup()
	if !strings.HasSuffix(rawPath, ".jpg") {
		t.Errorf("jpeg path = %q, want .jpg suffix", rawPath)
	}
	if _, statErr := os.Stat(rawPath); statErr != nil {

		if _, dirErr := os.Stat(filepath.Dir(rawPath)); dirErr != nil {
			t.Errorf("temp dir missing: %v", dirErr)
		}
	}
	cleanup()
	if _, statErr := os.Stat(filepath.Dir(rawPath)); !os.IsNotExist(statErr) {
		t.Errorf("cleanup left temp dir %q behind", filepath.Dir(rawPath))
	}
}

func TestParseWlrrandrOutputScaleToLogical(t *testing.T) {
	out := "" +
		"HEADLESS-1 (focused)\n" +
		"  Position: 0,0\n" +
		"  Transform: normal\n" +
		"  Scale: 2.000000\n" +
		"  Modes:\n" +
		"    3840x2160 px, 60.000000 Hz (preferred, current)\n" +
		"HEADLESS-2\n" +
		"  Position: 1920,0\n" +
		"  Transform: normal\n" +
		"  Scale: 2.000000\n" +
		"  Modes:\n" +
		"    3840x2160 px, 60.000000 Hz (preferred, current)\n"
	displays := parseWlrrandrOutput(out)
	if len(displays) != 2 {
		t.Fatalf("expected 2 displays, got %d", len(displays))
	}
	for i, d := range displays {
		if d.Width != 1920 || d.Height != 1080 {
			t.Fatalf("#1258: display %d logical size = %dx%d, want 1920x1080 (physical 3840x2160 / scale 2)", i+1, d.Width, d.Height)
		}
	}
	if displays[1].X != 1920 || displays[1].Y != 0 {
		t.Fatalf("logical position = %d,%d, want 1920,0", displays[1].X, displays[1].Y)
	}
}

func TestParseWlrrandrOutputNoScaleUnchanged(t *testing.T) {
	out := "" +
		"HEADLESS-1\n" +
		"  Position: 0,0\n" +
		"  Modes:\n" +
		"    1920x1080 px, 60.000000 Hz (preferred, current)\n"
	displays := parseWlrrandrOutput(out)
	if len(displays) != 1 || displays[0].Width != 1920 || displays[0].Height != 1080 {
		t.Fatalf("scale-less output must stay 1920x1080, got %+v", displays)
	}
}

func TestParseWlrrandrOutputFractionalScale(t *testing.T) {
	out := "" +
		"HEADLESS-1\n" +
		"  Position: 0,0\n" +
		"  Scale: 1.250000\n" +
		"  Modes:\n" +
		"    2560x1600 px, 60.000000 Hz (preferred, current)\n"
	displays := parseWlrrandrOutput(out)
	if len(displays) != 1 || displays[0].Width != 2048 || displays[0].Height != 1280 {
		t.Fatalf("fractional scale: want 2048x1280, got %+v", displays)
	}
}
