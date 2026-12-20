//go:build windows

package tool

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	goimage "image"
	stdpng "image/png"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/screen"
	xdraw "golang.org/x/image/draw"
)

// Background control on Windows runs through UI Automation from PowerShell.
// Every call is one PowerShell process (there is no in-process UIA binding):
// a walk costs ~0.4-3 s depending on the window, an action ~0.5-1.5 s. The
// "handle" kept for an element is its UIA RuntimeId (stable for the element's
// lifetime, valid across processes), re-found by walking the window again
// when an action runs.
//
// PowerShell is started WITHOUT DPI awareness on purpose: the Go process is
// DPI-unaware too, so UIA rectangles and SendInput coordinates are both
// virtualized to the same logical desktop.

func init() {
	registerDesktopAXHooks(desktopAXHooks{
		Walk:       desktopAXWalkWindows,
		FindPID:    desktopFindPIDWindows,
		GrabWindow: desktopGrabWindowWindows,
	})
}

const desktopUIAMaxNodes = 600

// desktopUIAWalkAnyPS walks the window of a process (pid 0 = the foreground
// window) through the RAW view, reporting every element's RuntimeId, the UIA
// patterns it supports (as AX-style action names) and an Edit's value.
const desktopUIAWalkAnyPS = `
$ErrorActionPreference = 'Stop'
try {
  # Labels come back as UTF-8 whatever the system code page is (a CP936
  # console garbled every Chinese label into the JSON).
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  Add-Type -AssemblyName UIAutomationClient
  Add-Type -AssemblyName UIAutomationTypes
  $AE = [System.Windows.Automation.AutomationElement]
  $root = $null
  if (__PID__ -gt 0) {
    # The process's largest top-level window: a background app keeps its
    # window, nothing is raised to find it.
    $cond = New-Object System.Windows.Automation.PropertyCondition($AE::ProcessIdProperty, [int]__PID__)
    $wins = $AE::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children, $cond)
    $best = $null; $bestArea = -1.0
    foreach ($w in $wins) {
      try { $r = $w.Current.BoundingRectangle } catch { continue }
      if ($r.IsEmpty -or [double]::IsInfinity($r.Width) -or [double]::IsInfinity($r.Height)) { continue }
      $area = $r.Width * $r.Height
      if ($area -gt $bestArea) { $bestArea = $area; $best = $w }
    }
    if ($best -eq $null) { Write-Output '{"error":"that process has no window on this desktop (is it running?)"}'; exit 0 }
    $root = $best
  } else {
    Add-Type @'
using System;
using System.Runtime.InteropServices;
public class Win32Fg { [DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); }
'@
    $h = [Win32Fg]::GetForegroundWindow()
    if ($h -eq [IntPtr]::Zero) { Write-Output '{"error":"no foreground window"}'; exit 0 }
    $root = $AE::FromHandle($h)
  }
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
  $patternQueries = 0
  $IP = [System.Windows.Automation.InvokePattern]::Pattern
  $TP = [System.Windows.Automation.TogglePattern]::Pattern
  $SP = [System.Windows.Automation.SelectionItemPattern]::Pattern
  $EP = [System.Windows.Automation.ExpandCollapsePattern]::Pattern
  $SCP = [System.Windows.Automation.ScrollItemPattern]::Pattern
  $VP = [System.Windows.Automation.ValuePattern]::Pattern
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
    # The handle for background actions, and what they can do here: one IPC
    # per pattern, so only for interactive elements and bounded.
    $rid = ($el.GetRuntimeId() -join '.')
    $acts = @()
    $val = ''
    $isInteractive = ($interactive -contains $type)
    $p = $null
    # A text field or document carries its content through ValuePattern
    # (never a password's): one IPC, only for those.
    if (($type -eq 'Edit' -or $type -eq 'Document') -and -not $c.IsPassword -and $el.TryGetCurrentPattern($VP, [ref]$p)) {
      $acts += 'AXValue'
      try { $val = [string]$p.Current.Value } catch {}
    }
    if ($isInteractive -and $patternQueries -lt 200) {
      $patternQueries++
      if ($el.TryGetCurrentPattern($IP, [ref]$p)) { $acts += 'AXPress' }
      if ($el.TryGetCurrentPattern($TP, [ref]$p)) { $acts += 'AXPress' }
      if ($el.TryGetCurrentPattern($SP, [ref]$p)) { $acts += 'AXPress' }
      if ($el.TryGetCurrentPattern($EP, [ref]$p)) { $acts += 'AXShowMenu' }
      if ($el.TryGetCurrentPattern($SCP, [ref]$p)) { $acts += 'AXScrollToVisible' }
    }
    $nodes.Add(@{ role = $role; label = $c.Name; x = $rx; y = $ry; w = $rw; h = $rh;
                  depth = $d; enabled = $c.IsEnabled; interactive = $isInteractive;
                  container = ($containers -contains $type); rid = $rid; actions = $acts; value = $val }) | Out-Null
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
  @{ app = $root.Current.Name; pid = $root.Current.ProcessId; hwnd = $root.Current.NativeWindowHandle;
     win = @{ x = $wx; y = $wy; w = $ww; h = $wh }; elements = $nodes } | ConvertTo-Json -Depth 4 -Compress
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

// desktopUIAActPS re-finds an element by RuntimeId in a process's window and
// performs one action on it. The application is never activated: Invoke,
// Toggle, Select and Expand are UIA patterns, text goes in through
// ValuePattern (no keystrokes).
const desktopUIAActPS = `
$ErrorActionPreference = 'Stop'
try {
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  Add-Type -AssemblyName UIAutomationClient
  Add-Type -AssemblyName UIAutomationTypes
  $AE = [System.Windows.Automation.AutomationElement]
  $cond = New-Object System.Windows.Automation.PropertyCondition($AE::ProcessIdProperty, [int]__PID__)
  $wins = $AE::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children, $cond)
  $root = $null; $bestArea = -1.0
  foreach ($w in $wins) {
    try { $r = $w.Current.BoundingRectangle } catch { continue }
    if ($r.IsEmpty -or [double]::IsInfinity($r.Width) -or [double]::IsInfinity($r.Height)) { continue }
    $area = $r.Width * $r.Height
    if ($area -gt $bestArea) { $bestArea = $area; $root = $w }
  }
  if ($root -eq $null) { Write-Output '{"error":"that process has no window on this desktop (is it running?)"}'; exit 0 }
  $rid = '__RID__'
  $target = $null
  $all = $root.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
  foreach ($e in $all) { if ((($e.GetRuntimeId()) -join '.') -eq $rid) { $target = $e; break } }
  if ($target -eq $null) { Write-Output '{"error":"element not found: the window changed since the observation - observe again and retry"}'; exit 0 }
  $op = '__OP__'
  $text = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('__TEXT__'))
  $p = $null
  switch ($op) {
    'press' {
      if ($target.TryGetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern, [ref]$p)) { $p.Invoke() }
      elseif ($target.TryGetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern, [ref]$p)) { $p.Toggle() }
      elseif ($target.TryGetCurrentPattern([System.Windows.Automation.SelectionItemPattern]::Pattern, [ref]$p)) { $p.Select() }
      elseif ($target.TryGetCurrentPattern([System.Windows.Automation.ExpandCollapsePattern]::Pattern, [ref]$p)) { $p.Expand() }
      else { Write-Output '{"error":"press: the element supports none of Invoke, Toggle, Select, Expand"}'; exit 0 }
    }
    'setvalue' {
      if (-not $target.TryGetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern, [ref]$p)) { Write-Output '{"error":"set value: the element has no Value pattern (not a text field)"}'; exit 0 }
      $p.SetValue($text)
    }
    'insert' {
      if (-not $target.TryGetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern, [ref]$p)) { Write-Output '{"error":"insert text: the element has no Value pattern (not a text field)"}'; exit 0 }
      $p.SetValue([string]$p.Current.Value + $text)
    }
    'scroll' {
      if (-not $target.TryGetCurrentPattern([System.Windows.Automation.ScrollItemPattern]::Pattern, [ref]$p)) { Write-Output '{"error":"scroll: the element has no ScrollItem pattern"}'; exit 0 }
      $p.ScrollIntoView()
    }
    default { Write-Output '{"error":"unknown action"}'; exit 0 }
  }
  Write-Output '{"ok":true}'
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

