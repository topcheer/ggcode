package image

import (
	"bytes"
	"encoding/binary"
	stdimage "image"
	"image/color"
	"image/png"
	"testing"
)

func encodeTestPNG(t *testing.T, img stdimage.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Six pixels in the stored 3x2 image, six colours: position (x, y) holds
// orientationColors[y*3+x].
var orientationColors = [6]color.NRGBA{
	{R: 255, A: 255}, {G: 255, A: 255}, {B: 255, A: 255},
	{R: 255, G: 255, A: 255}, {G: 255, B: 255, A: 255}, {R: 255, B: 255, A: 255},
}

func orientationSource() stdimage.Image {
	src := stdimage.NewNRGBA(stdimage.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			src.Set(x, y, orientationColors[y*3+x])
		}
	}
	return src
}

// storedPixelFor gives the stored pixel shown at (x, y) of an image of w by h
// stored pixels with EXIF orientation o. Written from the definitions of the
// eight values, not from the code under test:
//
//	2 mirror horizontal   3 rotated 180     4 mirror vertical
//	5 transposed          6 rotated 90 CW   7 transverse   8 rotated 270 CW
func storedPixelFor(x, y, w, h, o int) (int, int) {
	switch o {
	case 2:
		return w - 1 - x, y
	case 3:
		return w - 1 - x, h - 1 - y
	case 4:
		return x, h - 1 - y
	case 5:
		return y, x
	case 6:
		return y, h - 1 - x
	case 7:
		return w - 1 - y, h - 1 - x
	case 8:
		return w - 1 - y, x
	}
	return x, y
}

func TestEXIFOrientation(t *testing.T) {
	pngData := encodeTestPNG(t, orientationSource())
	jpgData, err := encodeJPEGBytes(orientationSource(), 95)
	if err != nil {
		t.Fatal(err)
	}
	oriented := jpegWithOrientation(t, jpgData, 6)
	cases := []struct {
		name string
		data []byte
		want int
	}{
		{"png without eXIf", pngData, 1},
		{"png eXIf 8 (big-endian TIFF)", pngWithOrientation(t, pngData, 8), 8},
		{"png eXIf in front of IEND", pngWithTIFF(t, pngData, tiffOrientationBlock(binary.BigEndian, 3), true), 3},
		{"jpeg without Exif", jpgData, 1},
		{"jpeg Exif 6 (little-endian TIFF)", oriented, 6},
		{"jpeg Exif after an XMP APP1", jpegWithAPP1(t, oriented, []byte("http://ns.adobe.com/xap/1.0/\x00x")), 6}, // the XMP namespace identifier: a name in the segment, not a request
		{"jpeg eXIf block with another entry first", jpegWithAPP1(t, jpgData, append([]byte("Exif\x00\x00"), tiffWithPaddingEntry(binary.BigEndian, 4)...)), 4},
		{"jpeg orientation 0", jpegWithOrientation(t, jpgData, 0), 1},
		{"jpeg orientation 9", jpegWithOrientation(t, jpgData, 9), 1},
		{"jpeg cut inside the APP1 segment", oriented[:24], 1},
		{"png with a truncated chunk", pngWithOrientation(t, pngData, 6)[:40], 1},
		{"not an image", []byte("plain text on the pasteboard, long enough for a sniff"), 1},
		{"empty", nil, 1},
	}
	for _, tc := range cases {
		if got := exifOrientation(tc.data); got != tc.want {
			t.Errorf("%s: orientation = %d, want %d", tc.name, got, tc.want)
		}
	}
}

// tiffWithPaddingEntry builds a TIFF block whose IFD0 lists one unrelated
// entry before the Orientation entry.
func tiffWithPaddingEntry(order binary.ByteOrder, orientation uint16) []byte {
	b := make([]byte, 8+2+24+4)
	if order == binary.LittleEndian {
		copy(b, "II")
	} else {
		copy(b, "MM")
	}
	order.PutUint16(b[2:4], 42)
	order.PutUint32(b[4:8], 8)
	order.PutUint16(b[8:10], 2)
	order.PutUint16(b[10:12], 0x010F) // Make, an entry ahead of the one that counts
	order.PutUint16(b[12:14], 2)      // ASCII
	order.PutUint32(b[14:18], 1)
	order.PutUint16(b[22:24], 0x0112)
	order.PutUint16(b[24:26], 3)
	order.PutUint32(b[26:30], 1)
	order.PutUint16(b[30:32], orientation)
	return b
}

