package image

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	goimagedraw "image/draw"
	"image/jpeg"
	"math"

	"github.com/topcheer/ggcode/internal/debug"
	xdraw "golang.org/x/image/draw"
)

// ModelImageMaxEdge is the longest edge an image may have when it is sent to
// the model: anything larger is downscaled to it (never upscaled).
const ModelImageMaxEdge = 800

// ModelImageJPEGQuality is the JPEG quality every model-bound image is
// encoded with after the downscale. It matches the screenshot pipeline
// (internal/screen.DefaultJPEGQuality), which has been the only compressed
// source so far; read_file, IM attachments, pasted images and tool output
// went out as the original PNG/JPEG bytes.
const ModelImageJPEGQuality = 70

// FitForModel prepares an image for a vision request: it is downscaled so its
// long edge is at most ModelImageMaxEdge and re-encoded as JPEG at
// ModelImageJPEGQuality. The base64 payload is what the provider bills per
// image, and the endpoints downscale large images server-side anyway, so the
// pixels above the cap are paid for and never seen.
//
// A JPEG that already fits (long edge within the cap, upright) is returned as
// is: re-encoding it would only lose quality, and it keeps the step
// idempotent where an image fitted at one entry point passes another
// (IM attachments are fitted on arrival and again at the tool-result choke
// point). Formats that cannot be transcoded faithfully pass through unchanged:
// GIF (the animation would be lost) and WebP (no decoder is registered), as
// does anything that fails to decode or encode - a read must never lose an
// image because of the compression step. The format is taken from the bytes,
// not the declared MIME, so a GIF mislabelled image/png still passes through.
// EXIF orientation is baked into the pixels first; transparency is flattened
// onto white, since JPEG has no alpha channel. An image whose MIME is empty
// is sniffed first.
func FitForModel(img Image) Image {
	if len(img.Data) == 0 {
		return img
	}
	if sniffed := DetectMIME(img.Data); sniffed != "" {
		img.MIME = sniffed
	}
	switch img.MIME {
	case MIMEGIF, MIMEWEBP:
		return img
	}
	src, _, err := goimage.Decode(bytes.NewReader(img.Data))
	if err != nil {
		debug.Log("image", "FitForModel: %s body does not decode (%v); passing the original through", img.MIME, err)
		return img
	}
	upright := true
	if o := exifOrientation(img.Data); o >= 2 && o <= 8 {
		src = orientImage(src, o)
		upright = false
	}
	if w, h := src.Bounds().Dx(), src.Bounds().Dy(); upright && img.MIME == MIMEJPEG && max(w, h) <= ModelImageMaxEdge {
		return img
	}
	flat := flattenOnWhite(src)
	out := flat
	if w, h := flat.Bounds().Dx(), flat.Bounds().Dy(); w > 0 && h > 0 {
		if nw, nh := fitLongEdge(w, h); nw != w || nh != h {
			out = goimage.NewRGBA(goimage.Rect(0, 0, nw, nh))
			xdraw.CatmullRom.Scale(out, out.Bounds(), flat, flat.Bounds(), xdraw.Src, nil)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, &jpeg.Options{Quality: ModelImageJPEGQuality}); err != nil {
		debug.Log("image", "FitForModel: JPEG encode failed (%v); passing the original through", err)
		return img
	}
	return Image{
		Data:   buf.Bytes(),
		MIME:   MIMEJPEG,
		Width:  out.Bounds().Dx(),
		Height: out.Bounds().Dy(),
	}
}

// FitForModelBase64 is FitForModel for callers that only hold the base64
// body of an image block (IM attachments, web uploads, desktop paste). On any
// failure, or for a format that passes through, the inputs are returned
// unchanged.
func FitForModelBase64(mime, b64 string) (string, string) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(data) == 0 {
		return mime, b64
	}
	out := FitForModel(Image{Data: data, MIME: mime})
	if out.MIME != MIMEJPEG || bytes.Equal(out.Data, data) {
		// Unchanged bytes; the MIME is the sniffed one when the bytes could be
		// identified, so a mislabelled body reaches the provider under its
		// real type.
		if out.MIME != "" {
			return out.MIME, b64
		}
		return mime, b64
	}
	return out.MIME, base64.StdEncoding.EncodeToString(out.Data)
}

// fitLongEdge scales w x h so the longer edge is at most ModelImageMaxEdge,
// keeping the aspect ratio and never upscaling.
func fitLongEdge(w, h int) (int, int) {
	long := max(w, h)
	if long <= ModelImageMaxEdge {
		return w, h
	}
	s := float64(ModelImageMaxEdge) / float64(long)
	return max(1, int(math.Round(float64(w)*s))), max(1, int(math.Round(float64(h)*s)))
}

// flattenOnWhite draws src over an opaque white canvas so transparent pixels
// become white instead of black when the bitmap is encoded as JPEG.
func flattenOnWhite(src goimage.Image) *goimage.RGBA {
	b := src.Bounds()
	dst := goimage.NewRGBA(goimage.Rect(0, 0, b.Dx(), b.Dy()))
	goimagedraw.Draw(dst, dst.Bounds(), goimage.NewUniform(color.White), goimage.Point{}, goimagedraw.Src)
	goimagedraw.Draw(dst, dst.Bounds(), src, b.Min, goimagedraw.Over)
	return dst
}
