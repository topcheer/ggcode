//go:build windows

package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/image"
)

// Windows capture target: one PowerShell probe (DPI-aware, like the
// screenshot script) for the cursor, the screens and the foreground window
// in PHYSICAL pixels; the rect is converted to logical points with the
// probed DPI so the element list and the image stay in one coordinate
// system (the Go process and the UIA probe are DPI-unaware = logical).

const desktopCaptureProbePS = `
$ErrorActionPreference = 'Stop'
try {
  Add-Type -AssemblyName System.Windows.Forms
  Add-Type -AssemblyName System.Drawing
  Add-Type @'
using System;
using System.Runtime.InteropServices;
public class Win32Cap {
  [DllImport("user32.dll")] public static extern bool SetProcessDpiAwarenessContext(IntPtr value);
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow();
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);
  [StructLayout(LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }
}
'@
  if (-not [Win32Cap]::SetProcessDpiAwarenessContext([IntPtr](-4))) { [Win32Cap]::SetProcessDPIAware() | Out-Null }
  $p = [System.Windows.Forms.Cursor]::Position
  $screens = @([System.Windows.Forms.Screen]::AllScreens | ForEach-Object {
    @{ x = $_.Bounds.X; y = $_.Bounds.Y; w = $_.Bounds.Width; h = $_.Bounds.Height; primary = $_.Primary } })
  $front = $null
  $h = [Win32Cap]::GetForegroundWindow()
  if ($h -ne [IntPtr]::Zero) {
    $rect = New-Object Win32Cap+RECT
    if ([Win32Cap]::GetWindowRect($h, [ref]$rect)) {
      $t = (Get-Process | Where-Object { $_.MainWindowHandle -eq $h } | Select-Object -First 1).MainWindowTitle
      $front = @{ x = $rect.Left; y = $rect.Top; w = $rect.Right - $rect.Left; h = $rect.Bottom - $rect.Top; title = [string]$t }
    }
  }
  $bmp = New-Object System.Drawing.Bitmap 1, 1
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $dpi = $g.DpiX
  $g.Dispose(); $bmp.Dispose()
  @{ mouse = @{ x = $p.X; y = $p.Y }; screens = $screens; front = $front; dpi = $dpi } | ConvertTo-Json -Depth 4 -Compress
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

type winScreenProbe struct {
	X, Y, W, H int
	Primary    bool
}

type winCaptureProbe struct {
	Error   string `json:"error"`
	Mouse   struct{ X, Y int }
	Screens []winScreenProbe
	Front   *struct {
		X, Y, W, H int
		Title      string
	}
	DPI float64
}

func desktopCaptureTarget(ctx context.Context, mode string) (desktopCaptureRect, error) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", desktopCaptureProbePS).CombinedOutput()
	if err != nil {
		return desktopCaptureRect{}, fmt.Errorf("capture probe: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var probe winCaptureProbe
	if err := json.Unmarshal(trimToolOutput(out), &probe); err != nil {
		return desktopCaptureRect{}, fmt.Errorf("decode capture probe: %w", err)
	}
	if probe.Error != "" || len(probe.Screens) == 0 {
		return desktopCaptureRect{}, fmt.Errorf("capture probe: %s", probe.Error)
	}
	scale := probe.DPI / 96
	if scale <= 0 {
		scale = 1
	}
	primary := 0
	for i, s := range probe.Screens {
		if s.Primary {
			primary = i
			break
		}
	}
	px := func(v int) int { return int(float64(v)/scale + 0.5) }

	if mode == "window" && probe.Front != nil && probe.Front.W > 0 && probe.Front.H > 0 {
		f := probe.Front
		label := "frontmost window"
		if f.Title != "" {
			label += fmt.Sprintf(" %q", f.Title)
		}
		return desktopCaptureRect{
			X: px(f.X), Y: px(f.Y), W: px(f.W), H: px(f.H), Scale: scale, Kind: "window", Label: label,
			Region: image.ScreenshotRegion{X: f.X, Y: f.Y, Width: f.W, Height: f.H}, MaxWidth: px(f.W),
		}, nil
	}
	s := probe.Screens[primary]
	label := "primary display"
	if mode != "display" {
		for i, c := range probe.Screens {
			if probe.Mouse.X >= c.X && probe.Mouse.X < c.X+c.W && probe.Mouse.Y >= c.Y && probe.Mouse.Y < c.Y+c.H {
				s = c
				if i != primary {
					label = "display under cursor"
				}
				break
			}
		}
	}
	return desktopCaptureRect{
		X: px(s.X), Y: px(s.Y), W: px(s.W), H: px(s.H), Scale: scale, Kind: "display", Label: label,
		Region: image.ScreenshotRegion{X: s.X, Y: s.Y, Width: s.W, Height: s.H}, MaxWidth: px(s.W),
	}, nil
}

func trimToolOutput(b []byte) []byte { return []byte(strings.TrimSpace(string(b))) }

func menuItems(ctx context.Context, p desktopParams) (Result, error) {
	return Result{IsError: true, Content: "menu_items is macOS-only for now; click the menu bar with x/y and observe"}, nil
}
