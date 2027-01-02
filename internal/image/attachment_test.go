package image

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// tinyPNG returns a 2x2 PNG (the smallest image ValidateAttachment takes).
func tinyPNG(t *testing.T) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dot.png")
	writeTestPNG(t, path, 2, 2)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestValidateAttachment(t *testing.T) {
	png := tinyPNG(t)
	tooBig := append(append([]byte(nil), png...), make([]byte, MaxAttachmentBytes)...)
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"empty", nil, ErrNotImage},
		{"text", []byte("hello, not an image at all"), ErrNotImage},
		{"png", png, nil},
		{"over 10 MB", tooBig, ErrAttachmentTooLarge},
	}
	for _, tc := range tests {
		err := ValidateAttachment(tc.data)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: ValidateAttachment = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestSanitizeAttachmentName(t *testing.T) {
	tests := []struct{ name, mime, want string }{
		{"photo.jpg", MIMEJPEG, "photo.jpg"},
		// The extension follows the bytes: a "png" that is a JPEG.
		{"clipboard-0.png", MIMEJPEG, "clipboard-0.jpg"},
		{"clipboard-0", MIMEPNG, "clipboard-0.png"},
		// Path parts, parents, control characters and hidden dots go.
		{"../../etc/passwd", MIMEPNG, "passwd.png"},
		{`C:\\temp\\shot.png`, MIMEPNG, "shot.png"},
		{"..", MIMEPNG, "image.png"},
		{".hidden", MIMEPNG, "hidden.png"},
		{"bad\x01\x7fname.png", MIMEPNG, "badname.png"},
		{"", MIMEPNG, "image.png"},
	}
	for _, tc := range tests {
		if got := SanitizeAttachmentName(tc.name, tc.mime); got != tc.want {
			t.Errorf("SanitizeAttachmentName(%q, %s) = %q, want %q", tc.name, tc.mime, got, tc.want)
		}
	}
	long := strings.Repeat("长", 100) + ".png"
	got := SanitizeAttachmentName(long, MIMEPNG)
	if len(got) > attachmentNameMax || !strings.HasSuffix(got, ".png") || !utf8.ValidString(got) {
		t.Errorf("long name: %q (%d bytes) must be cut at a rune boundary under %d with its extension", got, len(got), attachmentNameMax)
	}
}

func TestSaveAttachmentWritesUnderDirAndResolveReadsBack(t *testing.T) {
	room := filepath.Join(t.TempDir(), "room")
	dir := AttachmentsDir(room)
	png := tinyPNG(t)
	path, err := SaveAttachment(dir, "../../escape.png", png)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != dir {
		t.Fatalf("attachment written to %s, want under %s", path, dir)
	}
	base := filepath.Base(path)
	if !strings.HasSuffix(base, "-escape.png") || strings.Contains(base, "..") {
		t.Fatalf("attachment name %q must end in the sanitized name", base)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("attachment mode = %v, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("attachments dir mode = %v, want 0700", dirInfo.Mode().Perm())
	}
	saved, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(saved, png) {
		t.Fatalf("attachment bytes differ: %v", err)
	}
	// ResolveAttachment takes the absolute path and the bare name; the
	// result is the same file.
	for _, ref := range []string{path, base} {
		got, err := ResolveAttachment(dir, ref)
		if err != nil {
			t.Fatalf("ResolveAttachment(%q): %v", ref, err)
		}
		if got != path {
			t.Errorf("ResolveAttachment(%q) = %q, want %q", ref, got, path)
		}
	}
}

func TestSaveAttachmentRefusesWhatMayNotAttach(t *testing.T) {
	dir := t.TempDir()
	if _, err := SaveAttachment(dir, "notes.txt", []byte("plain text")); !errors.Is(err, ErrNotImage) {
		t.Errorf("text: err = %v, want ErrNotImage", err)
	}
	if _, err := SaveAttachment("", "x.png", tinyPNG(t)); err == nil {
		t.Error("an empty dir must be refused")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("a refused attachment must not leave a file, got %v", entries)
	}
}

func TestResolveAttachmentRefusesEscapes(t *testing.T) {
	dir := AttachmentsDir(filepath.Join(t.TempDir(), "room"))
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, tinyPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveAttachment(dir, "in.png", tinyPNG(t)); err != nil {
		t.Fatal(err)
	}
	inside, err := SaveAttachment(dir, "second.jpg", tinyPNG(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.png")); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		ref  string
		want error
	}{
		{"empty", "", ErrUnsafeAttachmentPath},
		{"parent segment", "../outside.png", ErrUnsafeAttachmentPath},
		{"nested parent", "../../" + filepath.Base(filepath.Dir(dir)) + "/" + filepath.Base(outside), ErrUnsafeAttachmentPath},
		{"absolute outside", outside, ErrUnsafeAttachmentPath},
		{"symlink inside", "link.png", ErrUnsafeAttachmentPath},
		{"the directory", dir, ErrUnsafeAttachmentPath},
		{"missing", "nope.png", nil},
	}
	for _, tc := range tests {
		_, err := ResolveAttachment(dir, tc.ref)
		switch {
		case err == nil:
			t.Errorf("%s: ResolveAttachment(%q) succeeded, want a refusal", tc.name, tc.ref)
		case tc.want != nil && !errors.Is(err, tc.want):
			t.Errorf("%s: ResolveAttachment(%q) = %v, want %v", tc.name, tc.ref, err, tc.want)
		}
	}
	if got, err := ResolveAttachment(dir, inside); err != nil || got != inside {
		t.Errorf("a saved attachment resolves to itself: %q %v", got, err)
	}
}