// desktopUIAFindPIDPS resolves an application by process name or window title.
const desktopUIAFindPIDPS = `
$ErrorActionPreference = 'Stop'
try {
  [Console]::OutputEncoding = [System.Text.Encoding]::UTF8
  $q = [System.Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('__QUERY__'))
  $p = Get-Process -Name $q -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 } | Select-Object -First 1
  if ($p -eq $null) { $p = Get-Process -Name $q -ErrorAction SilentlyContinue | Select-Object -First 1 }
  if ($p -eq $null) { $p = Get-Process -Name ($q + '*') -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 } | Select-Object -First 1 }
  if ($p -eq $null) { $p = Get-Process -Name ('*' + $q + '*') -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 } | Select-Object -First 1 }
  if ($p -eq $null) { $p = Get-Process -Name ('*' + $q + '*') -ErrorAction SilentlyContinue | Select-Object -First 1 }
  if ($p -eq $null) { $p = Get-Process | Where-Object { $_.MainWindowTitle -like ('*' + $q + '*') } | Select-Object -First 1 }
  if ($p -eq $null) { Write-Output '{"pid":0}'; exit 0 }
  Write-Output ('{"pid":' + $p.Id + ',"name":"' + ($p.ProcessName -replace '"','''') + '"}')
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

// desktopUIAPrintWindowPS captures a process's window with PrintWindow
// (PW_RENDERFULLCONTENT: the DWM renders the window as it composes it, so an
// occluded window still comes out) and prints the PNG as base64.
const desktopUIAPrintWindowPS = `
$ErrorActionPreference = 'Stop'
try {
  Add-Type -AssemblyName UIAutomationClient
  Add-Type -AssemblyName UIAutomationTypes
  Add-Type -AssemblyName System.Drawing
  Add-Type @'
using System;
using System.Runtime.InteropServices;
public class Win32PW {
  [DllImport("user32.dll")] public static extern bool SetProcessDpiAwarenessContext(IntPtr value);
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  [DllImport("user32.dll")] public static extern bool PrintWindow(IntPtr hWnd, IntPtr hdcBlt, uint nFlags);
}
'@
  if (-not [Win32PW]::SetProcessDpiAwarenessContext([IntPtr](-4))) { [Win32PW]::SetProcessDPIAware() | Out-Null }
  $AE = [System.Windows.Automation.AutomationElement]
  $cond = New-Object System.Windows.Automation.PropertyCondition($AE::ProcessIdProperty, [int]__PID__)
  $wins = $AE::RootElement.FindAll([System.Windows.Automation.TreeScope]::Children, $cond)
  $root = $null; $bestArea = -1.0
  foreach ($w in $wins) {
    try { $r = $w.Current.BoundingRectangle } catch { continue }
    if ($r.IsEmpty -or [double]::IsInfinity($r.Width) -or [double]::IsInfinity($r.Height)) { continue }
    $area = $r.Width * $r.Height
    if ($area -gt $bestArea) { $bestArea = $area; $root = $w }
  }
  if ($root -eq $null) { Write-Output '{"error":"that process has no window on this desktop"}'; exit 0 }
  # Physical pixels from here on (the capture is DPI-aware); the window rect
  # read above was logical, so re-read it now.
  $hwnd = [IntPtr]$root.Current.NativeWindowHandle
  $wr = $root.Current.BoundingRectangle
  $w = [int][Math]::Round($wr.Width); $h = [int][Math]::Round($wr.Height)
  if ($w -le 0 -or $h -le 0) { Write-Output '{"error":"empty window rect"}'; exit 0 }
  $bmp = New-Object System.Drawing.Bitmap $w, $h
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $hdc = $g.GetHdc()
  $ok = [Win32PW]::PrintWindow($hwnd, $hdc, 2)
  $g.ReleaseHdc($hdc); $g.Dispose()
  if (-not $ok) { $bmp.Dispose(); Write-Output '{"error":"PrintWindow failed"}'; exit 0 }
  $ms = New-Object System.IO.MemoryStream
  $bmp.Save($ms, [System.Drawing.Imaging.ImageFormat]::Png); $bmp.Dispose()
  Write-Output ([Convert]::ToBase64String($ms.ToArray()))
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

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

type desktopUIAFlatW struct {
	Role        string      `json:"role"`
	Label       string      `json:"label"`
	X           json.Number `json:"x"`
	Y           json.Number `json:"y"`
	W           json.Number `json:"w"`
	H           json.Number `json:"h"`
	Depth       int         `json:"depth"`
	Enabled     bool        `json:"enabled"`
	Interactive bool        `json:"interactive"`
	Container   bool        `json:"container"`
	RID         string      `json:"rid"`
	Actions     []string    `json:"actions"`
	Value       string      `json:"value"`
}

type desktopUIAWalkAnyResult struct {
	Error    string            `json:"error"`
	App      string            `json:"app"`
	PID      int               `json:"pid"`
	HWND     int               `json:"hwnd"`
	Elements []desktopUIAFlatW `json:"elements"`
	Win      desktopUIAWinRect `json:"win"`
}

// winAXSnapshot is the retained handle set of a Windows walk: the process and
// every element's RuntimeId. Actions re-find the element by RuntimeId.
type winAXSnapshot struct {
	pid    int
	rids   []string
	values []string
}

func (s *winAXSnapshot) act(i int, op, text string) error {
	if i < 0 || i >= len(s.rids) {
		return fmt.Errorf("element index out of range: observe again")
	}
	if s.pid <= 0 {
		return fmt.Errorf("the walk did not record a process: observe again")
	}
	script := strings.ReplaceAll(desktopUIAActPS, "__PID__", strconv.Itoa(s.pid))
	script = strings.ReplaceAll(script, "__RID__", s.rids[i])
	script = strings.ReplaceAll(script, "__OP__", op)
	script = strings.ReplaceAll(script, "__TEXT__", base64.StdEncoding.EncodeToString([]byte(text)))
	out, err := runDesktopPowerShell(script, 20*time.Second)
	if err != nil {
		return err
	}
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if jerr := json.Unmarshal(trimToolOutput(out), &res); jerr != nil {
		return fmt.Errorf("ui automation %s: %w (%s)", op, jerr, desktopPSTail(out))
	}
	if res.Error != "" || !res.OK {
		return fmt.Errorf("%s", res.Error)
	}
	return nil
}

func (s *winAXSnapshot) Press(i int) error                { return s.act(i, "press", "") }
func (s *winAXSnapshot) SetValue(i int, v string) error   { return s.act(i, "setvalue", v) }
func (s *winAXSnapshot) InsertText(i int, t string) error { return s.act(i, "insert", t) }
func (s *winAXSnapshot) ScrollToVisible(i int) error      { return s.act(i, "scroll", "") }
func (s *winAXSnapshot) SetFocused(int, bool) error {
	return fmt.Errorf("focusing an element activates its window on Windows (the user would see it); type with a ref sets the field's value instead")
}
func (s *winAXSnapshot) Confirm(int) error {
	return fmt.Errorf("Windows accessibility has no confirm action for a field (Return needs mode=drive)")
}
func (s *winAXSnapshot) FocusedIndex() int { return -1 } // a background app does not hold the keyboard focus
func (s *winAXSnapshot) FocusedInsertText(string) error {
	return fmt.Errorf("no focused element in a background app on Windows: type with ref=@dN")
}
func (s *winAXSnapshot) FocusedSetValue(string) error { return s.FocusedInsertText("") }
func (s *winAXSnapshot) Value(i int) (string, error) {
	if i < 0 || i >= len(s.values) {
		return "", fmt.Errorf("element index out of range")
	}
	return s.values[i], nil
}
func (s *winAXSnapshot) PID() int { return s.pid }
func (s *winAXSnapshot) Close()   {}

func desktopPSTail(out []byte) string {
	s := strings.TrimSpace(string(out))
	if len(s) > 200 {
		s = s[len(s)-200:]
	}
	return s
}

// runDesktopPowerShell runs a script and returns stdout, failing on a
// non-zero exit (PowerShell prints a JSON error object instead when it can).
func runDesktopPowerShell(script string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("powershell: %w: %s", err, desktopPSTail(out))
	}
	return out, nil
}

