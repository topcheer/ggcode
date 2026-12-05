//go:build darwin

package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/topcheer/ggcode/internal/image"
)

// Capture-target probe: screens (top-left origin, logical points), the mouse
// position and the frontmost window frame in one osascript. The observation
// then captures the display under the cursor (where the action just
// happened), the frontmost window, or the primary display.

const desktopCaptureTargetJXA = `
ObjC.import('AppKit');
(function() {
  var screens = $.NSScreen.screens;
  var main = screens.objectAtIndex(0).frame;
  var m = $.NSEvent.mouseLocation;
  var out = [];
  for (var i = 0; i < screens.count; i++) {
    var s = screens.objectAtIndex(i); var f = s.frame;
    out.push({i: i, x: f.origin.x, y: main.size.height - f.origin.y - f.size.height,
              w: f.size.width, h: f.size.height, scale: s.backingScaleFactor});
  }
  var front = null;
  try {
    var proc = Application('System Events').processes.whose({frontmost: true})[0];
    var w = proc.windows[0]; var pos = w.position(); var size = w.size();
    var title = ''; try { title = w.name(); } catch (e) {}
    front = {x: pos[0], y: pos[1], w: size[0], h: size[1], title: title};
  } catch (e) {}
  return JSON.stringify({mouse: {x: m.x, y: main.size.height - m.y}, screens: out, front: front});
})();
`

type desktopScreenProbe struct {
	X, Y, W, H float64
	Scale      float64
}

type desktopFrontProbe struct {
	X, Y, W, H float64
	Title      string
}

type desktopCaptureProbe struct {
	Mouse   struct{ X, Y float64 }
	Screens []desktopScreenProbe
	Front   *desktopFrontProbe
}

// screenContaining returns the screen holding (x, y), or the primary one.
func (probe desktopCaptureProbe) screenContaining(x, y float64) desktopScreenProbe {
	for _, s := range probe.Screens {
		if x >= s.X && x < s.X+s.W && y >= s.Y && y < s.Y+s.H {
			return s
		}
	}
	return probe.Screens[0]
}

func desktopCaptureTarget(ctx context.Context, mode string) (desktopCaptureRect, error) {
	res, err := runJXA(ctx, desktopCaptureTargetJXA)
	if err != nil {
		return desktopCaptureRect{}, err
	}
	var probe desktopCaptureProbe
	if err := json.Unmarshal([]byte(res.Content), &probe); err != nil {
		return desktopCaptureRect{}, fmt.Errorf("decode capture probe: %w", err)
	}
	if len(probe.Screens) == 0 {
		return desktopCaptureRect{}, fmt.Errorf("no screens")
	}
	if mode == "window" {
		return probe.windowTarget()
	}
	// "auto": the display under the cursor; "display": the primary one.
	s := probe.Screens[0]
	if mode != "display" {
		s = probe.screenContaining(probe.Mouse.X, probe.Mouse.Y)
	}
	label := "primary display"
	if s != probe.Screens[0] {
		label = "display under cursor"
	}
	return displayCaptureRect(s.X, s.Y, s.W, s.H, s.Scale, label), nil
}

// windowTarget clamps the frontmost window to the display holding its centre.
func (probe desktopCaptureProbe) windowTarget() (desktopCaptureRect, error) {
	f := probe.Front
	if f == nil || f.W <= 0 || f.H <= 0 {
		return desktopCaptureRect{}, fmt.Errorf("frontmost app has no window")
	}
	s := probe.screenContaining(f.X+f.W/2, f.Y+f.H/2)
	x0, y0 := maxF(f.X, s.X), maxF(f.Y, s.Y)
	x1, y1 := minF(f.X+f.W, s.X+s.W), minF(f.Y+f.H, s.Y+s.H)
	if x1 <= x0 || y1 <= y0 {
		return desktopCaptureRect{}, fmt.Errorf("frontmost window is off-screen")
	}
	label := "frontmost window"
	if f.Title != "" {
		label += " " + fmt.Sprintf("%q", f.Title)
	}
	r := displayCaptureRect(x0, y0, x1-x0, y1-y0, s.Scale, label)
	r.Kind = "window"
	return r, nil
}

