package screen

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func benchFrame(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x + y) % 256)
			img.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	return img
}

// Per-frame gate work must stay in the low milliseconds: the capture loop
// runs at 4 fps on the same machine the agent uses.
func BenchmarkSampleGrid1280(b *testing.B) {
	const w, h = 1280, 720
	buf := make([]byte, w*h*4)
	for i := range buf {
		buf[i] = byte(i)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(SampleGrid(buf, w, h, w*4, LayoutBGRA)) != GridCols*GridRows {
			b.Fatal("bad grid")
		}
	}
}

func BenchmarkGridGateFeed(b *testing.B) {
	grid := make([]uint8, GridCols*GridRows)
	for i := range grid {
		grid[i] = uint8(i)
	}
	g := NewGridGate(0)
	g.Feed(grid, 1280, 720)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		grid[0] = uint8(i) // keep it changing every iteration
		g.Feed(grid, 1280, 720)
	}
}

func BenchmarkThumbnailAndCheck(b *testing.B) {
	img := benchFrame(1280, 720)
	gate := NewChangeGate()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		gate.Check(img, time.Unix(int64(i), 0))
	}
}

func BenchmarkEncodeJPEG1280(b *testing.B) {
	img := Downscale(benchFrame(1920, 1080), 1280)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := EncodeJPEG(img, DefaultJPEGQuality); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkPlanEventsClick(b *testing.B) {
	m := testMapping()
	held := &HeldState{}
	cmd := Command{Verb: "click", X: 412, Y: 88}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = PlanEvents(cmd, m, held)
	}
}

func BenchmarkPlanEventsType(b *testing.B) {
	m := testMapping()
	held := &HeldState{}
	cmd := Command{Verb: "type", Text: "hello world, this is a longer sentence to chunk"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = PlanEvents(cmd, m, held)
	}
}