// desktopAXWalkWindows walks a process's window (pid 0 = the foreground one)
// keeping every element's RuntimeId. ok=false falls back to an error (there is
// no second walker on Windows).
func desktopAXWalkWindows(pid, maxDepth int) (desktopFrontmostInfo, axActions, bool) {
	// Chromium nests web content 8-11 levels deep under the browser frame (a
	// dialog's buttons two more): a MINIMUM like the mac walk's native floor.
	const minDepth = 18
	if maxDepth < minDepth {
		maxDepth = minDepth
	}
	script := strings.ReplaceAll(desktopUIAWalkAnyPS, "__PID__", strconv.Itoa(pid))
	script = strings.ReplaceAll(script, "__MAXNODES__", fmt.Sprint(desktopUIAMaxNodes))
	script = strings.ReplaceAll(script, "__MAXDEPTH__", fmt.Sprint(maxDepth))
	out, err := runDesktopPowerShell(script, 15*time.Second)
	if raw := strings.TrimSpace(os.Getenv("GGCODE_UIA_RAW")); raw != "" {
		// Diagnostic: keep every walk when a page element seems to be missing
		// from the observation (mirror of GGCODE_ATSPI_RAW on Linux).
		if f, ferr := os.OpenFile(raw, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); ferr == nil {
			_, _ = f.Write(out)
			_, _ = f.Write([]byte("\n"))
			_ = f.Close()
		}
	}
	if err != nil {
		desktopAXSetLastError(err.Error())
		debug.Log("screen", "uia walk (pid %d) failed: %v", pid, err)
		return desktopFrontmostInfo{}, nil, false
	}
	var res desktopUIAWalkAnyResult
	if err := json.Unmarshal(trimToolOutput(out), &res); err != nil {
		desktopAXSetLastError("decode: " + err.Error())
		debug.Log("screen", "uia walk (pid %d) decode: %v", pid, err)
		return desktopFrontmostInfo{}, nil, false
	}
	if res.Error != "" {
		desktopAXSetLastError(res.Error)
		debug.Log("screen", "uia walk (pid %d): %s", pid, res.Error)
		return desktopFrontmostInfo{}, nil, false
	}
	els := make([]desktopElement, 0, len(res.Elements))
	snap := &winAXSnapshot{pid: res.PID}
	for i, f := range res.Elements {
		x, _ := f.X.Float64()
		y, _ := f.Y.Float64()
		w, _ := f.W.Float64()
		h, _ := f.H.Float64()
		label := f.Label
		value := f.Value
		if desktopIsTextRole(f.Role) && value != "" && label != "" && (value == label || strings.HasPrefix(value, strings.TrimSuffix(label, "\u2026"))) {
			label = "" // the content is not the field's name
		}
		els = append(els, desktopElement{
			Role: f.Role, Label: label, X: x, Y: y, W: w, H: h, Depth: f.Depth,
			Enabled: f.Enabled, Interactive: f.Interactive,
			Actions: f.Actions, Value: value, Secure: f.Role == "AXSecureTextField", AX: i,
		})
		snap.rids = append(snap.rids, f.RID)
		snap.values = append(snap.values, value)
	}
	info := desktopFrontmostInfo{App: res.App, Elements: els, Bounds: res.Win.bounds(), Truncated: len(res.Elements) >= desktopUIAMaxNodes}
	return info, snap, true
}

