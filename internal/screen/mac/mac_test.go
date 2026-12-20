//go:build darwin && cgo

package mac

import (
	"context"
	"image"
	"math"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/topcheer/ggcode/internal/screen"
)

func utf16Decode(units []uint16) []rune { return utf16.Decode(units) }

func TestFlags(t *testing.T) {
	tests := []struct {
		name string
		mods []string
		want uint64
	}{
		{"none", nil, 0},
		{"cmd", []string{"cmd"}, flagCmd},
		{"shift", []string{"shift"}, flagShift},
		{"cmd+shift", []string{"cmd", "shift"}, flagCmd | flagShift},
		{"ctrl+alt", []string{"ctrl", "alt"}, flagCtrl | flagAlt},
		{"alias command", []string{"command"}, flagCmd},
		{"alias control", []string{"control"}, flagCtrl},
		{"alias option", []string{"option"}, flagAlt},
		{"fn", []string{"fn"}, flagFn},
		{"unknown ignored", []string{"hyper"}, 0},
	}
	for _, tc := range tests {
		if got := Flags(tc.mods); got != tc.want {
			t.Errorf("%s: got 0x%x want 0x%x", tc.name, got, tc.want)
		}
	}
}

func TestKeyCode(t *testing.T) {
	tests := []struct {
		key        string
		wantCode   uint16
		wantExists bool
	}{
		{"return", 36, true},
		{"enter", 36, true},
		{"tab", 48, true},
		{"space", 49, true},
		{"delete", 51, true},
		{"backspace", 51, true},
		{"escape", 53, true},
		{"esc", 53, true},
		{"forwarddelete", 117, true},
		{"forward-delete", 117, true},
		{"forward delete", 117, true},
		{"left", 123, true},
		{"arrowleft", 123, true},
		{"arrow-left", 123, true},
		{"up", 126, true},
		{"pageup", 116, true},
		{"page-up", 116, true},
		{"f1", 122, true},
		{"f12", 111, true},
		{"a", 0, true},
		{"c", 8, true},
		{"0", 29, true},
		{"=", 24, true},
		{"+", 24, true},
		{"cmd", 55, true},
		{"shift", 56, true},
		{"alt", 58, true},
		{"ctrl", 59, true},
		{"hyper", 0, false},
		{"", 0, false},
	}
	for _, tc := range tests {
		code, ok := KeyCode(tc.key)
		if ok != tc.wantExists || (ok && code != tc.wantCode) {
			t.Errorf("KeyCode(%q): got %d,%v want %d,%v", tc.key, code, ok, tc.wantCode, tc.wantExists)
		}
	}
}

func TestUnicodeChunks(t *testing.T) {
	tests := []struct {
		name      string
		in        string
		wantLen   int
		wantUnits int
	}{
		{"empty", "", 0, 0},
		{"short", "hello", 1, 5},
		{"exact 20", strings.Repeat("a", 20), 1, 20},
		{"21 ascii", strings.Repeat("a", 21), 2, 21},
		{"10 emoji", strings.Repeat("😀", 10), 1, 20},
		{"11 emoji", strings.Repeat("😀", 11), 2, 22},
		{"19 + emoji + b", strings.Repeat("a", 19) + "😀b", 2, 22},
	}
	for _, tc := range tests {
		chunks := unicodeChunks(tc.in, screen.TypeChunkUnits)
		if len(chunks) != tc.wantLen {
			t.Errorf("%s: got %d chunks want %d", tc.name, len(chunks), tc.wantLen)
		}
		total := 0
		for i, c := range chunks {
			if len(c) > screen.TypeChunkUnits {
				t.Errorf("%s: chunk %d has %d units want <= %d", tc.name, i, len(c), screen.TypeChunkUnits)
			}
			total += len(c)
		}
		if total != tc.wantUnits {
			t.Errorf("%s: got %d units want %d", tc.name, total, tc.wantUnits)
		}
		// Rejoining the chunks must reproduce the input.
		var sb strings.Builder
		for _, c := range chunks {
			sb.WriteString(string(utf16Decode(c)))
		}
		if sb.String() != tc.in {
			t.Errorf("%s: chunks do not rejoin to the input", tc.name)
		}
	}
}

func TestPermissionsAndDisplays(t *testing.T) {
	p := Permissions()
	t.Logf("permissions: screenCapture=%v accessibility=%v", p.ScreenCapture, p.Accessibility)
	list, err := Displays()
	if err != nil {
		t.Fatalf("Displays: %v", err)
	}
	if len(list) == 0 {
		t.Fatal("Displays: got none want at least one")
	}
	for _, d := range list {
		if d.WidthPt <= 0 || d.HeightPt <= 0 {
			t.Errorf("display %d: bad size %vx%v", d.ID, d.WidthPt, d.HeightPt)
		}
		if d.Scale <= 0 {
			t.Errorf("display %d: bad scale %v", d.ID, d.Scale)
		}
		t.Logf("display %d: origin (%.0f,%.0f) %.0fx%.0f pt scale %.1f", d.ID, d.X, d.Y, d.WidthPt, d.HeightPt, d.Scale)
	}
	main, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	found := false
	for _, d := range list {
		if d.ID == main.ID {
			found = true
		}
	}
	if !found {
		t.Errorf("MainDisplay %d not in Displays list", main.ID)
	}
}