// Every orientation value turns the pixels the way a viewer that honours the
// tag shows them, and the tag is gone afterwards: upright is what gets pasted.
func TestUprightAppliesEveryOrientation(t *testing.T) {
	pngData := encodeTestPNG(t, orientationSource())
	for o := 1; o <= 8; o++ {
		got := upright(Image{Data: pngWithOrientation(t, pngData, uint16(o)), MIME: MIMEPNG, Width: 3, Height: 2})
		wantW, wantH := 3, 2
		if o >= 5 {
			wantW, wantH = 2, 3
		}
		if got.MIME != MIMEPNG || got.Width != wantW || got.Height != wantH {
			t.Fatalf("orientation %d: got %s %dx%d, want %dx%d PNG", o, got.MIME, got.Width, got.Height, wantW, wantH)
		}
		dec, err := decodeImageData(got.Data)
		if err != nil {
			t.Fatalf("orientation %d: decoding: %v", o, err)
		}
		for y := 0; y < wantH; y++ {
			for x := 0; x < wantW; x++ {
				sx, sy := storedPixelFor(x, y, 3, 2, o)
				if have, ok := color.NRGBAModel.Convert(dec.At(x, y)).(color.NRGBA); !ok || have != orientationColors[sy*3+sx] {
					t.Fatalf("orientation %d: pixel (%d,%d) = %v, want the stored pixel (%d,%d) = %v",
						o, x, y, have, sx, sy, orientationColors[sy*3+sx])
				}
			}
		}
		if tag := exifOrientation(got.Data); tag != 1 {
			t.Fatalf("orientation %d: the turned image still carries orientation %d", o, tag)
		}
	}
}

// A JPEG goes through a lossy encoder; the channels still tell the pixels
// apart when the turn is checked on blocks rather than single pixels.
func TestUprightTurnsJPEG(t *testing.T) {
	const block = 16
	src := stdimage.NewNRGBA(stdimage.Rect(0, 0, 3*block, 2*block))
	for y := 0; y < 2*block; y++ {
		for x := 0; x < 3*block; x++ {
			src.Set(x, y, orientationColors[(y/block)*3+x/block])
		}
	}
	jpg, err := encodeJPEGBytes(src, 95)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range []int{1, 6} {
		got := upright(Image{Data: jpegWithOrientation(t, jpg, uint16(o)), MIME: MIMEJPEG, Width: 3 * block, Height: 2 * block})
		wantW, wantH := 3*block, 2*block
		if o >= 5 {
			wantW, wantH = 2*block, 3*block
		}
		if got.MIME != MIMEJPEG || got.Width != wantW || got.Height != wantH {
			t.Fatalf("orientation %d: got %s %dx%d, want %dx%d JPEG", o, got.MIME, got.Width, got.Height, wantW, wantH)
		}
		dec, err := decodeImageData(got.Data)
		if err != nil {
			t.Fatalf("orientation %d: decoding: %v", o, err)
		}
		for by := 0; by < wantH/block; by++ {
			for bx := 0; bx < wantW/block; bx++ {
				sx, sy := storedPixelFor(bx, by, 3, 2, o)
				want := orientationColors[sy*3+sx]
				r, g, b, _ := dec.At(bx*block+block/2, by*block+block/2).RGBA()
				for _, c := range []struct {
					have uint32
					want uint8
				}{{r >> 8, want.R}, {g >> 8, want.G}, {b >> 8, want.B}} {
					on := c.want > 128
					if on && c.have < 170 || !on && c.have > 85 {
						t.Fatalf("orientation %d: block (%d,%d) channel = %d, want the stored block (%d,%d) channel %d",
							o, bx, by, c.have, sx, sy, c.want)
					}
				}
			}
		}
	}
}

// Without a tag there is nothing to turn: the image is returned as it is,
// not re-encoded.
func TestUprightLeavesUprightImagesAlone(t *testing.T) {
	for _, img := range []Image{
		{Data: encodeTestPNG(t, orientationSource()), MIME: MIMEPNG, Width: 3, Height: 2},
		{Data: mustJPEG(t), MIME: MIMEJPEG, Width: 3, Height: 2},
		{Data: []byte("GIF89a not really a gif"), MIME: MIMEGIF, Width: 1, Height: 1},
	} {
		got := upright(img)
		if !bytes.Equal(got.Data, img.Data) || &got.Data[0] != &img.Data[0] || got.MIME != img.MIME || got.Width != img.Width || got.Height != img.Height {
			t.Fatalf("a %s image without an orientation tag came back changed", img.MIME)
		}
	}
}

// A tag the data cannot back up (the pixels do not decode) is left alone
// rather than dropped.
func TestUprightKeepsImageItCannotDecode(t *testing.T) {
	bad := Image{Data: jpegWithOrientation(t, []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xFF, 0xD9}, 6), MIME: MIMEJPEG, Width: 3, Height: 2}
	if got := upright(bad); !bytes.Equal(got.Data, bad.Data) {
		t.Fatal("an image that does not decode was replaced")
	}
}

func mustJPEG(t *testing.T) []byte {
	t.Helper()
	data, err := encodeJPEGBytes(orientationSource(), 95)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
