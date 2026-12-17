//go:build linux && cgo

package x11

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
)

// TestDisplaysAreMonitorsInRoot: every reported monitor is a positive-size
// rectangle inside the root window, IDs are unique, and a single entry always
// equals the whole screen (the Xvfb/no-Xinerama fallback).
func TestDisplaysAreMonitorsInRoot(t *testing.T) {
	requireDisplay(t)
	list, err := Displays()
	if err != nil || len(list) == 0 {
		t.Fatalf("Displays: %v (n=%d)", err, len(list))
	}
	rootW, rootH, ok := rootGeometry()
	if !ok {
		t.Fatal("root geometry unavailable")
	}
	seen := map[uint32]bool{}
	for _, d := range list {
		if seen[d.ID] {
			t.Fatalf("duplicate display id %d", d.ID)
		}
		seen[d.ID] = true
		if d.WidthPt <= 0 || d.HeightPt <= 0 {
			t.Fatalf("display %d has empty size %vx%v", d.ID, d.WidthPt, d.HeightPt)
		}
		if d.X < 0 || d.Y < 0 || d.X+d.WidthPt > float64(rootW) || d.Y+d.HeightPt > float64(rootH) {
			t.Fatalf("display %d %+v lies outside the root window %dx%d", d.ID, d, rootW, rootH)
		}
		if d.Scale != 1 {
			t.Fatalf("display %d scale = %v, want 1 (X11 reports pixels)", d.ID, d.Scale)
		}
	}
	if len(list) == 1 && (list[0].X != 0 || list[0].Y != 0 || list[0].WidthPt != float64(rootW) || list[0].HeightPt != float64(rootH)) {
		t.Fatalf("single display %+v does not cover the root window %dx%d", list[0], rootW, rootH)
	}
}

// TestDisplaysMultiheadLayout runs only with GG_X11_MULTIHEAD set to the
// expected layout ("WxH+X+Y,WxH+X+Y"): a multi-monitor X server reports each
// monitor with its root origin, and each one grabs as its own image.
func TestDisplaysMultiheadLayout(t *testing.T) {
	want := os.Getenv("GG_X11_MULTIHEAD")
	if want == "" {
		t.Skip("set GG_X11_MULTIHEAD=WxH+X+Y,... on a multi-monitor X server")
	}
	requireDisplay(t)
	list, err := Displays()
	if err != nil {
		t.Fatalf("Displays: %v", err)
	}
	got := make([]string, 0, len(list))
	for _, d := range list {
		got = append(got, geometryString(d))
	}
	if strings.Join(got, ",") != want {
		t.Fatalf("layout = %s, want %s", strings.Join(got, ","), want)
	}
	if len(list) < 2 {
		t.Fatalf("need 2+ monitors, got %d", len(list))
	}
	if list[0].X == list[1].X && list[0].Y == list[1].Y {
		t.Fatalf("monitors share an origin %+v / %+v", list[0], list[1])
	}
	// The pointer selects the main display: move it into the second
	// monitor and MainDisplay must follow.
	if err := (&Input{}).Post(screen.Event{Kind: screen.EventMouseMove, HasPos: true, X: list[1].X + 5, Y: list[1].Y + 5}); err != nil {
		t.Fatalf("move pointer: %v", err)
	}
	main, err := MainDisplay()
	if err != nil {
		t.Fatalf("MainDisplay: %v", err)
	}
	if main.ID != list[1].ID {
		t.Fatalf("MainDisplay = %+v with the pointer on %+v", main, list[1])
	}
	// Each monitor grabs as its own rectangle (not a copy of the first).
	for _, d := range list {
		img, err := (&Grabber{}).Grab(t.Context(), d, 0)
		if err != nil {
			t.Fatalf("grab %+v: %v", d, err)
		}
		if b := img.Bounds(); b.Dx() != int(d.WidthPt) || b.Dy() != int(d.HeightPt) {
			t.Fatalf("monitor %d image %v, want %vx%v", d.ID, b, d.WidthPt, d.HeightPt)
		}
	}
}

func geometryString(d screen.DisplayGeometry) string {
	return strconv.Itoa(int(d.WidthPt)) + "x" + strconv.Itoa(int(d.HeightPt)) + "+" + strconv.Itoa(int(d.X)) + "+" + strconv.Itoa(int(d.Y))
}