func TestCursorPosition(t *testing.T) {
	x, y, err := CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition: %v", err)
	}
	if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) {
		t.Errorf("CursorPosition: got %v,%v want finite", x, y)
	}
	t.Logf("cursor at %.1f,%.1f", x, y)
}

func TestInputPostsMouseAtCursor(t *testing.T) {
	if !Permissions().Accessibility {
		t.Skip("accessibility permission not granted")
	}
	// The test posts a move onto the cursor's own position and checks that
	// the cursor is still there. On a shared desktop somebody else may move
	// the mouse meanwhile; when the cursor is already in motion the check
	// cannot tell our post from their movement, so skip instead of failing.
	if cursorInMotion(150 * time.Millisecond) {
		t.Skip("cursor is being moved by someone else; retry when the desktop is idle")
	}
	x, y, err := CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition: %v", err)
	}
	in := NewInput()
	if in.Name() != "mac-cgevent" {
		t.Errorf("input name: got %q want mac-cgevent", in.Name())
	}
	// Plan a move onto the current cursor position: harmless and exercises the
	// full PlanEvents -> PostAll -> CGEvent path.
	m := screen.Mapping{ShotW: 1000, ShotH: 1000, WidthPt: 1000, HeightPt: 1000}
	cmd := screen.Command{Verb: "move", X: x - 0.5, Y: y - 0.5}
	evs, err := screen.PlanEvents(cmd, &m, &screen.HeldState{})
	if err != nil {
		t.Fatalf("PlanEvents: %v", err)
	}
	if err := screen.PostAll(context.Background(), in, evs); err != nil {
		t.Fatalf("PostAll: %v", err)
	}
	nx, ny, err := CursorPosition()
	if err != nil {
		t.Fatalf("CursorPosition after move: %v", err)
	}
	if math.Abs(nx-x) > 1 || math.Abs(ny-y) > 1 {
		if cursorInMotion(150 * time.Millisecond) {
			t.Skip("cursor moved during the test by someone else")
		}
		t.Errorf("cursor moved: got %.1f,%.1f want ~%.1f,%.1f", nx, ny, x, y)
	}
}

// cursorInMotion samples the pointer twice and reports whether it moved in
// between (another user or agent is driving the desktop).
func cursorInMotion(window time.Duration) bool {
	x1, y1, err := CursorPosition()
	if err != nil {
		return true
	}
	time.Sleep(window)
	x2, y2, err := CursorPosition()
	if err != nil {
		return true
	}
	return math.Abs(x2-x1) > 0.5 || math.Abs(y2-y1) > 0.5
}

func TestInputPostErrorsAndNoOps(t *testing.T) {
	in := NewInput()
	if err := in.Post(screen.Event{Kind: screen.EventKeyDown, Key: "hyper"}); err == nil {
		t.Error("unknown key: got nil error want error")
	}
	if err := in.Post(screen.Event{Kind: screen.EventUnicode, Text: ""}); err != nil {
		t.Errorf("empty unicode: got %v want nil", err)
	}
	if err := in.Post(screen.Event{Kind: screen.EventSleep, MS: 10}); err != nil {
		t.Errorf("sleep event: got %v want nil", err)
	}
	if err := in.Post(screen.Event{Kind: "bogus"}); err == nil {
		t.Error("bogus event kind: got nil error want error")
	}
}

func TestGrabberCapture(t *testing.T) {
	if !Permissions().ScreenCapture {
		t.Skip("screen recording permission not granted")
	}
	main, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	for _, backend := range []string{"sck", "auto"} {
		g := &Grabber{Backend: backend}
		start := time.Now()
		img, err := g.Grab(context.Background(), main, 640)
		elapsed := time.Since(start)
		if err != nil {
			t.Errorf("backend %s: %v", backend, err)
			continue
		}
		b := img.Bounds()
		if b.Dx() <= 0 || b.Dy() <= 0 || b.Dx() > 640 || b.Dy() > 640 {
			t.Errorf("backend %s: bounds %v want long edge <= 640", backend, b)
		}
		if _, ok := img.(*image.NRGBA); !ok {
			t.Errorf("backend %s: image type %T want *image.NRGBA", backend, img)
		}
		// Aspect ratio must match the logical display geometry.
		wantAspect := main.WidthPt / main.HeightPt
		gotAspect := float64(b.Dx()) / float64(b.Dy())
		if math.Abs(gotAspect-wantAspect) > 0.02 {
			t.Errorf("backend %s: aspect %.3f want %.3f", backend, gotAspect, wantAspect)
		}
		t.Logf("backend %s: %dx%d in %v", backend, b.Dx(), b.Dy(), elapsed)
	}
}

