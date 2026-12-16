//go:build windows

package win

import (
	"fmt"
	"math"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/topcheer/ggcode/internal/screen"
)

// Input posts planned events through SendInput. It implements
// screen.InputBackend. The process must run in an interactive session (the
// WinSta0 window station); a service session accepts the calls but they never
// reach a desktop, so the tool layer checks Interactive first.
type Input struct{}

// NewInput returns the SendInput input backend.
func NewInput() *Input { return &Input{} }

// Name implements screen.InputBackend.
func (*Input) Name() string { return "win-sendinput" }

// SendInput constants.
const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800
	mouseHWheel     = 0x1000

	keyUpFlag   = 0x0002
	keyUnicode  = 0x0004
	wheelDelta  = 120
	mapVKToVSC  = 0
	typeChunkSz = 20 // matches screen.TypeChunkUnits
)

type mouseInput struct {
	Dx, Dy    int32
	MouseData uint32
	DwFlags   uint32
	Time      uint32
	_         uint32
	ExtraInfo uintptr
}

type keyboardInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	_         uint32
	ExtraInfo uintptr
}

type winInput struct {
	Type uint32
	_    uint32
	U    [32]byte
}

func (in *winInput) setMouse(mi mouseInput) {
	in.Type = inputMouse
	copy(in.U[:], (*[32]byte)(unsafe.Pointer(&mi))[:])
}

func (in *winInput) setKeyboard(ki keyboardInput) {
	in.Type = inputKeyboard
	copy(in.U[:], (*[32]byte)(unsafe.Pointer(&ki))[:])
}

func sendInputs(inputs []winInput) error {
	if len(inputs) == 0 {
		return nil
	}
	n, _, _ := procSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), unsafe.Sizeof(winInput{}))
	if n != uintptr(len(inputs)) {
		return fmt.Errorf("screen/win: SendInput delivered %d of %d events", n, len(inputs))
	}
	return nil
}

func buttonFlags(button string) (down, up uint32, ok bool) {
	switch screen.NormalizeButton(button) {
	case "right":
		return mouseRightDown, mouseRightUp, true
	case "middle":
		return mouseMiddleDown, mouseMiddleUp, true
	case "left", "":
		return mouseLeftDown, mouseLeftUp, true
	}
	return 0, 0, false
}

// Post implements screen.InputBackend: one planned event becomes one or two
// SendInput records. Unknown key names are an error (nothing is posted).
func (in *Input) Post(e screen.Event) error {
	switch e.Kind {
	case screen.EventMouseMove, screen.EventMouseDown, screen.EventMouseUp, screen.EventMouseDrag:
		return in.postMouse(e)
	case screen.EventKeyDown, screen.EventKeyUp:
		return postKey(e)
	case screen.EventUnicode:
		return postUnicode(e.Text)
	case screen.EventScroll:
		return postScroll(e)
	case screen.EventSleep:
		// Sleeps are paced by screen.PostAll; a bare sleep event posts nothing.
		return nil
	}
	return fmt.Errorf("screen/win: unsupported event kind %q", e.Kind)
}

// postMouse places the pointer with SetCursorPos (exact landing, generates
// WM_MOUSEMOVE, no virtual-screen normalization) and posts the button half.
func (*Input) postMouse(e screen.Event) error {
	x, y := e.X, e.Y
	if !e.HasPos {
		cx, cy, err := CursorPosition()
		if err != nil {
			return err
		}
		x, y = cx, cy
	}
	if ok, _, err := procSetCursorPos.Call(uintptr(int32(math.Round(x))), uintptr(int32(math.Round(y)))); ok == 0 {
		return fmt.Errorf("screen/win: SetCursorPos failed: %w", err)
	}
	if e.Kind == screen.EventMouseMove || e.Kind == screen.EventMouseDrag {
		return nil
	}
	down, up, ok := buttonFlags(e.Button)
	if !ok {
		return fmt.Errorf("screen/win: unsupported mouse button %q", e.Button)
	}
	var in winInput
	if e.Kind == screen.EventMouseDown {
		in.setMouse(mouseInput{DwFlags: down})
	} else {
		in.setMouse(mouseInput{DwFlags: up})
	}
	return sendInputs([]winInput{in})
}

