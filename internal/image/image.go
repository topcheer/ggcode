package image

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

const MaxSize = 20 * 1024 * 1024

// MaxPixels is the largest pixel count Decode accepts. image.Decode allocates
// the full decoded bitmap up front (Width*Height*4 bytes for RGBA), so a
// ~100 KB PNG whose IHDR declares 65535x65535 asks for a 17 GB buffer
// before a single pixel is read: a decompression bomb that OOM-kills the
// process. 50M pixels is ~200 MB RGBA worst case - far above anything a
// model endpoint accepts, and well below OOM territory. The check runs right
// after the cheap DecodeConfig header parse, before the allocating decode.
const MaxPixels = 50_000_000

// decodePixelBudget is the pixel count checkPixelBudget enforces: MaxPixels
// unless a test lowers it through SetDecodePixelBudget. Atomic because
// decodes run on background goroutines.
var decodePixelBudget atomic.Int64

func init() { decodePixelBudget.Store(MaxPixels) }

// DecodePixelBudget returns the pixel budget Decode and DecodeVerified enforce.
func DecodePixelBudget() int64 { return decodePixelBudget.Load() }

// SetDecodePixelBudget overrides the pixel budget (tests) and returns the
// function that restores the previous value. n <= 0 keeps the current budget.
func SetDecodePixelBudget(n int64) (restore func()) {
	prev := decodePixelBudget.Load()
	if n > 0 {
		decodePixelBudget.Store(n)
	}
	return func() { decodePixelBudget.Store(prev) }
}

// checkPixelBudget rejects dimensions whose decoded bitmap would exceed
// the pixel budget. Non-positive dimensions are left to the decoder, which
// reports the real format error.
func checkPixelBudget(width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	pixels := int64(width) * int64(height)
	if budget := decodePixelBudget.Load(); pixels > budget {
		return fmt.Errorf("image dimensions %dx%d (%d pixels) exceed the %d pixel limit", width, height, pixels, budget)
	}
	return nil
}

func ReadLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("data exceeds size limit (%d bytes)", limit)
	}
	return data, nil
}

var (
	MIMEJPEG = "image/jpeg"
	MIMEPNG  = "image/png"
	MIMEGIF  = "image/gif"
	MIMEWEBP = "image/webp"
)

type Image struct {
	Data   []byte
	MIME   string
	Width  int
	Height int
}

func DetectMIME(data []byte) string {
	if len(data) < 12 {
		return ""
	}

	if bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4E, 0x47}) {
		return MIMEPNG
	}

	if bytes.HasPrefix(data, []byte{0xFF, 0xD8, 0xFF}) {
		return MIMEJPEG
	}

	if bytes.HasPrefix(data, []byte{0x47, 0x49, 0x46, 0x38}) {
		return MIMEGIF
	}

	if bytes.HasPrefix(data, []byte{0x52, 0x49, 0x46, 0x46}) && len(data) >= 12 &&
		bytes.Equal(data[8:12], []byte{0x57, 0x45, 0x42, 0x50}) {
		return MIMEWEBP
	}
	return ""
}

func Decode(data []byte) (Image, error) {
	if len(data) > MaxSize {
		return Image{}, fmt.Errorf("image too large: %d bytes (max %d)", len(data), MaxSize)
	}

	mime := DetectMIME(data)
	if mime == "" {
		return Image{}, fmt.Errorf("unsupported image format (magic bytes not recognized)")
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		if mime == MIMEWEBP {
			// No WebP decoder is registered, so DecodeConfig cannot vet the
			// header. The dimensions are still in the RIFF chunks, and the raw
			// bytes are handed downstream (providers, converters) where they may
			// be decoded - apply the same pixel budget to the parsed header.
			if w, h, ok := webpDimensions(data); ok {
				if err := checkPixelBudget(w, h); err != nil {
					return Image{}, err
				}
			}
			return Image{
				Data: data,
				MIME: mime,
			}, nil
		}
		return Image{}, fmt.Errorf("failed to decode image: %w", err)
	}

	// Covers GIF too: its frame is not decoded here, but the declared canvas
	// is what any later decode allocates.
	if err := checkPixelBudget(cfg.Width, cfg.Height); err != nil {
		return Image{}, err
	}

	if mime != MIMEGIF {
		if _, _, derr := image.Decode(bytes.NewReader(data)); derr != nil {
			return Image{}, fmt.Errorf("image data corrupt or truncated: %w", derr)
		}
	}

	return Image{
		Data:   data,
		MIME:   mime,
		Width:  cfg.Width,
		Height: cfg.Height,
	}, nil
}

func EncodeBase64(img Image) string {
	return base64.StdEncoding.EncodeToString(img.Data)
}

