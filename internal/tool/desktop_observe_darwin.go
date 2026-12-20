//go:build darwin

package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

// desktopFrontmostJXA walks the frontmost app's accessibility tree with a
// time and node budget (Electron/Xcode trees are huge; a partial list beats a
// 10s osascript) and reports the primary display's logical size in the same
// process, so an observation costs one osascript instead of three.
//
// Elements keep document order; "interactive" marks roles worth a @d ref in
// the compact list (buttons, fields, menu items, rows...).
const desktopFrontmostJXA = `
ObjC.import('AppKit');
(function() {
  var t0 = Date.now(), budgetMs = %d, maxNodes = %d, maxDepth = %d, childCap = %d;
  var se = Application('System Events');
  var proc = se.processes.whose({frontmost: true})[0];
  if (!proc) return JSON.stringify({error: "no frontmost process"});
  var interactive = {
    AXButton: 1, AXCheckBox: 1, AXRadioButton: 1, AXTextField: 1, AXTextArea: 1,
    AXSecureTextField: 1, AXPopUpButton: 1, AXComboBox: 1, AXMenuItem: 1,
    AXMenuBarItem: 1, AXLink: 1, AXTab: 1, AXSlider: 1, AXIncrementor: 1,
    AXDisclosureTriangle: 1, AXRow: 1, AXCell: 1, AXMenuButton: 1, AXAction: 1,
    AXSwitch: 1, AXToggle: 1, AXToolbarItem: 1, AXImage: 1
  };
  var leafRoles = {AXTextArea: 1, AXStaticText: 1, AXTextField: 1, AXImage: 1, AXSecureTextField: 1};
  var els = [], nodes = 0, truncated = false;
  function walk(elem, depth, parentPath) {
    if (depth > maxDepth || nodes >= maxNodes || Date.now() - t0 > budgetMs) { truncated = true; return; }
    nodes++;
    try {
      var role = elem.role() || "";
      var name = ""; try { name = elem.name(); } catch(e) {}
      // description/value are only fallbacks for the label (#1321): skip the
      // two extra AX round-trips whenever the title is already there.
      var desc = "", value = "";
      if (!name) { try { desc = elem.description(); } catch(e) {} }
      if (!name && !desc) { try { var v = elem.value(); if (typeof v === "string") value = v; } catch(e) {} }
      var frame = null;
      try {
        var pos = elem.position(), size = elem.size();
        if (pos && size) frame = {x: pos[0], y: pos[1], w: size[0], h: size[1]};
      } catch(e) {}
      var enabled = true; try { enabled = elem.enabled(); } catch(e) {}
      var path = parentPath + "/" + (role || "?");
      var label = (name || desc || value || "");
      // Same inclusion rule as the pre-#observe snapshot_ui: framed elements
      // plus labelled frameless ones (static text often has no frame).
      if (frame || label) {
        els.push({role: role, label: label, x: frame ? frame.x : 0, y: frame ? frame.y : 0,
                  w: frame ? frame.w : 0, h: frame ? frame.h : 0, depth: depth, enabled: enabled,
                  path: path, interactive: !!interactive[role]});
      }
      // Leaf roles (text areas, fields, images) have no useful children, and
      // a container with a huge child list (a terminal grid, a 500-row table)
      // would eat the whole budget: skip both and let the screenshot carry them.
      var kids = null;
      // Closed menus report a 0x0 frame and their items sit off-screen: walking
      // them costs an AX round-trip per item and eats the budget for nothing.
      var closedMenu = (role === "AXMenu" || role === "AXMenuItem") && !(frame && frame.w > 0 && frame.h > 0);
      if (!leafRoles[role] && !closedMenu) kids = elem.uiElements();
      if (kids && kids.length > childCap) { truncated = true; kids = null; }
      if (kids) for (var i = 0; i < kids.length; i++) walk(kids[i], depth + 1, path);
    } catch(e) {}
  }
  var app = "", win = "";
  try { app = proc.name(); } catch(e) {}
  try { win = proc.windows[0].name(); } catch(e) {}
  // An open menu (menu bar item clicked, menu_items open=true, a popup) is a
  // separate AX surface: walk it first so its items get refs even when the
  // main window's tree eats the budget. A menu is open iff its frame is
  // non-zero (closed menus report position 0,screenH and size 0x0).
  try {
    var bars = proc.menuBars();
    for (var b = 0; b < bars.length; b++) {
      var mbi = bars[b].menuBarItems();
      for (var i = 0; i < mbi.length; i++) {
        var menus = mbi[i].menus();
        for (var m = 0; m < menus.length; m++) {
          var ms = menus[m].size();
          if (ms && ms[0] > 0 && ms[1] > 0) walk(menus[m], 0, "/AXMenuBar[" + b + "]/AXMenuBarItem[" + i + "]");
        }
      }
    }
  } catch(e) {}
  walk(proc, 0, "");
  var screen = $.NSScreen.screens.objectAtIndex(0);
  var f = screen.frame;
  return JSON.stringify({app: app, window: win, truncated: truncated, elements: els,
    logical: {w: f.size.width, h: f.size.height}, scale: screen.backingScaleFactor});
})();
`

