//go:build linux && cgo

package x11

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/screen"
)

func requireDisplay(t *testing.T) {
	t.Helper()
	if _, err := Displays(); err != nil {
		t.Skipf("no X display: %v", err)
	}
}

func TestGrabScreen(t *testing.T) {
	requireDisplay(t)
	d, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	img, err := (&Grabber{}).Grab(context.Background(), d, 0)
	if err != nil {
		t.Fatalf("Grab: %v", err)
	}
	b := img.Bounds()
	if b.Dx() != int(d.WidthPt) || b.Dy() != int(d.HeightPt) {
		t.Fatalf("grabbed %dx%d, screen is %dx%d", b.Dx(), b.Dy(), int(d.WidthPt), int(d.HeightPt))
	}
	small, err := (&Grabber{}).Grab(context.Background(), d, 64)
	if err != nil {
		t.Fatalf("Grab small: %v", err)
	}
	if sb := small.Bounds(); max(sb.Dx(), sb.Dy()) != 64 {
		t.Fatalf("downscaled long edge = %d, want 64", max(sb.Dx(), sb.Dy()))
	}
}

func TestGrabSeesTestWindow(t *testing.T) {
	requireDisplay(t)
	// A white 300x200 window at (50,50) must show up in the grab: proves the
	// pixels are the live screen and not a stale or blank image.
	before := grabMeanLuma(t, 50, 50, 300, 200)
	if err := TestWindow(); err != nil {
		t.Fatalf("test window: %v", err)
	}
	time.Sleep(150 * time.Millisecond)
	after := grabMeanLuma(t, 50, 50, 300, 200)
	if after <= before+32 {
		t.Fatalf("white window did not brighten the grab: luma before %d after %d", before, after)
	}
}

func grabMeanLuma(t *testing.T, x, y, w, h int) int {
	t.Helper()
	raw, _, err := grabRect(x, y, w, h)
	if err != nil {
		t.Fatalf("grabRect: %v", err)
	}
	sum, n := 0, 0
	for i := 0; i+3 < len(raw); i += 4 * 97 {
		// BGRX: luma from B, G, R.
		sum += (int(raw[i])*11 + int(raw[i+1])*16 + int(raw[i+2])*5) / 32
		n++
	}
	return sum / max(n, 1)
}

func TestInputMovesCursorAndClicksTestWindow(t *testing.T) {
	requireDisplay(t)
	if err := TestWindow(); err != nil {
		t.Fatalf("test window: %v", err)
	}
	ox, oy, _ := CursorPosition()
	t.Cleanup(func() { _ = NewInput().Post(screen.Event{Kind: screen.EventMouseMove, HasPos: true, X: ox, Y: oy}) })

	in := NewInput()
	if err := in.Post(screen.Event{Kind: screen.EventMouseMove, HasPos: true, X: 100, Y: 80}); err != nil {
		t.Fatalf("move: %v", err)
	}
	if x, y, _ := CursorPosition(); x != 100 || y != 80 {
		t.Fatalf("cursor at (%v,%v), want (100,80)", x, y)
	}
	if err := in.Post(screen.Event{Kind: screen.EventMouseDown, HasPos: true, X: 100, Y: 80, Button: "left"}); err != nil {
		t.Fatalf("mouse_down: %v", err)
	}
	button, bx, by, ok := WaitButton(2000)
	if !ok {
		t.Fatal("click never reached the focused window")
	}
	if button != buttonLeft || bx != 100 || by != 80 {
		t.Fatalf("button %d at (%d,%d), want button 1 at (100,80)", button, bx, by)
	}
	_ = in.Post(screen.Event{Kind: screen.EventMouseUp, HasPos: true, X: 100, Y: 80, Button: "left"})
}

