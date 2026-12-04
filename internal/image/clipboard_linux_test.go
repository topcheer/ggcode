//go:build linux

package image

import (
	"strings"
	"testing"
)

func TestParseClipboardTypesDeduplicatesWhitespace(t *testing.T) {
	got := parseClipboardTypes("text/plain\nimage/png\timage/png\nimage/jpeg\n")
	want := []string{"text/plain", "image/png", "image/jpeg"}
	if len(got) != len(want) {
		t.Fatalf("parseClipboardTypes length = %d, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("parseClipboardTypes[%d] = %q, want %q (all: %#v)", i, got[i], want[i], got)
		}
	}
}

func TestLinuxClipboardToolsMissingErrorWayland(t *testing.T) {
	t.Setenv("XDG_SESSION_TYPE", "wayland")
	err := linuxClipboardToolsMissingError()
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "Wayland") || !strings.Contains(msg, "wl-clipboard") {
		t.Fatalf("unexpected Wayland missing-tool message: %q", msg)
	}
}

func TestLinuxClipboardToolsMissingErrorX11(t *testing.T) {
	t.Setenv("XDG_SESSION_TYPE", "x11")
	err := linuxClipboardToolsMissingError()
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	if !strings.Contains(msg, "X11") || !strings.Contains(msg, "xclip") {
		t.Fatalf("unexpected X11 missing-tool message: %q", msg)
	}
}

func TestLinuxClipboardImageUnavailableErrorIncludesAvailableTypes(t *testing.T) {
	msg := linuxClipboardImageUnavailableError(false, false).Error()
	if !strings.Contains(msg, "PNG") || !strings.Contains(msg, "JPEG") || !strings.Contains(msg, "WebP") {
		t.Fatalf("expected supported image formats in message, got %q", msg)
	}
}

func TestBuildGrimCommandRegionFormat(t *testing.T) {

	cmd := buildGrimCommand("/tmp/shot.png", ScreenshotOptions{
		Region: &ScreenshotRegion{X: 100, Y: 200, Width: 800, Height: 600},
	})
	args := cmd.Args

	var gVal string
	for i, a := range args {
		if a == "-g" && i+1 < len(args) {
			gVal = args[i+1]
			break
		}
	}
	if gVal == "" {
		t.Fatal("expected -g flag in grim command")
	}
	want := "100,200,800x600"
	if gVal != want {
		t.Fatalf("grim -g value = %q, want %q", gVal, want)
	}
}

// Files copied in a file manager reach the clipboard as text/uri-list (one
// file:// per line) or the gnome variant with a leading "copy" action line.
func TestParseClipboardURIListExtractsLocalFiles(t *testing.T) {
	raw := "# comment\r\ncopy\r\nfile:///tmp/a.png\r\nfile:///tmp/with%20space%2Bplus.jpg\r\nhttps://example.com/x.png\r\nfile:///tmp/b.webp\r\n"
	got := parseClipboardURIList(raw)
	want := []string{"/tmp/a.png", "/tmp/with space+plus.jpg", "/tmp/b.webp"}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("path %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseClipboardURIListEmpty(t *testing.T) {
	if got := parseClipboardURIList(""); got != nil {
		t.Fatalf("got %q, want nil", got)
	}
	if got := parseClipboardURIList("file://%zz"); got != nil {
		t.Fatalf("invalid escape must be dropped, got %q", got)
	}
}
