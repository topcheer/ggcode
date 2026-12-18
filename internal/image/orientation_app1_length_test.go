package image

import (
	"testing"
)

// An APP1 segment whose length field is 0 or 1 (below the 2 bytes the field
// itself occupies) produced data[i+4:end] with end < i+4 and panicked with
// "slice bounds out of range" on a crafted JPEG.
func TestEXIFAPP1ZeroOrOneLengthDoesNotPanic(t *testing.T) {
	cases := map[string][]byte{
		"len0": {0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		"len1": {0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		// fill byte before the marker, then a zero-length APP1
		"len0-after-fill": {0xFF, 0xD8, 0xFF, 0xFF, 0xFF, 0xE1, 0x00, 0x00, 0xFF, 0xD9},
		// after a JFIF header
		"len1-after-app0": {0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x04, 'J', 'F', 0xFF, 0xE1, 0x00, 0x01, 0x00, 0x00, 0xFF, 0xD9},
	}
	for name, data := range cases {
		data := data
		t.Run(name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s: PANIC: %v", name, r)
				}
			}()
			if got := exifOrientation(data); got != 1 {
				t.Fatalf("%s: orientation = %d, want 1 for a malformed APP1", name, got)
			}
			if got := jpegEXIFBlock(data); got != nil {
				t.Fatalf("%s: malformed APP1 must yield no TIFF block, got %v", name, got)
			}
		})
	}
}

// Well-formed segments right before the malformed one are still honoured.
func TestEXIFAPP1ValidSegmentBeforeMalformedOne(t *testing.T) {
	jpgData, err := encodeJPEGBytes(orientationSource(), 95)
	if err != nil {
		t.Fatal(err)
	}
	oriented := jpegWithOrientation(t, jpgData, 6)
	// append a malformed APP1 after the valid segment: the valid one wins
	withBad := append([]byte(nil), oriented...)
	withBad = append(withBad[:len(withBad)-2], 0xFF, 0xE1, 0x00, 0x00, 0xFF, 0xD9)
	if got := exifOrientation(withBad); got != 6 {
		t.Fatalf("orientation = %d, want 6 from the valid APP1 ahead of the malformed one", got)
	}
}