const (
	// desktopWalkBudgetMs bounds the accessibility walk. It runs in parallel
	// with the screenshot (~1.3s on a 4K display); slow apps (Mail, Electron)
	// need ~2s before their tree yields anything, so the observation stays
	// under ~3s worst case and typically ~1.5s.
	desktopWalkBudgetMs = 2500
	desktopWalkMaxNodes = 700
	desktopWalkChildCap = 80
)

type darwinFrontmostRaw struct {
	Error     string             `json:"error"`
	App       string             `json:"app"`
	Window    string             `json:"window"`
	Truncated bool               `json:"truncated"`
	Elements  []desktopElement   `json:"elements"`
	Logical   *darwinLogicalSize `json:"logical"`
}

type darwinLogicalSize struct {
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	Scale float64 `json:"scale"`
}

func desktopFrontmostElements(ctx context.Context, maxDepth int) (desktopFrontmostInfo, error) {
	if maxDepth <= 0 {
		maxDepth = 8
	}
	// Native AXUIElement walk (~17 ms) replaces the osascript walker whenever
	// the cgo bridge is available and Accessibility granted; it also keeps the
	// element handles for background actions, which the JXA list cannot offer.
	if info, ok := desktopFrontmostElementsNative(maxDepth); ok {
		return info, nil
	}
	setDesktopAXSnapshot(nil, "")
	script := fmt.Sprintf(desktopFrontmostJXA, desktopWalkBudgetMs, desktopWalkMaxNodes, maxDepth, desktopWalkChildCap)
	// The script's own budget bounds a working walk; a stalled System Events
	// (headless or busy session) must not eat minutes of the turn.
	jxaCtx, cancel := context.WithTimeout(ctx, time.Duration(desktopWalkBudgetMs)*time.Millisecond+10*time.Second)
	defer cancel()
	res, err := runJXA(jxaCtx, script)
	if err != nil {
		return desktopFrontmostInfo{}, err
	}
	var raw darwinFrontmostRaw
	if err := json.Unmarshal([]byte(res.Content), &raw); err != nil {
		return desktopFrontmostInfo{}, fmt.Errorf("parsing frontmost elements: %w", err)
	}
	if raw.Error != "" {
		return desktopFrontmostInfo{}, fmt.Errorf("%s", raw.Error)
	}
	if raw.Logical != nil && raw.Logical.W > 0 {
		cacheDesktopPrimarySize(int(raw.Logical.W), int(raw.Logical.H), raw.Logical.Scale)
	}
	return desktopFrontmostInfo{App: raw.App, Window: raw.Window, Elements: raw.Elements, Truncated: raw.Truncated}, nil
}

// desktopPrimaryLogicalSize returns the cached primary display size in
// logical points, probing NSScreen once (the frontmost walk refreshes it).
var (
	desktopSizeMu    sync.Mutex
	desktopSizeW     int
	desktopSizeH     int
	desktopSizeScale float64
)

func cacheDesktopPrimarySize(w, h int, scale float64) {
	desktopSizeMu.Lock()
	defer desktopSizeMu.Unlock()
	desktopSizeW, desktopSizeH, desktopSizeScale = w, h, scale
}

func desktopPrimaryLogicalSize(ctx context.Context) (int, int, float64, error) {
	desktopSizeMu.Lock()
	w, h, scale := desktopSizeW, desktopSizeH, desktopSizeScale
	desktopSizeMu.Unlock()
	if w > 0 {
		return w, h, scale, nil
	}
	res, err := runJXA(ctx, `
ObjC.import('AppKit');
(function() {
  var s = $.NSScreen.screens.objectAtIndex(0);
  var f = s.frame;
  return JSON.stringify({w: f.size.width, h: f.size.height, scale: s.backingScaleFactor});
})();`)
	if err != nil {
		return 0, 0, 0, err
	}
	var ls darwinLogicalSize
	if err := json.Unmarshal([]byte(res.Content), &ls); err != nil || ls.W <= 0 {
		return 0, 0, 0, fmt.Errorf("parsing display size %q", res.Content)
	}
	cacheDesktopPrimarySize(int(ls.W), int(ls.H), ls.Scale)
	return int(ls.W), int(ls.H), ls.Scale, nil
}

// desktopObserveDisplayIndex: screencapture -R with the primary display's
// logical rect, so the image covers exactly the coordinate space of clicks.
func desktopObserveDisplayIndex() int { return 1 }

// desktopSelectAllCombo is the platform's select-all shortcut (type clear_first).
func desktopSelectAllCombo() string { return "cmd+a" }
