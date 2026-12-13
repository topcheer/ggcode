//go:build darwin

package image

import (
	"bytes"
	stdimage "image"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Finder "Copy" on an image file puts a public.file-url on the pasteboard. For
// a HEIC photo (every iPhone shot) and a TIFF that used to be the end of the
// road: image.Decode reads neither, so the paste failed with "unsupported
// image format" while the raw bitmap of the same format, copied from an app,
// went through. These tests copy real files through the real path
// (osascript + sips) on a named pasteboard.

func requireSips(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sips"); err != nil {
		t.Skip("sips not available")
	}
}

// sipsConvert writes src out in a format Go cannot encode.
func sipsConvert(t *testing.T, src, dst, format string) {
	t.Helper()
	if out, err := exec.Command("sips", "-s", "format", format, src, "--out", dst).CombinedOutput(); err != nil {
		t.Fatalf("sips -s format %s: %v: %s", format, err, out)
	}
}

func decodePasted(t *testing.T, img Image) stdimage.Image {
	t.Helper()
	dec, _, err := stdimage.Decode(bytes.NewReader(img.Data))
	if err != nil {
		t.Fatalf("decoding the pasted %s image: %v", img.MIME, err)
	}
	return dec
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r>>8 > 200 && g>>8 < 70 && b>>8 < 70
}

func isBlue(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return b>>8 > 200 && r>>8 < 70 && g>>8 < 70
}

