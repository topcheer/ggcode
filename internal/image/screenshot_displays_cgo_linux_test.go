//go:build linux && cgo

package image

import (
	"os"
	"testing"

	"github.com/topcheer/ggcode/internal/screen/x11"
)

// TestListDisplaysMatchesX11Backend: `display: N` resolves against the same
// Xinerama list the in-process capture uses, so the two must agree.
func TestListDisplaysMatchesX11Backend(t *testing.T) {
	if os.Getenv("DISPLAY") == "" {
		t.Skip("no $DISPLAY")
	}
	backend, err := x11.Displays()
	if err != nil {
		t.Skipf("no X display: %v", err)
	}
	list, err := ListDisplays()
	if err != nil {
		t.Fatalf("ListDisplays: %v", err)
	}
	if len(list) != len(backend) {
		t.Fatalf("ListDisplays returned %d displays, backend has %d", len(list), len(backend))
	}
	for i, d := range list {
		if d.Index != int(backend[i].ID) || d.X != int(backend[i].X) || d.Y != int(backend[i].Y) ||
			d.Width != int(backend[i].WidthPt) || d.Height != int(backend[i].HeightPt) {
			t.Fatalf("display %d = %+v, backend %+v", i, d, backend[i])
		}
	}
	if len(list) > 0 && !list[0].IsPrimary {
		t.Fatalf("first display %+v is not marked primary", list[0])
	}
}