// DecodeVerified decodes data into a bitmap after the same byte-cap and
// pixel-budget checks as Decode. Display code that needs the image.Image
// itself (transcript thumbnails, native re-encode, preview transforms) must
// use it instead of image.Decode: the stdlib decoders allocate the full
// bitmap from the header before reading a single pixel, so a tiny PNG whose
// IHDR declares 65535x65535 asks for ~17 GB there (see MaxPixels). The
// format decoders must be registered by the caller, as for Decode.
func DecodeVerified(data []byte) (image.Image, error) {
	if len(data) > MaxSize {
		return nil, fmt.Errorf("image too large: %d bytes (max %d)", len(data), MaxSize)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode image header: %w", err)
	}
	if err := checkPixelBudget(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return img, nil
}

// webpDimensions parses the canvas size out of a RIFF/WEBP header without
// decoding: VP8X (extended) carries it directly, VP8L (lossless) packs
// width-1/height-1 into 14-bit fields, VP8 (lossy keyframe) into 14-bit
// fields of the frame header. ok is false for truncated or unrecognized
// headers.
func webpDimensions(data []byte) (width, height int, ok bool) {
	if len(data) < 12 || !bytes.Equal(data[0:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WEBP")) {
		return 0, 0, false
	}
	for off := 12; off+8 <= len(data); {
		fourcc := data[off : off+4]
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		payload := data[off+8:]
		if size > len(payload) {
			size = len(payload)
		}
		payload = payload[:size]
		switch string(fourcc) {
		case "VP8X":
			// 1 byte flags + 3 reserved + 3 canvas width-1 + 3 canvas height-1.
			if len(payload) < 10 {
				return 0, 0, false
			}
			w := int(payload[4]) | int(payload[5])<<8 | int(payload[6])<<16
			h := int(payload[7]) | int(payload[8])<<8 | int(payload[9])<<16
			return w + 1, h + 1, true
		case "VP8L":
			if len(payload) < 5 || payload[0] != 0x2f {
				return 0, 0, false
			}
			bits := binary.LittleEndian.Uint32(payload[1:5])
			return int(bits&0x3FFF) + 1, int((bits>>14)&0x3FFF) + 1, true
		case "VP8 ":
			if len(payload) < 10 {
				return 0, 0, false
			}
			w := int(binary.LittleEndian.Uint16(payload[6:8]) & 0x3FFF)
			h := int(binary.LittleEndian.Uint16(payload[8:10]) & 0x3FFF)
			return w, h, true
		}
		off += 8 + size + size%2 // chunks are word aligned
	}
	return 0, 0, false
}

// errNotConvertible marks a file no conversion applies to, so ReadFile goes
// on with the plain read.
var errNotConvertible = errors.New("not a convertible image file")

// ReadFile decodes the image file at path. On macOS a HEIC/HEIF photo or a
// TIFF file - formats image.Decode cannot read - is converted first, to a
// JPEG or a PNG, the way the same file is converted when it is pasted.
func ReadFile(path string) (Image, error) {
	if img, err := readConvertibleFile(path); err == nil {
		return img, nil
	}
	return readDecodedFile(path)
}

// readDecodedFile reads and decodes a file image.Decode understands.
func readDecodedFile(path string) (Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return Image{}, fmt.Errorf("reading image file: %w", err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Image{}, fmt.Errorf("reading image file: %w", err)
	}
	var data []byte
	if fi.Mode().IsRegular() {
		if fi.Size() > int64(MaxSize) {
			return Image{}, fmt.Errorf("image file %s too large: %d bytes (max %d)", path, fi.Size(), MaxSize)
		}
		data, err = io.ReadAll(f)
	} else {

		data, err = ReadLimited(f, int64(MaxSize))
		if err != nil {
			return Image{}, fmt.Errorf("image file %s too large or unreadable (max %d bytes): %w", path, MaxSize, err)
		}
	}
	if err != nil {
		return Image{}, fmt.Errorf("reading image file: %w", err)
	}
	img, err := Decode(data)
	if err != nil {
		return Image{}, err
	}
	return img, nil
}

func Placeholder(filename string, img Image) string {
	ext := strings.ToLower(filepath.Ext(filename))
	size := len(img.Data)
	var sizeStr string
	if size >= 1024*1024 {
		sizeStr = fmt.Sprintf("%.1fMB", float64(size)/(1024*1024))
	} else if size >= 1024 {
		sizeStr = fmt.Sprintf("%.1fKB", float64(size)/1024)
	} else {
		sizeStr = fmt.Sprintf("%dB", size)
	}

	if img.Width > 0 && img.Height > 0 {
		return fmt.Sprintf("[Image: %s, %dx%d, %s]", filename, img.Width, img.Height, sizeStr)
	}
	return fmt.Sprintf("[Image: %s, %s, %s]", filename, ext, sizeStr)
}

func IsImageFile(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// ExtensionForMIME is the extension an image of this type is saved under.
// The name is what a reader that goes by the file name - a person, a tool,
// a chat app uploading the file - takes the format from, so it has to follow
// the bytes: a converted HEIC photo is a JPEG, not a PNG.
func ExtensionForMIME(mime string) string {
	switch mime {
	case MIMEJPEG:
		return ".jpg"
	case MIMEGIF:
		return ".gif"
	case MIMEWEBP:
		return ".webp"
	default:
		return ".png"
	}
}

func matchWindowQuery(windows []WindowInfo, query string) (int, error) {
	q := strings.ToLower(query)
	matchers := []func(WindowInfo) bool{
		func(w WindowInfo) bool { return strings.ToLower(w.Title) == q },
		func(w WindowInfo) bool { return strings.ToLower(w.App) == q },
		func(w WindowInfo) bool { return strings.Contains(strings.ToLower(w.Title), q) },
		func(w WindowInfo) bool { return strings.Contains(strings.ToLower(w.App), q) },
	}
	for _, m := range matchers {
		for _, w := range windows {
			if m(w) {
				return w.ID, nil
			}
		}
	}
	return 0, fmt.Errorf("no window matching %q", query)
}

func displayScreenIndex(display int) (index int, ok bool) {
	if display > 1 {
		return display - 1, true
	}
	return 0, false
}