func TestCapturerWithNativeGrabber(t *testing.T) {
	if !Permissions().ScreenCapture {
		t.Skip("screen recording permission not granted")
	}
	main, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	c := screen.NewCapturer(&Grabber{}, main)
	c.MaxEdge = 640
	start := time.Now()
	f, err := c.CaptureOnce(context.Background())
	if err != nil {
		t.Fatalf("CaptureOnce: %v", err)
	}
	if f == nil {
		t.Fatal("CaptureOnce: got nil frame want first kept frame")
	}
	if !f.Changed || len(f.JPEG) == 0 || f.Width > 640 {
		t.Errorf("frame: changed=%v jpeg=%d %dx%d", f.Changed, len(f.JPEG), f.Width, f.Height)
	}
	t.Logf("capturer first frame: %dx%d jpeg=%d grab=%.1fms encode=%.1fms total=%v",
		f.Width, f.Height, len(f.JPEG), f.Meta["grab_ms"], f.Meta["encode_ms"], time.Since(start))
	// An immediate second grab of a still screen is skipped (no new frame).
	time.Sleep(30 * time.Millisecond)
	f2, err := c.CaptureOnce(context.Background())
	if err != nil {
		t.Fatalf("second CaptureOnce: %v", err)
	}
	if f2 != nil && !f2.Changed {
		t.Errorf("second frame kept without change: %+v", f2)
	}
	stats := c.Stats()
	t.Logf("capture stats: grabs=%d kept=%d failures=%d grab=%.1fms", stats.Grabs, stats.Kept, stats.Failures, stats.LastGrabMS)
}

func TestAXTree(t *testing.T) {
	if !Permissions().Accessibility {
		t.Skip("accessibility permission not granted")
	}
	opts := AXOptions{MaxDepth: 4, MaxNodes: 80, ChildCap: 40, Budget: 1500 * time.Millisecond}
	start := time.Now()
	res, err := AXTree(opts)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("AXTree: %v", err)
	}
	if res.App == "" {
		t.Error("AXTree: got empty app name want the frontmost app")
	}
	if res.PID <= 0 {
		t.Errorf("AXTree: got pid %d want > 0", res.PID)
	}
	t.Logf("AX tree: app=%q window=%q pid=%d elements=%d truncated=%v in %v", res.App, res.Window, res.PID, len(res.Elements), res.Truncated, elapsed)
	for i, el := range res.Elements {
		if i >= 3 {
			break
		}
		t.Logf("  element %d: role=%s label=%q frame=(%.0f,%.0f %.0fx%.0f) interactive=%v secure=%v", i, el.Role, el.Label, el.X, el.Y, el.W, el.H, el.Interactive, el.Secure)
	}
	app, err := FocusedApp()
	if err != nil {
		t.Fatalf("FocusedApp: %v", err)
	}
	if app.Name != res.App {
		t.Errorf("FocusedApp name %q != AXTree app %q", app.Name, res.App)
	}
}

func BenchmarkCursorPosition(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, _, err := CursorPosition(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPostMouseMove(b *testing.B) {
	if !Permissions().Accessibility {
		b.Skip("accessibility permission not granted")
	}
	x, y, err := CursorPosition()
	if err != nil {
		b.Fatal(err)
	}
	m := screen.Mapping{ShotW: 1000, ShotH: 1000, WidthPt: 1000, HeightPt: 1000}
	evs, err := screen.PlanEvents(screen.Command{Verb: "move", X: x - 0.5, Y: y - 0.5}, &m, &screen.HeldState{})
	if err != nil {
		b.Fatal(err)
	}
	in := NewInput()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := in.Post(evs[0]); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkGrabber(b *testing.B) {
	if !Permissions().ScreenCapture {
		b.Skip("screen recording permission not granted")
	}
	main, err := MainDisplay()
	if err != nil {
		b.Fatal(err)
	}
	for _, backend := range []string{"auto", "sck"} {
		b.Run(backend, func(b *testing.B) {
			g := &Grabber{Backend: backend}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := g.Grab(context.Background(), main, 1280); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkAXTree(b *testing.B) {
	if !Permissions().Accessibility {
		b.Skip("accessibility permission not granted")
	}
	opts := AXOptions{MaxDepth: 8, MaxNodes: 700, ChildCap: 80, Budget: 2500 * time.Millisecond}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := AXTree(opts); err != nil {
			b.Fatal(err)
		}
	}
}
