package stream

import (
	"image/png"
	"os"
	"testing"
)

func TestDirectRendererVisualCheck(t *testing.T) {
	r := NewDirectRenderer(640, 480, 14, "", 0, 0)
	_, _ = r.Render("warmup")

	tests := []struct {
		name string
		text string
	}{
		{"ascii", "Hello World! This is a test.\nLine 2: some more text.\nLine 3: numbers 12345"},
		{"chinese", "你好世界！这是中文测试\n第二行：更多内容\n第三行：123 ABC 混合"},
		{"mixed", "ggcode - AI coding assistant\n你好！Let's code together\nStatus: ✓ Connected | 延迟: 50ms"},
		{"empty", ""},
		{"multiline_fill", "Row 01: ABCDEFGHIJKLMNOPQRSTUVWXYZ\nRow 02: abcdefghijklmnopqrstuvwxyz\nRow 03: 0123456789 !@#$%^&*()\nRow 04: 你好世界 Hello World\nRow 05: 日本語テスト 한국어\nRow 06: fill content here ok\nRow 07: another line of text\nRow 08: end of test content"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			img, err := r.Render(tt.text)
			if err != nil {
				t.Fatalf("Render error: %v", err)
			}
			if img.Rect.Dx() != 640 || img.Rect.Dy() != 480 {
				t.Fatalf("size = %dx%d, want 640x480", img.Rect.Dx(), img.Rect.Dy())
			}

			outPath := "/tmp/stream_frame_" + tt.name + ".png"
			f, err := os.Create(outPath)
			if err != nil {
				t.Fatalf("create file: %v", err)
			}
			defer f.Close()

			if err := png.Encode(f, img); err != nil {
				t.Fatalf("PNG encode: %v", err)
			}
			t.Logf("Saved: %s", outPath)

			if tt.name != "empty" {
				if !hasNonZeroPixels(img) {
					t.Error("rendered image is all black — no content drawn")
				}
			}

			f.Seek(0, 0)
			_, err = png.Decode(f)
			if err != nil {
				t.Errorf("saved PNG is not readable: %v", err)
			}
		})
	}
}
func TestDirectRendererPixelAccuracy(t *testing.T) {
	r := NewDirectRenderer(200, 100, 14, "", 0, 0)

	img, err := r.Render("AB")
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	bgPixel := img.RGBAAt(0, 0)
	if bgPixel.R != 30 || bgPixel.G != 30 || bgPixel.B != 30 {
		t.Errorf("background pixel at (0,0) = %v, want (30,30,30)", bgPixel)
	}

	bgPixel2 := img.RGBAAt(199, 99)
	if bgPixel2.R != 30 || bgPixel2.G != 30 || bgPixel2.B != 30 {
		t.Errorf("background pixel at (199,99) = %v, want (30,30,30)", bgPixel2)
	}

	foundText := false
	for x := 0; x < r.charWidth*3 && x < 200; x++ {
		for y := 0; y < r.charHeight && y < 100; y++ {
			p := img.RGBAAt(x, y)
			if p.R > 200 && p.G > 200 && p.B > 200 {
				foundText = true
				t.Logf("Text pixel found at (%d,%d): %v", x, y, p)
				break
			}
		}
		if foundText {
			break
		}
	}
	if !foundText {
		t.Error("no white text pixels found in expected area — text not rendered")
	}
}

func TestDirectRendererOutput(t *testing.T) {
	text := "Hello 你好 test\nLine 2"
	width, height := 640, 480

	dr := NewDirectRenderer(width, height, 14, "", 0, 0)
	img, err := dr.Render(text)
	if err != nil {
		t.Fatalf("DirectRenderer: %v", err)
	}

	if img.Rect.Dx() != width || img.Rect.Dy() != height {
		t.Errorf("dimension mismatch: got %dx%d, want %dx%d",
			img.Rect.Dx(), img.Rect.Dy(), width, height)
	}

	if !hasNonZeroPixels(img) {
		t.Error("renderer produced blank image")
	}

	t.Logf("DirectRenderer: %dx%d, grid=%dx%d ✓", img.Rect.Dx(), img.Rect.Dy(), dr.Cols(), dr.Rows())
}
