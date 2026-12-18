package image

import (
	"bytes"
	"encoding/binary"
	"image"
)

// Quality of the JPEG a converted photo is written at, and the second attempt
// when the first one runs past MaxSize. 85 is what this package encodes
// screenshots at.
const (
	pastedJPEGQuality         = 85
	pastedJPEGQualityFallback = 70
)

var (
	pngSignature = []byte("\x89PNG\r\n\x1a\n")
	exifPrefix   = []byte("Exif\x00\x00")
)

// exifOrientation returns the EXIF orientation carried by encoded JPEG or PNG
// data: how the stored pixels have to be turned to stand upright. 1 means
// upright, no tag, or nothing readable.
//
// A photo taken in portrait stores landscape pixels and carries the turn as
// this tag. sips copies the tag when it converts and leaves the pixels alone,
// so an image converted for the pasteboard is wrong side up wherever the tag
// is ignored: image.Decode, and the model APIs that are handed the file.
func exifOrientation(data []byte) int {
	var tiff []byte
	switch DetectMIME(data) {
	case MIMEJPEG:
		tiff = jpegEXIFBlock(data)
	case MIMEPNG:
		tiff = pngEXIFBlock(data)
	}
	return tiffOrientation(tiff)
}

// jpegEXIFBlock returns the TIFF block of the first APP1 "Exif" segment.
func jpegEXIFBlock(data []byte) []byte {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return nil
	}
	for i := 2; i+4 <= len(data); {
		if data[i] != 0xFF {
			return nil
		}
		marker := data[i+1]
		switch {
		case marker == 0xFF: // fill byte before a marker
			i++
			continue
		case marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7):
			i += 2 // standalone marker, no length field
			continue
		case marker == 0xD9 || marker == 0xDA:
			return nil // end of image, or the scan: no APP1 ahead
		}
		end := i + 2 + int(binary.BigEndian.Uint16(data[i+2:i+4]))
		if end > len(data) {
			end = len(data)
		}
		// A segment length below its own 2-byte field (0/1) leaves no room
		// for the "Exif\0\0" prefix: data[i+4:end] would invert its bounds.
		if end < i+4 {
			i += 2
			continue
		}
		if marker == 0xE1 && bytes.HasPrefix(data[i+4:end], exifPrefix) {
			return data[i+4+len(exifPrefix) : end]
		}
		i = end
	}
	return nil
}

// pngEXIFBlock returns the TIFF block of the eXIf chunk.
func pngEXIFBlock(data []byte) []byte {
	if !bytes.HasPrefix(data, pngSignature) {
		return nil
	}
	for i := len(pngSignature); i+12 <= len(data); {
		n := int(binary.BigEndian.Uint32(data[i : i+4]))
		if n > len(data)-i-12 {
			return nil // truncated chunk
		}
		if string(data[i+4:i+8]) == "eXIf" {
			return data[i+8 : i+8+n]
		}
		i += 12 + n
	}
	return nil
}

// tiffOrientation reads tag 0x0112 out of IFD0. Anything unexpected is 1.
func tiffOrientation(t []byte) int {
	order, ok := tiffByteOrder(t)
	if !ok {
		return 1
	}
	ifd, ok := tiffIFD0(t, order)
	if !ok {
		return 1
	}
	for k := 0; k < int(order.Uint16(t[ifd:ifd+2])); k++ {
		if e := ifd + 2 + 12*k; e+12 <= len(t) && order.Uint16(t[e:e+2]) == 0x0112 {
			return uprightOrientation(orientationEntryValue(t[e:e+12], order))
		}
	}
	return 1
}

// tiffByteOrder reads the byte-order mark of a TIFF block.
func tiffByteOrder(t []byte) (binary.ByteOrder, bool) {
	if len(t) < 8 {
		return nil, false
	}
	switch string(t[0:2]) {
	case "II":
		return binary.LittleEndian, true
	case "MM":
		return binary.BigEndian, true
	}
	return nil, false
}

// tiffIFD0 returns the offset of the first IFD of a TIFF block.
func tiffIFD0(t []byte, order binary.ByteOrder) (int, bool) {
	if order.Uint16(t[2:4]) != 42 {
		return 0, false
	}
	off := int(order.Uint32(t[4:8]))
	return off, off >= 8 && off+2 <= len(t)
}

// orientationEntryValue reads the value of an IFD entry: a SHORT, which is
// what the specification says, or a LONG that some writers put there.
func orientationEntryValue(e []byte, order binary.ByteOrder) int {
	switch order.Uint16(e[2:4]) {
	case 3:
		return int(order.Uint16(e[8:10]))
	case 4:
		return int(order.Uint32(e[8:12]))
	}
	return 0
}

func uprightOrientation(v int) int {
	if v < 2 || v > 8 {
		return 1
	}
	return v
}

// upright returns img with its EXIF orientation turned into the pixels and
// the tag gone, so every consumer sees the same upright image. An image
// without a tag, and one that cannot be re-encoded within MaxSize, comes back
// as it is.
func upright(img Image) Image {
	o := exifOrientation(img.Data)
	if o < 2 || o > 8 {
		return img
	}
	src, err := decodeImageData(img.Data)
	if err != nil {
		return img
	}
	turned := orientImage(src, o)
	var data []byte
	if img.MIME == MIMEJPEG {
		for _, q := range []int{pastedJPEGQuality, pastedJPEGQualityFallback} {
			if data, err = encodeJPEGBytes(turned, q); err == nil && len(data) <= MaxSize {
				break
			}
		}
	} else {
		data, err = encodePNGBytes(turned)
	}
	if err != nil || len(data) == 0 || len(data) > MaxSize {
		return img
	}
	return Image{
		Data:   data,
		MIME:   img.MIME,
		Width:  turned.Bounds().Dx(),
		Height: turned.Bounds().Dy(),
	}
}

// orientImage returns src turned by EXIF orientation o, the way a viewer that
// honours the tag shows it.
func orientImage(src image.Image, o int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.Set(displayX(x, y, w, h, o), displayY(x, y, w, h, o), src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// displayX and displayY give the position of the stored pixel (x, y) in an
// image of w by h shown with EXIF orientation o:
//
//	2 mirror horizontal   3 rotated 180     4 mirror vertical
//	5 transposed          6 rotated 90 CW   7 transverse   8 rotated 270 CW
func displayX(x, y, w, h, o int) int {
	switch o {
	case 2, 3:
		return w - 1 - x
	case 5, 8:
		return y
	case 6, 7:
		return h - 1 - y
	}
	return x
}

func displayY(x, y, w, h, o int) int {
	switch o {
	case 3, 4:
		return h - 1 - y
	case 5, 6:
		return x
	case 7, 8:
		return w - 1 - x
	}
	return y
}
