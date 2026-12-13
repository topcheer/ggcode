package image

import "testing"

func TestExtensionForMIME(t *testing.T) {
	for mime, want := range map[string]string{
		MIMEJPEG:     ".jpg",
		MIMEPNG:      ".png",
		MIMEGIF:      ".gif",
		MIMEWEBP:     ".webp",
		"":           ".png",
		"image/avif": ".png",
	} {
		if got := ExtensionForMIME(mime); got != want {
			t.Errorf("ExtensionForMIME(%q) = %q, want %q", mime, got, want)
		}
	}
}
