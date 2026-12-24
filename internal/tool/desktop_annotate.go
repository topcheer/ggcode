package tool

// Annotation: every @d element of the compact list is boxed and labelled on
// the observation image, so the picture and the element list can be read
// together instead of being cross-referenced by coordinates.

import (
	"bytes"
	"encoding/base64"
	goimage "image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"

	xfont "golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const (
	desktopJPEGQuality = 85
	desktopAnnotateCap = 60
)

var (
	desktopColorInteractive = color.RGBA{255, 45, 85, 255} // pink-red: clickable
	desktopColorStatic      = color.RGBA{0, 150, 255, 255} // blue: labelled text / OCR
	desktopColorDialog      = color.RGBA{255, 170, 0, 255} // orange: sheet / dialog / alert
	desktopColorTag         = color.RGBA{0, 0, 0, 215}
	desktopColorTagText     = color.RGBA{255, 255, 255, 255}
)

// annotateDesktopImage draws a box + "@dN" tag for every ref'd element in
// the image's coordinate frame and re-encodes the picture in format
// ("jpeg" | "png").
func annotateDesktopImage(shot ResultImage, els []desktopElement, target desktopCaptureRect, imgScale float64, format string) (ResultImage, error) {
	raw, err := base64.StdEncoding.DecodeString(shot.Base64)
	if err != nil {
		return ResultImage{}, err
	}
	src, _, err := goimage.Decode(bytes.NewReader(raw))
	if err != nil {
		return ResultImage{}, err
	}
	canvas := goimage.NewRGBA(src.Bounds())
	draw.Draw(canvas, canvas.Bounds(), src, src.Bounds().Min, draw.Src)

	view := desktopView{ox: float64(target.X), oy: float64(target.Y), scale: imgScale}
	t := canvas.Bounds().Dx() / 640
	if t < 2 {
		t = 2
	}
	drawer := xfont.Drawer{Dst: canvas, Src: goimage.NewUniform(desktopColorTagText), Face: basicfont.Face7x13}
	drawn := 0
	for _, e := range els {
		if e.Ref == "" || !e.hasFrame() {
			continue
		}
		if drawn >= desktopAnnotateCap {
			break
		}
		ix, iy, iw, ih := view.init(e)
		x0, y0, x1, y1 := int(ix), int(iy), int(ix+iw)-1, int(iy+ih)-1
		if x1 < canvas.Bounds().Min.X || y1 < canvas.Bounds().Min.Y || x0 >= canvas.Bounds().Max.X || y0 >= canvas.Bounds().Max.Y {
			continue
		}
		if x1 < x0 {
			x1 = x0
		}
		if y1 < y0 {
			y1 = y0
		}
		drawDesktopBox(canvas, x0, y0, x1, y1, t, desktopElementColor(e))
		drawDesktopTag(canvas, &drawer, e.Ref, x0, y0)
		drawn++
	}

	var buf bytes.Buffer
	mime := imageMIMEJPEG
	if format == "png" {
		if err := png.Encode(&buf, canvas); err != nil {
			return ResultImage{}, err
		}
		mime = imageMIMEPNG
	} else if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: desktopJPEGQuality}); err != nil {
		return ResultImage{}, err
	}
	return ResultImage{
		MIME: mime, Base64: base64.StdEncoding.EncodeToString(buf.Bytes()),
		Width: canvas.Bounds().Dx(), Height: canvas.Bounds().Dy(), SourcePath: shot.SourcePath,
		NoFit: shot.NoFit,
	}, nil
}

const (
	imageMIMEJPEG = "image/jpeg"
	imageMIMEPNG  = "image/png"
)

func desktopElementColor(e desktopElement) color.Color {
	switch {
	case desktopDialogRoles[shortDesktopRole(e.Role)]:
		return desktopColorDialog
	case e.Interactive:
		return desktopColorInteractive
	default:
		return desktopColorStatic
	}
}

// drawDesktopBox paints a t-pixel outline, clipped to the canvas.
func drawDesktopBox(dst *goimage.RGBA, x0, y0, x1, y1, t int, col color.Color) {
	fill := goimage.NewUniform(col)
	b := dst.Bounds()
	draw.Draw(dst, goimage.Rect(x0, y0, x1+1, y0+t).Intersect(b), fill, goimage.Point{}, draw.Src)
	draw.Draw(dst, goimage.Rect(x0, y1+1-t, x1+1, y1+1).Intersect(b), fill, goimage.Point{}, draw.Src)
	draw.Draw(dst, goimage.Rect(x0, y0+t, x0+t, y1+1-t).Intersect(b), fill, goimage.Point{}, draw.Src)
	draw.Draw(dst, goimage.Rect(x1+1-t, y0+t, x1+1, y1+1-t).Intersect(b), fill, goimage.Point{}, draw.Src)
}

// drawDesktopTag paints a black tag with white "@dN" text just above the
// box (inside when there is no room above).
func drawDesktopTag(dst *goimage.RGBA, d *xfont.Drawer, label string, x0, y0 int) {
	b := dst.Bounds()
	w := int(d.MeasureString(label) >> 6)
	const tagH, pad = 15, 4
	tagW := w + pad*2
	tx := x0
	if tx+tagW > b.Max.X {
		tx = b.Max.X - tagW
	}
	if tx < b.Min.X {
		tx = b.Min.X
	}
	ty := y0 - tagH - 1
	if ty < b.Min.Y {
		ty = y0 + 1
	}
	draw.Draw(dst, goimage.Rect(tx, ty, tx+tagW, ty+tagH).Intersect(b), goimage.NewUniform(desktopColorTag), goimage.Point{}, draw.Src)
	d.Dot = fixed.P(tx+pad, ty+12)
	d.DrawString(label)
}