// displayCaptureRect builds a capture rect from logical points. macOS
// screencapture -R takes logical points and yields scale x pixels;
// MaxWidth = logical width restores the 1:1 mapping.
func displayCaptureRect(x, y, w, h, scale float64, label string) desktopCaptureRect {
	r := desktopCaptureRect{
		X: int(x), Y: int(y), W: int(w), H: int(h), Scale: scale, Kind: "display", Label: label,
		Region: image.ScreenshotRegion{X: int(x), Y: int(y), Width: int(w), Height: int(h)},
	}
	r.MaxWidth = r.W
	return r
}

func maxF(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func minF(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

// desktopMenuItemsJXA lists a menu bar menu of the frontmost (or named) app
// and, with open=true, opens it so the observation gives its items @d refs.
const desktopMenuItemsJXA = `
(function() {
  var name = %s, appName = %s, open = %t;
  var se = Application('System Events');
  var procs = appName ? se.processes.whose({name: appName}) : se.processes.whose({frontmost: true});
  var proc = procs[0];
  if (!proc) return JSON.stringify({error: "no such process"});
  var bars = proc.menuBars();
  if (!bars || bars.length < 1) return JSON.stringify({error: "app has no menu bar"});
  var barItems = bars[0].menuBarItems();
  var names = [];
  for (var i = 0; i < barItems.length && i < 40; i++) { try { names.push(barItems[i].name() || ''); } catch (e) { names.push(''); } }
  var target = null;
  for (var j = 0; j < barItems.length; j++) { try { if (barItems[j].name() === name) { target = barItems[j]; break; } } catch (e) {} }
  if (!target) return JSON.stringify({error: "no menu bar item named " + name, menus: names});
  var menus = target.menus();
  var out = [];
  if (menus && menus.length > 0) {
    var mis = menus[0].menuItems();
    for (var k = 0; k < mis.length && k < 150; k++) {
      try {
        var it = mis[k];
        var itemName = ''; try { itemName = it.name() || ''; } catch (e) {}
        var enabled = true; try { enabled = it.enabled(); } catch (e) {}
        var shortcut = '';
        try {
          var ch = it.attributes.byName('AXMenuItemCmdChar').value();
          if (ch) {
            var mv = Number(it.attributes.byName('AXMenuItemCmdModifiers').value());
            var mods = 'cmd';
            if (mv & 1) mods += '+shift';
            if (mv & 2) mods += '+option';
            if (mv & 4) mods += '+ctrl';
            shortcut = mods + '+' + ch;
          }
        } catch (e) {}
        var submenu = false; try { submenu = it.menus().length > 0; } catch (e) {}
        out.push({name: itemName, enabled: enabled, shortcut: shortcut, submenu: submenu, separator: !itemName && !shortcut});
      } catch (e) {}
    }
  }
  if (open) { try { target.click(); } catch (e) { return JSON.stringify({error: "could not open menu: " + e, menus: names, items: out}); } }
  return JSON.stringify({menus: names, items: out});
})();
`

func menuItems(ctx context.Context, p desktopParams) (Result, error) {
	name := strings.TrimSpace(p.Text)
	if name == "" {
		return Result{}, fmt.Errorf("menu_items requires text = menu bar item name, e.g. \"File\"")
	}
	script := fmt.Sprintf(desktopMenuItemsJXA, jsStringLiteral(name), jsStringLiteral(strings.TrimSpace(p.App)), p.Open)
	res, err := runJXA(ctx, script)
	if err != nil {
		return Result{}, err
	}
	var out struct {
		Error string            `json:"error"`
		Menus []string          `json:"menus"`
		Items []desktopMenuItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(res.Content), &out); err != nil {
		return Result{}, fmt.Errorf("decode menu_items: %w", err)
	}
	return renderMenuItems(name, p, out.Menus, out.Items, out.Error), nil
}