// A HEIC file copied in Finder is pasted, as the JPEG the raw bitmap below it
// becomes; the PNG copied next to it is untouched.
func TestReadClipboardImagesFinderHEICFileIsPasted(t *testing.T) {
	requireOSAScript(t)
	requireSips(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.png")
	heic := filepath.Join(dir, "IMG_0001.HEIC") // iPhone naming, upper case
	b := filepath.Join(dir, "b.png")
	writeSolidPNG(t, src, 4, 4, color.RGBA{R: 255, A: 255})
	sipsConvert(t, src, heic, "heic")
	writeSolidPNG(t, b, 9, 3, color.RGBA{G: 255, A: 255})

	setNamedPasteboard(t, "ggcode-test-heic-file", `[
		{"public.file-url": `+jsonString(fileURL(heic))+`},
		{"public.file-url": `+jsonString(fileURL(b))+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images, want 2", len(imgs))
	}
	if imgs[0].MIME != MIMEJPEG || imgs[0].Width != 4 || imgs[0].Height != 4 {
		t.Fatalf("HEIC file: got %s %dx%d, want a 4x4 JPEG", imgs[0].MIME, imgs[0].Width, imgs[0].Height)
	}
	if imgs[1].MIME != MIMEPNG || imgs[1].Width != 9 || imgs[1].Height != 3 {
		t.Fatalf("PNG file: got %s %dx%d, want 9x3 PNG", imgs[1].MIME, imgs[1].Width, imgs[1].Height)
	}
	if !isRed(decodePasted(t, imgs[0]).At(2, 2)) {
		t.Fatal("the pasted HEIC is not the red square that was converted")
	}
}

// A photo taken in portrait orientation stores landscape pixels and carries
// the turn as an EXIF tag. sips keeps the tag and leaves the pixels alone, so
// the paste turns them: the image is reported and sent the way it was taken.
func TestReadClipboardImagesHEICOrientationIsBaked(t *testing.T) {
	requireOSAScript(t)
	requireSips(t)
	dir := t.TempDir()
	// Stored 40x24: the left half red, the right half blue.
	halves := stdimage.NewNRGBA(stdimage.Rect(0, 0, 40, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 40; x++ {
			if x < 20 {
				halves.Set(x, y, color.NRGBA{R: 255, A: 255})
			} else {
				halves.Set(x, y, color.NRGBA{B: 255, A: 255})
			}
		}
	}
	jpg, err := encodeJPEGBytes(halves, 95)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "oriented.jpg")
	if err := os.WriteFile(src, jpegWithOrientation(t, jpg, 6), 0o600); err != nil {
		t.Fatal(err)
	}
	heic := filepath.Join(dir, "portrait.heic")
	sipsConvert(t, src, heic, "heic")

	setNamedPasteboard(t, "ggcode-test-heic-orientation", `[
		{"public.file-url": `+jsonString(fileURL(heic))+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 1 {
		t.Fatalf("got %d images, want 1", len(imgs))
	}
	// Orientation 6 turns the 40x24 stored pixels 90 degrees clockwise.
	if imgs[0].Width != 24 || imgs[0].Height != 40 {
		t.Fatalf("got %dx%d, want the 24x40 the photo shows", imgs[0].Width, imgs[0].Height)
	}
	got := decodePasted(t, imgs[0])
	if !isRed(got.At(12, 10)) || !isBlue(got.At(12, 30)) {
		r1, g1, b1, _ := got.At(12, 10).RGBA()
		r2, g2, b2, _ := got.At(12, 30).RGBA()
		t.Fatalf("pixels not turned: top=%d,%d,%d bottom=%d,%d,%d; want red over blue", r1>>8, g1>>8, b1>>8, r2>>8, g2>>8, b2>>8)
	}
	if o := exifOrientation(imgs[0].Data); o != 1 {
		t.Fatalf("the pasted image still carries orientation %d; a consumer that honours the tag would turn it twice", o)
	}
}

// An app that puts the HEIC bitmap itself on the pasteboard (public.heic)
// gets the same JPEG: a PNG of a photo runs past the size limit.
func TestReadClipboardImagesHEICItemBecomesJPEG(t *testing.T) {
	requireOSAScript(t)
	requireSips(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.png")
	heic := filepath.Join(dir, "a.heic")
	writeSolidPNG(t, src, 5, 3, color.RGBA{B: 255, A: 255})
	sipsConvert(t, src, heic, "heic")

	setNamedPasteboard(t, "ggcode-test-heic-item", `[
		{"public.heic": `+jsonString(heic)+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 1 {
		t.Fatalf("got %d images, want 1", len(imgs))
	}
	if imgs[0].MIME != MIMEJPEG || imgs[0].Width != 5 || imgs[0].Height != 3 {
		t.Fatalf("got %s %dx%d, want a 5x3 JPEG", imgs[0].MIME, imgs[0].Width, imgs[0].Height)
	}
	if !isBlue(decodePasted(t, imgs[0]).At(2, 1)) {
		t.Fatal("the pasted HEIC is not the blue rectangle that was converted")
	}
}

// /image <path> reads the same files as the pasteboard: a HEIC photo and a
// TIFF go through ReadFile like any JPEG.
func TestReadFileConvertsHEICAndTIFF(t *testing.T) {
	requireSips(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.png")
	heic := filepath.Join(dir, "IMG_0001.heic")
	tiff := filepath.Join(dir, "scan.tiff")
	notes := filepath.Join(dir, "notes.pdf")
	broken := filepath.Join(dir, "broken.heic")
	writeSolidPNG(t, src, 4, 4, color.RGBA{R: 255, A: 255})
	sipsConvert(t, src, heic, "heic")
	sipsConvert(t, src, tiff, "tiff")
	for path, content := range map[string][]byte{notes: []byte("%PDF-1.4 not an image"), broken: []byte("not an image, whatever the name says")} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	img, err := ReadFile(heic)
	if err != nil || img.MIME != MIMEJPEG || img.Width != 4 || img.Height != 4 {
		t.Fatalf("ReadFile(heic) = %s %dx%d, %v; want a 4x4 JPEG", img.MIME, img.Width, img.Height, err)
	}
	if !isRed(decodePasted(t, img).At(2, 2)) {
		t.Fatal("the HEIC is not the red square that was converted")
	}
	if img, err = ReadFile(tiff); err != nil || img.MIME != MIMEPNG || img.Width != 4 || img.Height != 4 {
		t.Fatalf("ReadFile(tiff) = %s %dx%d, %v; want a 4x4 PNG", img.MIME, img.Width, img.Height, err)
	}
	if _, err = ReadFile(notes); err == nil {
		t.Fatal("a PDF was read as an image")
	}
	if _, err = ReadFile(broken); err == nil {
		t.Fatal("a file that only wears the .heic extension was read as an image")
	}
	if img, err = ReadFile(src); err != nil || img.MIME != MIMEPNG {
		t.Fatalf("ReadFile(png) = %s, %v; want the plain PNG read", img.MIME, err)
	}
}

// A TIFF file copied in Finder takes the route its raw bitmap already took.
func TestReadClipboardImagesFinderTIFFFileIsPasted(t *testing.T) {
	requireOSAScript(t)
	requireSips(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.png")
	tiff := filepath.Join(dir, "scan.tiff")
	writeSolidPNG(t, src, 6, 2, color.RGBA{G: 255, A: 255})
	sipsConvert(t, src, tiff, "tiff")

	setNamedPasteboard(t, "ggcode-test-tiff-file", `[
		{"public.file-url": `+jsonString(fileURL(tiff))+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 1 {
		t.Fatalf("got %d images, want 1", len(imgs))
	}
	if imgs[0].MIME != MIMEPNG || imgs[0].Width != 6 || imgs[0].Height != 2 {
		t.Fatalf("got %s %dx%d, want a 6x2 PNG", imgs[0].MIME, imgs[0].Width, imgs[0].Height)
	}
}

// A file that wears a convertible extension but is not an image is skipped
// like the PDF of a selection; the real photo next to it is pasted.
func TestReadClipboardImagesFinderSelectionSkipsBrokenConvertible(t *testing.T) {
	requireOSAScript(t)
	requireSips(t)
	dir := t.TempDir()
	src := filepath.Join(dir, "a.png")
	heic := filepath.Join(dir, "photo.heic")
	broken := filepath.Join(dir, "broken.heic")
	b := filepath.Join(dir, "b.png")
	writeSolidPNG(t, src, 4, 4, color.RGBA{R: 255, A: 255})
	sipsConvert(t, src, heic, "heic")
	if err := os.WriteFile(broken, []byte("this is not an image, whatever the name says"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSolidPNG(t, b, 9, 3, color.RGBA{G: 255, A: 255})

	setNamedPasteboard(t, "ggcode-test-broken-convertible", `[
		{"public.file-url": `+jsonString(fileURL(heic))+`},
		{"public.file-url": `+jsonString(fileURL(broken))+`},
		{"public.file-url": `+jsonString(fileURL(b))+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images, want 2 (the broken .heic skipped)", len(imgs))
	}
	if imgs[0].MIME != MIMEJPEG || imgs[1].MIME != MIMEPNG {
		t.Fatalf("got %s, %s; want JPEG then PNG", imgs[0].MIME, imgs[1].MIME)
	}
}
