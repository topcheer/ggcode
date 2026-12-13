package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/image"
)

// An attached image is handed on by its file name, so the extension follows
// the bytes: the JPEG a pasted HEIC photo became is not named .png.
func TestPersistClipboardImagesNamesFileByFormat(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	imgs := []image.Image{
		{Data: []byte{0xFF, 0xD8, 0xFF, 0xE0, 'j', 'p', 'g'}, MIME: image.MIMEJPEG, Width: 24, Height: 40},
		{Data: []byte{0x89, 'P', 'N', 'G'}, MIME: image.MIMEPNG, Width: 9, Height: 3},
		{Data: []byte("RIFF\x00\x00\x00\x00WEBP"), MIME: image.MIMEWEBP, Width: 1, Height: 1},
		{Data: []byte("GIF89a"), MIME: image.MIMEGIF, Width: 1, Height: 1},
	}
	wantExt := []string{".jpg", ".png", ".webp", ".gif"}

	msgs, err := persistClipboardImages(imgs)
	if err != nil {
		t.Fatalf("persistClipboardImages: %v", err)
	}
	if len(msgs) != len(imgs) {
		t.Fatalf("got %d attachments, want %d", len(msgs), len(imgs))
	}
	seen := map[string]bool{}
	for i, msg := range msgs {
		ext := strings.ToLower(filepath.Ext(msg.filename))
		if ext != wantExt[i] {
			t.Errorf("image %d (%s): named %q, want the extension %s", i, imgs[i].MIME, msg.filename, wantExt[i])
		}
		if seen[msg.filename] {
			t.Errorf("the name %q was handed out twice", msg.filename)
		}
		seen[msg.filename] = true
		if filepath.Base(msg.sourcePath) != msg.filename {
			t.Errorf("persisted as %q but attached as %q", msg.sourcePath, msg.filename)
		}
		data, err := os.ReadFile(msg.sourcePath)
		if err != nil || string(data) != string(imgs[i].Data) {
			t.Errorf("image %d: the persisted file does not hold the pasted bytes", i)
		}
	}
	if msgs[0].placeholder != "[Image: "+msgs[0].filename+", 24x40, 7B]" {
		t.Errorf("placeholder = %q", msgs[0].placeholder)
	}
}
