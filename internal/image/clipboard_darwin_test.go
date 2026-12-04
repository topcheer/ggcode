//go:build darwin

package image

import (
	"bytes"
	"encoding/json"
	stdimage "image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// These tests drive the real ReadClipboardImages path (osascript + the JXA
// ObjC bridge + sips) against a NAMED pasteboard, so the user's clipboard is
// never touched: the reader honours GGCODE_CLIPBOARD_PASTEBOARD.

// setPasteboardSpec is the test-side JXA that populates a pasteboard with one
// item per spec entry; each entry maps a pasteboard type to either a file path
// (data is loaded and set) or, for public.file-url, a file:// URL string.
const setPasteboardSpec = `ObjC.import('AppKit');
ObjC.import('Foundation');
function run(argv) {
  var pb = $.NSPasteboard.pasteboardWithName($(argv[0]));
  pb.clearContents;
  var items = $.NSMutableArray.alloc.init;
  var spec = JSON.parse(argv[1]);
  for (var i = 0; i < spec.length; i++) {
    var item = $.NSPasteboardItem.alloc.init;
    for (var t in spec[i]) {
      if (t === 'public.file-url') { item.setStringForType($(spec[i][t]), $(t)); }
      else { item.setDataForType($.NSData.dataWithContentsOfFile($(spec[i][t])), $(t)); }
    }
    items.addObject(item);
  }
  pb.writeObjects(items);
  return 'ok';
}`

func requireOSAScript(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("osascript"); err != nil {
		t.Skip("osascript not available")
	}
}

func writeSolidPNG(t *testing.T, path string, w, h int, c color.RGBA) {
	t.Helper()
	img := stdimage.NewRGBA(stdimage.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func setNamedPasteboard(t *testing.T, name string, spec string) {
	t.Helper()
	out, err := exec.Command("osascript", "-l", "JavaScript", "-e", setPasteboardSpec, "--", name, spec).CombinedOutput()
	if err != nil {
		t.Fatalf("setting pasteboard %s: %v: %s", name, err, out)
	}
	t.Setenv(clipboardPasteboardEnv, name)
}

func fileURL(path string) string { return "file://" + path }

func TestReadClipboardImagesMultipleBitmapItems(t *testing.T) {
	requireOSAScript(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.png")
	b := filepath.Join(dir, "b.png")
	writeSolidPNG(t, a, 8, 6, color.RGBA{R: 255, A: 255})
	writeSolidPNG(t, b, 5, 7, color.RGBA{G: 255, A: 255})

	setNamedPasteboard(t, "ggcode-test-multi", `[
		{"public.png": `+jsonString(a)+`},
		{"public.png": `+jsonString(b)+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images, want 2", len(imgs))
	}
	if imgs[0].Width != 8 || imgs[0].Height != 6 || imgs[1].Width != 5 || imgs[1].Height != 7 {
		t.Fatalf("images out of order or wrong size: %dx%d, %dx%d", imgs[0].Width, imgs[0].Height, imgs[1].Width, imgs[1].Height)
	}
	if imgs[0].MIME != MIMEPNG || imgs[1].MIME != MIMEPNG {
		t.Fatalf("MIME = %s, %s; want %s", imgs[0].MIME, imgs[1].MIME, MIMEPNG)
	}
	if bytes.Equal(imgs[0].Data, imgs[1].Data) {
		t.Fatal("both images carry identical data; the second pasteboard item was not read")
	}

	// Legacy single-image API keeps returning the first one.
	first, err := ReadClipboard()
	if err != nil {
		t.Fatalf("ReadClipboard: %v", err)
	}
	if first.Width != 8 || first.Height != 6 {
		t.Fatalf("ReadClipboard returned %dx%d; want the first item 8x6", first.Width, first.Height)
	}
}

// Finder multi-select copy: one public.file-url item per file. A non-image
// file in the selection is skipped; the two images come through in order.
func TestReadClipboardImagesFinderFileURLItemsSkipNonImages(t *testing.T) {
	requireOSAScript(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.png")
	b := filepath.Join(dir, "b.png")
	pdf := filepath.Join(dir, "notes.pdf")
	writeSolidPNG(t, a, 4, 4, color.RGBA{B: 255, A: 255})
	writeSolidPNG(t, b, 9, 3, color.RGBA{R: 255, A: 255})
	if err := os.WriteFile(pdf, []byte("%PDF-1.4 not really"), 0o600); err != nil {
		t.Fatal(err)
	}

	setNamedPasteboard(t, "ggcode-test-files", `[
		{"public.file-url": `+jsonString(fileURL(a))+`},
		{"public.file-url": `+jsonString(fileURL(pdf))+`},
		{"public.file-url": `+jsonString(fileURL(b))+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images, want 2 (pdf skipped)", len(imgs))
	}
	if imgs[0].Width != 4 || imgs[1].Width != 9 {
		t.Fatalf("order wrong: %d, %d", imgs[0].Width, imgs[1].Width)
	}
}

// A public.file-url that points at a missing file (stale "copy image" from a
// browser) must fall through to the bitmap data on the same item.
func TestReadClipboardImagesStaleFileURLFallsBackToBitmap(t *testing.T) {
	requireOSAScript(t)
	dir := t.TempDir()
	a := filepath.Join(dir, "a.png")
	writeSolidPNG(t, a, 6, 6, color.RGBA{A: 255})

	setNamedPasteboard(t, "ggcode-test-stale", `[
		{"public.file-url": `+jsonString(fileURL(filepath.Join(dir, "missing.png")))+`, "public.png": `+jsonString(a)+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 1 || imgs[0].Width != 6 {
		t.Fatalf("got %+v, want one 6px image from the bitmap fallback", imgs)
	}
}

// Apps that only put public.tiff on the pasteboard (older image editors) are
// converted with sips; the item count is still honoured.
func TestReadClipboardImagesTIFFItemsConverted(t *testing.T) {
	requireOSAScript(t)
	if _, err := exec.LookPath("sips"); err != nil {
		t.Skip("sips not available")
	}
	dir := t.TempDir()
	a := filepath.Join(dir, "a.png")
	b := filepath.Join(dir, "b.png")
	writeSolidPNG(t, a, 3, 5, color.RGBA{R: 255, A: 255})
	writeSolidPNG(t, b, 7, 2, color.RGBA{G: 255, A: 255})
	aTiff := filepath.Join(dir, "a.tiff")
	bTiff := filepath.Join(dir, "b.tiff")
	for _, p := range [][2]string{{a, aTiff}, {b, bTiff}} {
		if out, err := exec.Command("sips", "-s", "format", "tiff", p[0], "--out", p[1]).CombinedOutput(); err != nil {
			t.Fatalf("sips: %v: %s", err, out)
		}
	}

	setNamedPasteboard(t, "ggcode-test-tiff", `[
		{"public.tiff": `+jsonString(aTiff)+`},
		{"public.tiff": `+jsonString(bTiff)+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != 2 {
		t.Fatalf("got %d images, want 2", len(imgs))
	}
	if imgs[0].MIME != MIMEPNG || imgs[1].MIME != MIMEPNG {
		t.Fatalf("TIFF items must come back as PNG, got %s/%s", imgs[0].MIME, imgs[1].MIME)
	}
	if imgs[0].Width != 3 || imgs[0].Height != 5 || imgs[1].Width != 7 || imgs[1].Height != 2 {
		t.Fatalf("sizes wrong: %dx%d, %dx%d", imgs[0].Width, imgs[0].Height, imgs[1].Width, imgs[1].Height)
	}
}

func TestReadClipboardImagesNoImages(t *testing.T) {
	requireOSAScript(t)
	setNamedPasteboard(t, "ggcode-test-text", `[
		{"public.utf8-plain-text": `+jsonString(writeTemp(t, "just text"))+`}
	]`)

	imgs, err := ReadClipboardImages()
	if err != ErrClipboardImageUnavailable {
		t.Fatalf("got (%d images, %v), want ErrClipboardImageUnavailable", len(imgs), err)
	}
	if _, err := ReadClipboard(); err != ErrClipboardImageUnavailable {
		t.Fatalf("ReadClipboard: %v, want ErrClipboardImageUnavailable", err)
	}
}

func TestReadClipboardImagesCap(t *testing.T) {
	requireOSAScript(t)
	dir := t.TempDir()
	spec := "["
	for i := 0; i < MaxClipboardImages+5; i++ {
		p := filepath.Join(dir, string(rune('a'+i))+".png")
		writeSolidPNG(t, p, 1+i, 1, color.RGBA{A: 255})
		if i > 0 {
			spec += ","
		}
		spec += `{"public.png": ` + jsonString(p) + `}`
	}
	spec += "]"
	setNamedPasteboard(t, "ggcode-test-cap", spec)

	imgs, err := ReadClipboardImages()
	if err != nil {
		t.Fatalf("ReadClipboardImages: %v", err)
	}
	if len(imgs) != MaxClipboardImages {
		t.Fatalf("got %d images, want the cap %d", len(imgs), MaxClipboardImages)
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "content.txt")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}