// desktopFrontmostElements walks the foreground window's UI Automation tree,
// keeping the element handles (RuntimeIds) for background actions.
func desktopFrontmostElements(ctx context.Context, maxDepth int) (desktopFrontmostInfo, error) {
	info, snap, ok := desktopAXWalkWindows(0, maxDepth)
	if !ok {
		return desktopFrontmostInfo{}, fmt.Errorf("ui automation walk unavailable (is a user signed in to the desktop, and is the UIAutomation framework present?)")
	}
	setDesktopAXSnapshot(snap, info.App)
	return info, nil
}

func desktopFindPIDWindows(query string) int {
	q := strings.TrimSpace(query)
	if q == "" {
		return 0
	}
	if n, err := strconv.Atoi(q); err == nil && n > 0 {
		return n
	}
	// "Calculator" -> process "Calculator"; strip a .exe suffix.
	q = strings.TrimSuffix(q, ".exe")
	script := strings.ReplaceAll(desktopUIAFindPIDPS, "__QUERY__", base64.StdEncoding.EncodeToString([]byte(q)))
	out, err := runDesktopPowerShell(script, 15*time.Second)
	if err != nil {
		return 0
	}
	var res struct {
		PID   int    `json:"pid"`
		Error string `json:"error"`
	}
	if json.Unmarshal(trimToolOutput(out), &res) != nil {
		return 0
	}
	return res.PID
}

