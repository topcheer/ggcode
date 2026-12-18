package image

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// pngWithHeader builds a PNG whose IHDR declares width x height but whose
// only chunk is the header: DecodeConfig succeeds, a full decode would
// allocate width*height*4 bytes before hitting the missing IDAT.
func pngWithHeader(t *testing.T, width, height int) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Write([]byte("\x89PNG\r\n\x1a\n"))
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(height))
	ihdr[8] = 8
	ihdr[9] = 6 // RGBA
	writeChunk := func(typ string, payload []byte) {
		var hdr [8]byte
		binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
		copy(hdr[4:8], typ)
		buf.Write(hdr[:])
		buf.Write(payload)
		var crc [4]byte
		body := append([]byte(typ), payload...)
		binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(body))
		buf.Write(crc[:])
	}
	writeChunk("IHDR", ihdr)
	return buf.Bytes()
}

// A ~100 KB PNG declaring 65535x65535 used to reach image.Decode, which
// allocates the full RGBA bitmap up front (~17 GB) and OOM-kills the process.
func TestDecodeRejectsPixelBombHeader(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
	}{
		{"png 10000x10000", 10000, 10000},
		{"png 65535x65535", 65535, 65535},
	} {
		data := pngWithHeader(t, tc.width, tc.height)
		img, err := Decode(data)
		if err == nil {
			t.Fatalf("%s: Decode accepted a %dx%d header (would allocate %d bytes)", tc.name, tc.width, tc.height, uint64(tc.width)*uint64(tc.height)*4)
		}
		if !strings.Contains(err.Error(), "pixel limit") {
			t.Fatalf("%s: error = %v, want the pixel-limit rejection (got a decoder error instead: the bomb reached image.Decode)", tc.name, err)
		}
		if img.Data != nil {
			t.Fatalf("%s: rejected image returned data", tc.name)
		}
	}
}

// The cap must be a cap, not a ban: ordinary images still decode.
func TestDecodeAcceptsNormalImages(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 4, 3))
	src.Set(0, 0, color.RGBA{R: 0xff, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatalf("encoding fixture: %v", err)
	}
	img, err := Decode(buf.Bytes())
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if img.Width != 4 || img.Height != 3 {
		t.Fatalf("decoded %dx%d, want 4x3", img.Width, img.Height)
	}
	if img.MIME != MIMEPNG {
		t.Fatalf("MIME = %q, want %q", img.MIME, MIMEPNG)
	}
}

// The exact boundary is inclusive: MaxPixels itself is still accepted.
func TestCheckPixelBudget(t *testing.T) {
	if err := checkPixelBudget(MaxPixels, 1); err != nil {
		t.Fatalf("MaxPixels rejected: %v", err)
	}
	if err := checkPixelBudget(MaxPixels+1, 1); err == nil {
		t.Fatal("MaxPixels+1 accepted, want rejection")
	}
	// int64 math: 65535*65535 overflows neither int32 nor the product check.
	if err := checkPixelBudget(65535, 65535); err == nil {
		t.Fatal("65535x65535 accepted, want rejection")
	}
	if err := checkPixelBudget(0, 0); err != nil {
		t.Fatalf("zero dimensions should be left to the decoder, got %v", err)
	}
}

// WebP has no registered decoder, so DecodeConfig fails and Decode falls back
// to passing the raw bytes through. The same pixel budget applies to the
// dimensions parsed from the RIFF header.
func TestWebPFallbackAppliesPixelBudget(t *testing.T) {
	build := func(fourcc string, payload []byte) []byte {
		var buf bytes.Buffer
		buf.WriteString("RIFF")
		var size [4]byte
		// RIFF size counts everything after this field: "WEBP" + chunk header + payload.
		binary.LittleEndian.PutUint32(size[:], uint32(4+8+len(payload)))
		buf.Write(size[:])
		buf.WriteString("WEBP")
		buf.WriteString(fourcc)
		var chunkSize [4]byte
		binary.LittleEndian.PutUint32(chunkSize[:], uint32(len(payload)))
		buf.Write(chunkSize[:])
		buf.Write(payload)
		return buf.Bytes()
	}

	// VP8X: 10-byte payload, canvas width-1 / height-1 as 24-bit LE.
	bomb := build("VP8X", []byte{0x00, 0, 0, 0, 0xff, 0xff, 0xff, 0x00, 0xff, 0xff, 0xff})
	if _, err := Decode(bomb); err == nil || !strings.Contains(err.Error(), "pixel limit") {
		t.Fatalf("VP8X 16Mx16M canvas: err = %v, want the pixel-limit rejection", err)
	}

	small := build("VP8X", []byte{0x00, 0, 0, 0, 0x0f, 0x00, 0x00, 0x0f, 0x00, 0x00})
	img, err := Decode(small)
	if err != nil {
		t.Fatalf("VP8X 16x16 canvas rejected: %v", err)
	}
	if img.MIME != MIMEWEBP || !bytes.Equal(img.Data, small) {
		t.Fatalf("small WebP must still pass through unchanged, got %+v", img)
	}
}

func TestWebPDimensions(t *testing.T) {
	// VP8L: 0x2f signature, then width-1 (14 bits) | height-1 (14 bits).
	// bits = 3 | 2<<14 = 0x8003 -> 4x3.
	vp8l := []byte("RIFF\x11\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f\x03\x80\x00\x00")
	w, h, ok := webpDimensions(vp8l)
	if !ok || w != 4 || h != 3 {
		t.Fatalf("VP8L dimensions = %dx%d ok=%v, want 4x3", w, h, ok)
	}

	vp8x := []byte("RIFF\x16\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00\x63\x00\x00\x63\x00\x00")
	w, h, ok = webpDimensions(vp8x)
	if !ok || w != 100 || h != 100 {
		t.Fatalf("VP8X dimensions = %dx%d ok=%v, want 100x100", w, h, ok)
	}

	if _, _, ok := webpDimensions([]byte("GIF89a....")); ok {
		t.Fatal("non-WebP data parsed as WebP")
	}
	if _, _, ok := webpDimensions(nil); ok {
		t.Fatal("empty data parsed as WebP")
	}
}