// postKey taps one virtual key. The chord's modifier key_down events were
// posted as their own events by planPress, so the modifiers arrive held.
func postKey(e screen.Event) error {
	vk, ok := VKCode(e.Key)
	if !ok {
		return fmt.Errorf("screen/win: unknown key %q", e.Key)
	}
	scan, _, _ := procMapVirtualKeyW.Call(uintptr(vk), mapVKToVSC)
	flags := uint32(0)
	if e.Kind == screen.EventKeyUp {
		flags = keyUpFlag
	}
	var in winInput
	in.setKeyboard(keyboardInput{Vk: vk, Scan: uint16(scan), Flags: flags})
	return sendInputs([]winInput{in})
}

// postUnicode types text as KEYEVENTF_UNICODE pairs in chunks, so one
// SendInput batch never grows unbounded for long strings.
func postUnicode(text string) error {
	if text == "" {
		return nil
	}
	units := utf16.Encode([]rune(text))
	for start := 0; start < len(units); start += typeChunkSz {
		end := min(start+typeChunkSz, len(units))
		inputs := make([]winInput, 0, 2*(end-start))
		for _, u := range units[start:end] {
			var down, up winInput
			down.setKeyboard(keyboardInput{Scan: u, Flags: keyUnicode})
			up.setKeyboard(keyboardInput{Scan: u, Flags: keyUnicode | keyUpFlag})
			inputs = append(inputs, down, up)
		}
		if err := sendInputs(inputs); err != nil {
			return err
		}
	}
	return nil
}

// postScroll maps line units to wheel notches: CGEvent's negative-is-down
// sign becomes negative wheel data (Windows: positive scrolls up, positive
// horizontal wheel scrolls right).
func postScroll(e screen.Event) error {
	var inputs []winInput
	if e.DY != 0 {
		var in winInput
		in.setMouse(mouseInput{MouseData: uint32(int32(e.DY * wheelDelta)), DwFlags: mouseWheel})
		inputs = append(inputs, in)
	}
	if e.DX != 0 {
		var in winInput
		in.setMouse(mouseInput{MouseData: uint32(int32(e.DX * wheelDelta)), DwFlags: mouseHWheel})
		inputs = append(inputs, in)
	}
	return sendInputs(inputs)
}

// CursorPosition returns the pointer location in screen pixels.
func CursorPosition() (float64, float64, error) {
	var pt point
	if ok, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok == 0 {
		return 0, 0, fmt.Errorf("screen/win: GetCursorPos failed: %w", err)
	}
	return float64(pt.X), float64(pt.Y), nil
}

var (
	user32                  = syscall.NewLazyDLL("user32.dll")
	gdi32                   = syscall.NewLazyDLL("gdi32.dll")
	procSendInput           = user32.NewProc("SendInput")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procSetCursorPos        = user32.NewProc("SetCursorPos")
	procMapVirtualKeyW      = user32.NewProc("MapVirtualKeyW")
	procGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	procEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW     = user32.NewProc("GetMonitorInfoW")
	procGetDC               = user32.NewProc("GetDC")
	procReleaseDC           = user32.NewProc("ReleaseDC")
	procCreateCompatibleDC  = gdi32.NewProc("CreateCompatibleDC")
	procDeleteDC            = gdi32.NewProc("DeleteDC")
	procCreateDIBSection    = gdi32.NewProc("CreateDIBSection")
	procSelectObject        = gdi32.NewProc("SelectObject")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
	procBitBlt              = gdi32.NewProc("BitBlt")
	procGetProcessWStation  = user32.NewProc("GetProcessWindowStation")
	procGetUserObjectInfo   = user32.NewProc("GetUserObjectInformationW")
)

type point struct{ X, Y int32 }

type rect struct{ Left, Top, Right, Bottom int32 }

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type bitmapInfoHeader struct {
	Size          uint32
	Width, Height int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

// GDI constants.
const (
	srccopy         = 0x00CC0020
	biRGB           = 0
	dibRGBColors    = 0
	monitorInfoSize = 40
)