// desktopGrabWindowWindows captures a process's window with PrintWindow.
func desktopGrabWindowWindows(pid int, _ string, r screen.Rect, maxEdge int) (goimage.Image, screen.Rect, error) {
	if pid <= 0 {
		return nil, screen.Rect{}, fmt.Errorf("window capture needs a process (app=<name>)")
	}
	script := strings.ReplaceAll(desktopUIAPrintWindowPS, "__PID__", strconv.Itoa(pid))
	out, err := runDesktopPowerShell(script, 20*time.Second)
	if err != nil {
		return nil, screen.Rect{}, err
	}
	s := strings.TrimSpace(string(out))
	if strings.HasPrefix(s, "{") {
		var res struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal([]byte(s), &res)
		if res.Error != "" {
			return nil, screen.Rect{}, fmt.Errorf("%s", res.Error)
		}
		return nil, screen.Rect{}, fmt.Errorf("window capture: %s", desktopPSTail(out))
	}
	png, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, screen.Rect{}, fmt.Errorf("window capture output: %w", err)
	}
	img, err := stdpng.Decode(bytes.NewReader(png))
	if err != nil {
		return nil, screen.Rect{}, fmt.Errorf("decoding window capture: %w", err)
	}
	// Physical pixels: bring the picture to the requested edge (the caller
	// scales the element list from picture width / logical width).
	if maxEdge > 0 && img.Bounds().Dx() > maxEdge {
		scale := float64(maxEdge) / float64(img.Bounds().Dx())
		w := int(float64(img.Bounds().Dx()) * scale)
		h := int(float64(img.Bounds().Dy()) * scale)
		dst := goimage.NewNRGBA(goimage.Rect(0, 0, w, h))
		xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Src, nil)
		img = dst
	}
	// The picture is the process's largest window - the one the walk reported
	// as AXWindow - so its frame is the one the caller passed.
	return img, r, nil
}