func TestInputKeysReachTestWindow(t *testing.T) {
	requireDisplay(t)
	if err := TestWindow(); err != nil {
		t.Fatalf("test window: %v", err)
	}
	in := NewInput()
	// Named key through the keysym table.
	if err := in.Post(screen.Event{Kind: screen.EventKeyDown, Key: "return"}); err != nil {
		t.Fatalf("return down: %v", err)
	}
	key, keysym, ok := WaitKey(2000)
	if !ok || key == 0 || keysym != 0xFF0D { // XK_Return
		t.Fatalf("got keycode %d keysym %#x ok=%v, want XK_Return", key, keysym, ok)
	}
	// A letter: the keycode bound to XK_a.
	_ = in.Post(screen.Event{Kind: screen.EventKeyDown, Key: "a"})
	key, keysym, ok = WaitKey(2000)
	if !ok || key == 0 || keysym != 'a' {
		t.Fatalf("got keycode %d keysym %#x ok=%v, want XK_a", key, keysym, ok)
	}
	// Unicode typing through the spare-keycode remap.
	if err := in.Post(screen.Event{Kind: screen.EventUnicode, Text: "é"}); err != nil {
		t.Fatalf("unicode: %v", err)
	}
	key, keysym, ok = WaitKey(2000)
	if !ok || keysym != 0xE9 {
		t.Fatalf("unicode keysym %#x ok=%v, want U+00E9", keysym, ok)
	}
	// Unknown key names are rejected before anything is posted.
	if err := in.Post(screen.Event{Kind: screen.EventKeyDown, Key: "nostripkey"}); err == nil {
		t.Fatal("unknown key should be an error")
	}
}

// TestInputUnicodeTypesKeyboardCharactersOnTheirKeycodes: a string of plain
// keyboard characters must arrive as exactly those characters, with letters
// on their own keycodes (uppercase via Shift), not through the spare-keycode
// remap. The remap for every letter made Firefox type CJK garbage for
// 'Ada Lovelace' while '7' was fine (screen-eval on Xvfb).
func TestInputUnicodeTypesKeyboardCharactersOnTheirKeycodes(t *testing.T) {
	requireDisplay(t)
	if err := TestWindow(); err != nil {
		t.Fatalf("test window: %v", err)
	}
	in := NewInput()
	// Reference keycodes; each key is released again, because the server
	// delivers no new KeyPress for a keycode that is still down.
	tap := func(key string) int {
		t.Helper()
		_ = in.Post(screen.Event{Kind: screen.EventKeyDown, Key: key})
		code, _, ok := WaitKey(2000)
		if !ok {
			t.Fatalf("reference %q never arrived", key)
		}
		_ = in.Post(screen.Event{Kind: screen.EventKeyUp, Key: key})
		return code
	}
	aKey := tap("a")
	sevenKey := tap("7")

	const text = "Ada 7"
	if err := in.Post(screen.Event{Kind: screen.EventUnicode, Text: text}); err != nil {
		t.Fatalf("unicode: %v", err)
	}
	var got []rune
	var raw []string
	codes := map[rune]int{}
	// Shift presses for uppercase letters arrive as key events of their own.
	modifier := func(ks uint64) bool { return ks >= 0xFFE1 && ks <= 0xFFEE }
	for len(got) < len(text) {
		key, keysym, ok := WaitKey(2000)
		raw = append(raw, fmt.Sprintf("%d/%#x", key, keysym))
		if !ok {
			t.Fatalf("only %q of %q arrived (events %s)", string(got), text, strings.Join(raw, " "))
		}
		if modifier(keysym) {
			continue
		}
		got = append(got, rune(keysym))
		codes[rune(keysym)] = int(key)
	}
	if string(got) != text {
		t.Fatalf("typed %q, want %q", string(got), text)
	}
	if codes['a'] != int(aKey) || codes['A'] != int(aKey) {
		t.Fatalf("'a'/'A' used keycodes %d/%d, want the keyboard's %d", codes['a'], codes['A'], aKey)
	}
	if codes['7'] != int(sevenKey) {
		t.Fatalf("'7' used keycode %d, want the keyboard's %d", codes['7'], sevenKey)
	}
}

func TestGrabIsNotBlank(t *testing.T) {
	requireDisplay(t)
	d, _ := MainDisplay()
	img, err := (&Grabber{}).Grab(context.Background(), d, 256)
	if err != nil {
		t.Fatalf("Grab: %v", err)
	}
	distinct := map[color.Color]bool{}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y += 5 {
		for x := b.Min.X; x < b.Max.X; x += 5 {
			distinct[img.At(x, y)] = true
		}
	}
	// An Xvfb root is one flat colour plus the (white) test windows drawn
	// by earlier tests, or a real desktop with many colours; both give > 1.
	if len(distinct) < 2 {
		t.Fatalf("grab shows %d distinct colour(s): blank or wrong pixel layout", len(distinct))
	}
}
