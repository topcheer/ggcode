package image

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"testing"
)

// Test-side writers for the two carriers of an EXIF orientation tag. Go's
// encoders write neither, and no code under test writes one either: these
// build the smallest valid block so a test can hand the reader a real one.

// tiffOrientationBlock builds the smallest TIFF block: a header, and an IFD0
// with the single Orientation entry (tag 0x0112, SHORT).
func tiffOrientationBlock(order binary.ByteOrder, orientation uint16) []byte {
	b := make([]byte, 26)
	if order == binary.LittleEndian {
		copy(b, "II")
	} else {
		copy(b, "MM")
	}
	order.PutUint16(b[2:4], 42)
	order.PutUint32(b[4:8], 8) // IFD0 starts right after the header
	order.PutUint16(b[8:10], 1)
	order.PutUint16(b[10:12], 0x0112)
	order.PutUint16(b[12:14], 3)
	order.PutUint32(b[14:18], 1)
	order.PutUint16(b[18:20], orientation)
	return b // bytes 20..25 are the zero next-IFD offset
}

// jpegWithOrientation inserts an APP1 "Exif" segment carrying orientation
// into encoded JPEG data, behind the JFIF header when the encoder wrote one.
func jpegWithOrientation(t *testing.T, data []byte, orientation uint16) []byte {
	t.Helper()
	return jpegWithAPP1(t, data, append([]byte("Exif\x00\x00"), tiffOrientationBlock(binary.LittleEndian, orientation)...))
}

// jpegWithAPP1 inserts an APP1 segment with the given payload at the head of
// the JPEG's segments.
func jpegWithAPP1(t *testing.T, data, payload []byte) []byte {
	t.Helper()
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		t.Fatal("jpegWithAPP1: not a JPEG")
	}
	seg := make([]byte, 4+len(payload))
	seg[0], seg[1] = 0xFF, 0xE1
	binary.BigEndian.PutUint16(seg[2:4], uint16(2+len(payload)))
	copy(seg[4:], payload)
	at := 2
	if data[2] == 0xFF && data[3] == 0xE0 {
		if l := int(binary.BigEndian.Uint16(data[4:6])); 4+l < len(data) {
			at = 4 + l
		}
	}
	out := make([]byte, 0, len(data)+len(seg))
	out = append(out, data[:at]...)
	out = append(out, seg...)
	return append(out, data[at:]...)
}

// pngWithOrientation inserts an eXIf chunk carrying orientation right after
// IHDR.
func pngWithOrientation(t *testing.T, data []byte, orientation uint16) []byte {
	t.Helper()
	return pngWithTIFF(t, data, tiffOrientationBlock(binary.BigEndian, orientation), false)
}

// pngWithTIFF inserts an eXIf chunk with the given TIFF block after IHDR, or
// in front of IEND when last is set.
func pngWithTIFF(t *testing.T, data, tiff []byte, last bool) []byte {
	t.Helper()
	sig := "\x89PNG\r\n\x1a\n"
	if !bytes.HasPrefix(data, []byte(sig)) || !bytes.Equal(data[len(sig)+4:len(sig)+8], []byte("IHDR")) {
		t.Fatal("pngWithTIFF: not a PNG with IHDR first")
	}
	chunk := make([]byte, 12+len(tiff))
	binary.BigEndian.PutUint32(chunk[0:4], uint32(len(tiff)))
	copy(chunk[4:8], "eXIf")
	copy(chunk[8:], tiff)
	binary.BigEndian.PutUint32(chunk[8+len(tiff):], crc32.ChecksumIEEE(chunk[4:8+len(tiff)]))
	at := len(sig) + 25 // signature + IHDR
	if last {
		at = len(data) - 12 // in front of IEND
	}
	out := make([]byte, 0, len(data)+len(chunk))
	out = append(out, data[:at]...)
	out = append(out, chunk...)
	return append(out, data[at:]...)
}
