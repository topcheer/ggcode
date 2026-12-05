package tool

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func TestDesktopNormalizeKeyCombo(t *testing.T) {
	cases := map[string]string{
		"Command + Q": "cmd+q", "cmd-Q": "cmd+q", "super+q": "cmd+q", "ctrl+shift+tab": "ctrl+shift+tab",
		"alt+F4": "alt+f4", "cmd+a": "cmd+a", "  ": "", "a+b": "", "ctrl+c": "ctrl+c", "cmd+cmd+q": "cmd+q",
	}
	for in, want := range cases {
		if got := desktopNormalizeKeyCombo(in); got != want {
			t.Errorf("normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDesktopRiskyActionGate(t *testing.T) {
	cases := []struct {
		p     desktopParams
		risky bool
	}{
		{desktopParams{Action: "quit_app", Text: "Notes"}, true},
		{desktopParams{Action: "close_window"}, true},
		{desktopParams{Action: "key_combo", Text: "Command + Q"}, true},
		{desktopParams{Action: "key_press", Text: "alt+f4"}, true},
		{desktopParams{Action: "key_combo", Text: "cmd+shift+q"}, false},
		{desktopParams{Action: "click", X: 1, Y: 2}, false},
		{desktopParams{Action: "launch_app", Text: "Notes"}, false},
	}
	for _, c := range cases {
		reason, risky := desktopRiskyAction(c.p)
		if risky != c.risky {
			t.Errorf("%s %q: risky=%v (%s), want %v", c.p.Action, c.p.Text, risky, reason, c.risky)
		}
		if risky && !strings.Contains(desktopRiskyMessage(reason), "confirm_risky=true") {
			t.Errorf("message must tell how to confirm: %q", desktopRiskyMessage(reason))
		}
	}
}

func TestDesktopActionObserves(t *testing.T) {
	yes := []desktopParams{{Action: "click"}, {Action: "wait_for"}, {Action: "observe"}, {Action: "batch"}, {Action: "menu_items", Open: true}}
	no := []desktopParams{{Action: "list_windows"}, {Action: "snapshot_ui"}, {Action: "menu_items"}, {Action: "find_element"}}
	for _, p := range yes {
		if !desktopActionObserves(p) {
			t.Errorf("%+v should observe", p)
		}
	}
	for _, p := range no {
		if desktopActionObserves(p) {
			t.Errorf("%+v should not observe", p)
		}
	}
}

func TestDesktopViewMapsScreenToImage(t *testing.T) {
	v := desktopView{ox: 120, oy: 60, scale: 2} // image pixel = 2 logical points
	ix, iy, iw, ih := v.init(desktopElement{X: 220, Y: 160, W: 40, H: 20})
	if ix != 50 || iy != 50 || iw != 20 || ih != 10 {
		t.Fatalf("view = %v %v %v %v", ix, iy, iw, ih)
	}
	zero := desktopView{}
	if a, b, c, d := zero.init(desktopElement{X: 5, Y: 6, W: 7, H: 8}); a != 5 || b != 6 || c != 7 || d != 8 {
		t.Fatalf("zero view must be identity: %v %v %v %v", a, b, c, d)
	}
}

// outside
// frameless

func TestDesktopOCRThresholds(t *testing.T) {
	interactive := func(n int) []desktopElement {
		var els []desktopElement
		for i := 0; i < n; i++ {
			els = append(els, desktopElement{Interactive: true, W: 1, H: 1})
		}
		return els
	}
	if !desktopOCRWanted(desktopParams{OCR: "auto"}, interactive(desktopOCRSparseThreshold-1)) {
		t.Fatal("sparse tree must trigger OCR")
	}
	if desktopOCRWanted(desktopParams{OCR: "auto"}, interactive(desktopOCRSparseThreshold)) {
		t.Fatal("rich tree must not trigger OCR")
	}
	if desktopOCRWanted(desktopParams{OCR: "off"}, nil) || !desktopOCRWanted(desktopParams{OCR: "on"}, nil) {
		t.Fatal("explicit on/off")
	}
}

func TestDesktopElementCovered(t *testing.T) {
	els := []desktopElement{{Label: "Save", X: 10, Y: 10, W: 40, H: 20}, {Label: "", X: 100, Y: 100, W: 40, H: 20}}
	if !desktopElementCovered(desktopElement{X: 20, Y: 12, W: 20, H: 10}, els) {
		t.Fatal("centre inside labelled element = covered")
	}
	if desktopElementCovered(desktopElement{X: 60, Y: 60, W: 5, H: 5}, els) {
		t.Fatal("centre outside = not covered")
	}
	if desktopElementCovered(desktopElement{X: 105, Y: 105, W: 5, H: 5}, els) {
		t.Fatal("unlabelled elements do not cover OCR text")
	}
}

func TestBatchRejectsEmptyAndNested(t *testing.T) {
	if res, _ := runDesktopBatch(t.Context(), desktopParams{Action: "batch"}); !res.IsError || !strings.Contains(res.Content, "non-empty") {
		t.Fatalf("empty batch: %+v", res)
	}
	if res, _ := runDesktopBatch(t.Context(), desktopParams{Action: "batch", Actions: []json.RawMessage{json.RawMessage(`{"action":"batch"}`)}}); !res.IsError || !strings.Contains(res.Content, "nested") {
		t.Fatalf("nested batch: %+v", res)
	}
}

func TestDesktopActionLabel(t *testing.T) {
	cases := []struct {
		p    desktopParams
		want string
	}{
		{desktopParams{Action: "click", Ref: "@d3"}, "click @d3"},
		{desktopParams{Action: "click", X: 10, Y: 20}, "click (10,20)"},
		{desktopParams{Action: "type", Text: "hello world"}, `type "hello world"`},
		{desktopParams{Action: "type", Text: strings.Repeat("x", 40)}, `type "xxxxxxxxxxxxxxxxxxxxxxxx…"`},
		{desktopParams{Action: "scroll", Direction: "down", Amount: 3}, "scroll down 3"},
		{desktopParams{Action: "menu_select", Text: "File > Save"}, `menu_select "File > Save"`},
		{desktopParams{Action: "key_press", Text: "enter"}, `key_press "enter"`},
	}
	for _, c := range cases {
		if got := desktopActionLabel(c.p); got != c.want {
			t.Errorf("label(%+v) = %q, want %q", c.p, got, c.want)
		}
	}
}

func TestRenderMenuItems(t *testing.T) {
	res := renderMenuItems("File", desktopParams{Open: true}, []string{"Apple", "Finder", "File"},
		[]desktopMenuItem{{Name: "New Window", Shortcut: "cmd+n"}, {Separator: true}, {Name: "", Submenu: true}, {Name: "Close", Enabled: false}}, "")
	if res.IsError || !strings.Contains(res.Content, "Menu \"File\" (opened;") || !strings.Contains(res.Content, "1. New Window  [cmd+n]") ||
		!strings.Contains(res.Content, "  ---") || !strings.Contains(res.Content, "2. (unnamed) (submenu)") || !strings.Contains(res.Content, "3. Close  (disabled)") ||
		!strings.Contains(res.Content, "Menu bar: Apple | Finder | File") {
		t.Fatalf("render = %q", res.Content)
	}
	if res := renderMenuItems("Nope", desktopParams{}, []string{"File"}, nil, "no menu bar item named Nope"); !res.IsError || !strings.Contains(res.Content, "Menu bar: File") {
		t.Fatalf("error render = %q", res.Content)
	}
}

func TestJSStringLiteral(t *testing.T) {
	if got := jsStringLiteral("a\"b\\c\n\t\x01"); got != `"a\"b\\c\n\t\u0001"` {
		t.Fatalf("literal = %s", got)
	}
}

func TestFramesClose(t *testing.T) {
	a := []byte{10, 20, 30}
	if !framesClose(a, []byte{11, 19, 32}) {
		t.Fatal("small diffs are stable")
	}
	if framesClose(a, []byte{10, 20, 80}) {
		t.Fatal("large diff is unstable")
	}
	if framesClose(a, nil) || framesClose(nil, nil) {
		t.Fatal("empty signatures never count as stable")
	}
}

func TestAnnotateDesktopImage(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 400, 300))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	shot := ResultImage{MIME: imageMIMEPNG, Base64: base64.StdEncoding.EncodeToString(buf.Bytes()), Width: 400, Height: 300, SourcePath: "x.png"}
	els := []desktopElement{
		{Ref: "@d1", Role: "AXButton", Interactive: true, X: 10, Y: 10, W: 50, H: 20},
		{Ref: "@d2", Role: "AXSheet", X: 5, Y: 5, W: 380, H: 280, Label: "sheet"},
		{Ref: "@d3", Role: "ocr_text", X: 380, Y: 290, W: 40, H: 20}, // near the edge: tag must stay inside
		{Ref: "@d4", Role: "AXButton", X: 900, Y: 900, W: 10, H: 10}, // off-canvas
		{Role: "AXButton", X: 1, Y: 1, W: 10, H: 10},                 // no ref
	}
	for _, format := range []string{"png", "jpeg"} {
		out, err := annotateDesktopImage(shot, els, desktopCaptureRect{X: 0, Y: 0, W: 400, H: 300}, 1, format)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		want := imageMIMEPNG
		if format == "jpeg" {
			want = imageMIMEJPEG
		}
		if out.MIME != want || out.Width != 400 || out.Height != 300 || out.SourcePath != "x.png" || out.Base64 == "" {
			t.Fatalf("%s: %+v", format, out)
		}
		if format == "png" {
			decoded, _, err := goimage.Decode(bytes.NewReader(mustDecodeB64(t, out.Base64)))
			if err != nil {
				t.Fatal(err)
			}

			// Pink box edge of @d1 (left border, 2px thick) and its tag.
			r, g, b, _ := decoded.At(10, 28).RGBA() // left border, below the @d1 tag
			if r>>8 < 200 || g>>8 > 120 {
				t.Fatalf("interactive box edge not pink: %d %d %d", r>>8, g>>8, b>>8)
			}
			r, g, b, _ = decoded.At(11, 25).RGBA() // tag background, below the glyph baseline
			if r>>8 > 60 || g>>8 > 60 || b>>8 > 60 {
				t.Fatalf("tag background not dark: %d %d %d", r>>8, g>>8, b>>8)
			}
		}
	}
	if _, err := annotateDesktopImage(ResultImage{Base64: "!!!"}, nil, desktopCaptureRect{}, 1, "png"); err == nil {
		t.Fatal("bad base64 must fail")
	}
}

func TestDescribeDesktopCapture(t *testing.T) {
	s := describeDesktopCapture(desktopCaptureRect{X: 0, Y: 0, W: 1920, H: 1080, Label: "primary display", Scale: 2}, ResultImage{Width: 1920, Height: 1080}, 1)
	if !strings.Contains(s, "image 1920x1080 1.00x: screen = image pixel + origin (0,0)") {
		t.Fatalf("1x: %q", s)
	}
	s = describeDesktopCapture(desktopCaptureRect{X: 100, Y: 50, W: 960, H: 540, Label: `frontmost window "Inbox"`, Kind: "window"}, ResultImage{Width: 480, Height: 270}, 2)
	if !strings.Contains(s, "2.00x: screen = image pixel x 0.50 + origin (100,50)") || !strings.Contains(s, "window capture") {
		t.Fatalf("2x: %q", s)
	}
}

func mustDecodeB64(t *testing.T, s string) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestDesktopMaskTypeResult(t *testing.T) {
	p := desktopParams{Action: "type", Text: "s3cret!", Ref: "@d2"}
	res := desktopMaskTypeResult(Result{Content: "Typed: s3cret!"}, p, true)
	if strings.Contains(res.Content, "s3cret") || !strings.Contains(res.Content, "7 characters into password field @d2") {
		t.Fatalf("mask = %q", res.Content)
	}
	if got := desktopMaskTypeResult(Result{Content: "Typed: s3cret!"}, p, false); got.Content != "Typed: s3cret!" {
		t.Fatal("non-secure type keeps its transcript")
	}
	if got := desktopMaskTypeResult(Result{IsError: true, Content: "failed"}, p, true); got.Content != "failed" {
		t.Fatal("errors are not rewritten")
	}
}

func TestClampDesktopDefaultsNewFields(t *testing.T) {
	var p desktopParams
	p.SettleMode = "weird"
	p.Capture = "weird"
	p.Format = "png"
	p.OCR = "on"
	p.MaxWidth = 99999
	p.State = "disappear"
	p.Actions = make([]json.RawMessage, desktopBatchCap+5)
	clampDesktopDefaults(&p)
	if p.SettleMode != "fixed" || p.Capture != "auto" || p.Format != "png" || p.OCR != "on" || p.MaxWidth != 20000 || p.State != "disappear" {
		t.Fatalf("clamp: %+v", p)
	}
	if len(p.Actions) != desktopBatchCap {
		t.Fatalf("actions cap = %d", len(p.Actions))
	}
	p.Format = "gif"
	clampDesktopDefaults(&p)
	if p.Format != "jpeg" {
		t.Fatalf("format default = %q", p.Format)
	}
	if !desktopAnnotate(p) {
		t.Fatal("annotate defaults to on")
	}
	no := false
	p.Annotate = &no
	if desktopAnnotate(p) {
		t.Fatal("annotate=false must be honoured")
	}
}

func TestRenderDesktopElementsUsesView(t *testing.T) {
	els := storeDesktopRefs([]desktopElement{{Role: "AXButton", Label: "Save", X: 220, Y: 160, W: 40, H: 20, Interactive: true}})
	lines, _ := renderDesktopElements(els, 10, desktopView{ox: 120, oy: 60, scale: 2})
	if len(lines) != 1 || !strings.Contains(lines[0], `"Save" center (60,55) 20x10`) {
		t.Fatalf("line = %q", lines[0])
	}
}

func TestElementsIntersectingAndDialogs(t *testing.T) {
	target := desktopCaptureRect{X: 100, Y: 100, W: 200, H: 200}
	els := []desktopElement{
		{Role: "AXButton", X: 120, Y: 120, W: 10, H: 10},
		{Role: "AXButton", X: 400, Y: 400, W: 10, H: 10},
		{Role: "AXButton"},
		{Role: "AXSheet", X: 150, Y: 150, W: 50, H: 50, Label: "Sheet"},
	}
	got := elementsIntersecting(els, target)
	if len(got) != 2 {
		t.Fatalf("intersecting = %d", len(got))
	}
	dialogs := desktopDialogElements(els)
	if len(dialogs) != 1 || dialogs[0].Label != "Sheet" {
		t.Fatalf("dialogs = %+v", dialogs)
	}
	if len(elementsIntersecting(els, desktopCaptureRect{})) != 4 {
		t.Fatal("no target = keep everything framed")
	}
}

func TestGreyGrid(t *testing.T) {
	img := goimage.NewRGBA(goimage.Rect(0, 0, 64, 36))
	for x := 0; x < 64; x++ {
		for y := 0; y < 36; y++ {
			if x < 32 {
				img.Set(x, y, color.White)
			} else {
				img.Set(x, y, color.Black)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	grid := greyGrid(buf.Bytes())
	if len(grid) != desktopStableGridW*desktopStableGridH {
		t.Fatalf("grid len = %d", len(grid))
	}
	if grid[0] < 200 || grid[desktopStableGridW-1] > 50 {
		t.Fatalf("grid sampling wrong: %d %d", grid[0], grid[desktopStableGridW-1])
	}
	if greyGrid([]byte("not an image")) != nil {
		t.Fatal("garbage must yield nil")
	}
}
