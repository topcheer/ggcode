//go:build windows

package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/image"
)

// desktopFrontmostElements walks the foreground window's UI Automation tree
// (ControlView) through Windows PowerShell + System.Windows.Automation.
// PowerShell is started WITHOUT DPI awareness on purpose: the Go process is
// DPI-unaware too, so UIA rectangles and SendInput coordinates are both
// virtualized to the same logical desktop.
//
// Bounds: desktopUIAMaxNodes elements, maxDepth levels, 8 s - UIA crosses a
// process boundary per element, so a large window is cut off rather than hang.
// The walk uses the RAW view: Chromium/Edge keep their web content out of the
// control view (seen live: 40 chrome nodes, no Document/Edit/Button), so the
// control view showed the browser's toolbar and nothing of the page. The raw
// view of an Edge app window costs ~260 nodes / ~350 ms.

const desktopUIAMaxNodes = 600

const desktopUIAWalkPS = `
$ErrorActionPreference = 'Stop'
try {
  # Labels come back as UTF-8 whatever the system code page is (a CP936
  # console garbled every Chinese label into the JSON).
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  Add-Type -AssemblyName UIAutomationClient
  Add-Type -AssemblyName UIAutomationTypes
  Add-Type @'
using System;
using System.Runtime.InteropServices;
public class Win32Fg { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); }
'@
  $h = [Win32Fg]::GetForegroundWindow()
  if ($h -eq [IntPtr]::Zero) { Write-Output '{"error":"no foreground window"}'; exit 0 }
  $root = [System.Windows.Automation.AutomationElement]::FromHandle($h)
  $wb = $root.Current.BoundingRectangle
  if ($wb.IsEmpty -or [double]::IsInfinity($wb.X) -or [double]::IsInfinity($wb.Y) -or [double]::IsInfinity($wb.Width) -or [double]::IsInfinity($wb.Height)) {
    $wx = 0; $wy = 0; $ww = 0; $wh = 0
  } else {
    $wx = [int]$wb.X; $wy = [int]$wb.Y; $ww = [int]$wb.Width; $wh = [int]$wb.Height
  }
  $walker = [System.Windows.Automation.TreeWalker]::RawViewWalker
  $interactive = @('Button','CheckBox','ComboBox','Edit','Hyperlink','ListItem','MenuItem','RadioButton','Slider','Spinner','TabItem','TreeItem','DataItem','SplitButton','Thumb')
  $containers = @('Pane','Group','Window','ToolBar','MenuBar','StatusBar','TitleBar','Menu','Separator','List','Tree','DataGrid','Tab','ScrollViewer','Custom')
  $nodes = New-Object System.Collections.ArrayList
  $queue = New-Object System.Collections.Queue
  $queue.Enqueue(@{ el = $root; depth = 0 })
  $sw = [System.Diagnostics.Stopwatch]::StartNew()
  $maxNodes = __MAXNODES__; $maxDepth = __MAXDEPTH__
  while ($queue.Count -gt 0 -and $nodes.Count -lt $maxNodes -and $sw.ElapsedMilliseconds -lt 8000) {
    $item = $queue.Dequeue(); $el = $item.el; $d = $item.depth
    try { $c = $el.Current } catch { continue }
    $type = $c.ControlType.ProgrammaticName -replace '^ControlType\.', ''
    $role = 'AX' + $type
    if ($type -eq 'Edit' -and $c.IsPassword) { $role = 'AXSecureTextField' }
    if ($type -eq 'Window' -and $c.ClassName -eq '#32770') { $role = 'AXDialog' }
    $r = $c.BoundingRectangle
    # An off-screen element reports Rect.Empty (infinite coordinates): casting
    # that to Int32 threw and lost the whole walk (seen live: the element list
    # of Edge was unavailable on every Windows run of screen-eval).
    if ($r.IsEmpty -or [double]::IsInfinity($r.X) -or [double]::IsInfinity($r.Y) -or [double]::IsInfinity($r.Width) -or [double]::IsInfinity($r.Height)) {
      $rx = 0; $ry = 0; $rw = 0; $rh = 0
    } else {
      $rx = [int]$r.X; $ry = [int]$r.Y; $rw = [int]$r.Width; $rh = [int]$r.Height
    }
    $nodes.Add(@{ role = $role; label = $c.Name; x = $rx; y = $ry; w = $rw; h = $rh;
                  depth = $d; enabled = $c.IsEnabled; interactive = ($interactive -contains $type);
                  container = ($containers -contains $type) }) | Out-Null
    if ($d -lt $maxDepth) {
      try {
        $child = $walker.GetFirstChild($el)
        while ($child -ne $null -and $nodes.Count -lt $maxNodes) {
          $queue.Enqueue(@{ el = $child; depth = $d + 1 })
          $child = $walker.GetNextSibling($child)
        }
      } catch {}
    }
  }
  @{ app = $root.Current.Name; win = @{ x = $wx; y = $wy; w = $ww; h = $wh }; elements = $nodes } | ConvertTo-Json -Depth 3 -Compress
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

type desktopUIAFlat struct {
	Role        string      `json:"role"`
	Label       string      `json:"label"`
	X           json.Number `json:"x"`
	Y           json.Number `json:"y"`
	W           json.Number `json:"w"`
	H           json.Number `json:"h"`
	Enabled     bool        `json:"enabled"`
	Interactive bool        `json:"interactive"`
	Container   bool        `json:"container"`
}

func desktopFrontmostElements(ctx context.Context, maxDepth int) (desktopFrontmostInfo, error) {
	// Chromium nests web content 8-11 levels deep under the browser frame
	// (a dialog's buttons two more, and any wrapper inside the page one more
	// again: the eval page's Submit button sits under a <div> at depth 15,
	// so a 14-level walk listed the form's inputs and the div but not the
	// button). This is a MINIMUM, like the mac walk's native floor - not a
	// default the caller can override with 0.
	const minDepth = 18
	if maxDepth < minDepth {
		maxDepth = minDepth
	}
	script := strings.ReplaceAll(desktopUIAWalkPS, "__MAXNODES__", fmt.Sprint(desktopUIAMaxNodes))
	script = strings.ReplaceAll(script, "__MAXDEPTH__", fmt.Sprint(maxDepth))
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if raw := strings.TrimSpace(os.Getenv("GGCODE_UIA_RAW")); raw != "" {
		// Diagnostic: keep every unfiltered walk when a page element seems to be
		// missing from the observation (mirror of GGCODE_ATSPI_RAW on Linux).
		// Appended, one walk per line, so the first walk survives.
		if f, ferr := os.OpenFile(raw, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); ferr == nil {
			_, _ = f.Write(out)
			_, _ = f.Write([]byte("\n"))
			_ = f.Close()
		}
	}
	if err != nil {
		return desktopFrontmostInfo{}, fmt.Errorf("ui automation walk: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var res desktopUIAWalkResult
	if err := json.Unmarshal(trimToolOutput(out), &res); err != nil {
		return desktopFrontmostInfo{}, fmt.Errorf("decode ui automation walk: %w", err)
	}
	if res.Error != "" {
		return desktopFrontmostInfo{}, fmt.Errorf("ui automation walk: %s", res.Error)
	}
	els := make([]desktopElement, 0, len(res.Elements))
	for _, f := range res.Elements {
		x, _ := f.X.Float64()
		y, _ := f.Y.Float64()
		w, _ := f.W.Float64()
		h, _ := f.H.Float64()
		els = append(els, desktopElement{
			Role: f.Role, Label: f.Label, X: x, Y: y, W: w, H: h,
			Enabled: f.Enabled, Interactive: f.Interactive,
		})
	}
	return desktopFrontmostInfo{App: res.App, Elements: els, Bounds: res.Win.bounds(), Truncated: len(res.Elements) >= desktopUIAMaxNodes}, nil
}

// desktopUIAWalkResult is the JSON the walk script prints: the bottom/right
// elements of the frontmost window plus the window's own rect (win).
type desktopUIAWalkResult struct {
	Error    string            `json:"error"`
	App      string            `json:"app"`
	Elements []desktopUIAFlat  `json:"elements"`
	Win      desktopUIAWinRect `json:"win"`
}

type desktopUIAWinRect struct {
	X json.Number `json:"x"`
	Y json.Number `json:"y"`
	W json.Number `json:"w"`
	H json.Number `json:"h"`
}

// bounds turns the walked window's rect into the desktopWindow the observation
// clips element visibility against.
func (w desktopUIAWinRect) bounds() desktopWindow {
	x, _ := w.X.Float64()
	y, _ := w.Y.Float64()
	ww, _ := w.W.Float64()
	hh, _ := w.H.Float64()
	b := desktopWindow{X: x, Y: y, W: ww, H: hh}
	b.Valid = ww > 0 && hh > 0
	return b
}

func desktopPrimaryLogicalSize(ctx context.Context) (int, int, float64, error) {
	displays, err := image.ListDisplays()
	if err != nil {
		return 0, 0, 0, err
	}
	for _, d := range displays {
		if d.IsPrimary {
			return d.Width, d.Height, 0, nil
		}
	}
	if len(displays) > 0 {
		return displays[0].Width, displays[0].Height, 0, nil
	}
	return 0, 0, 0, fmt.Errorf("no displays")
}

func desktopObserveDisplayIndex() int { return 0 }

func desktopSelectAllCombo() string { return "ctrl+a" }
