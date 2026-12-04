# Driving the desktop with `desktop_control`

The `desktop_control` tool lets the agent control native desktop applications
outside the browser (Finder, System Settings, Xcode, terminal windows): click,
type, scroll, manage windows, launch apps, read the accessibility tree and pick
menu items. macOS has every action; Linux covers X11 and Wayland with
different backends; Windows has mouse/keyboard/app/window management while
UI-tree and menu actions are still pending UI Automation.

## Every step returns a picture of what happened

Actions that change the screen - clicks, drags, scrolling, typing, key
combos, window/app actions, `menu_select`, `find_and_click`, `wait_and_click` -
do not stop at `OK`. After `settle_ms` (default 400 ms) the result carries:

- a screenshot of the primary display scaled to its **logical** size, so one
  image pixel is exactly one click coordinate - no Retina 2x conversion;
- the frontmost app and window title;
- a compact list of that app's interactive elements with centre coordinates
  and `@d` refs:

```
OK

Observed 400ms after click
Primary display: 1920x1080 logical points (scale 2.0)
Screenshot 1920x1080: 1 image pixel = 1 logical point, so a pixel (px,py) in the image IS the click coordinate (x,y).
Frontmost: TextEdit "Untitled"
Elements (center coordinates; refs valid until the next snapshot_ui/observation):
  @d1 button      "Close" center (28,52) 14x14
  @d2 textarea    "text entry area" center (960,519) 1920x979
```

One tool call per step instead of action + `screenshot` + `snapshot_ui`.

`observe` tunes it:

| `observe`     | Returns                                                             |
| ------------- | ------------------------------------------------------------------- |
| `auto`        | screenshot + interactive elements (default)                         |
| `screenshot`  | image only - skips the accessibility walk, fastest                  |
| `full`        | screenshot + the whole tree up to `max_depth`                       |
| `none`        | legacy behaviour: the action's text only                            |

`settle_ms` (0-5000) is how long to wait for the UI to react before observing;
raise it when launching slow apps. Read-only actions (`list_windows`,
`list_apps`, `active_app`, `display_info`, `mouse_position`, `snapshot_ui`,
`find_element`) never observe.

## Click by reference instead of coordinates

`snapshot_ui`, `find_element` and every observation number the elements they
report with `@d1`, `@d2`, ... and give their centre. Mouse and typing actions
accept `ref` and target that centre:

```
desktop_control action=snapshot_ui
desktop_control action=click ref=@d3
desktop_control action=type ref=@d7 text="hello" clear_first=true
desktop_control action=scroll ref=@d2 direction=down amount=5
```

`clear_first=true` selects the field's content (Cmd/Ctrl+A) before typing, so
the text replaces what was there. Refs stay valid until the next
`snapshot_ui` or observation renumbers them; an unknown ref is a soft error
that asks for a fresh snapshot, never a click in the wrong place.

`find_element` / `find_and_click` / `wait_and_click` take `index` (1-based) to
pick the nth match when several elements carry the same label; `index=0` (the
default) picks the smallest-area match, so a button inside a large panel wins.

## Coordinates

Mouse coordinates are logical points from the top-left of the primary display.
On Retina displays the standalone `screenshot` tool returns physical (2x)
pixels - use `display_info` for the scale factor - while the observation
image is already logical, which is the easiest surface to reason over.

## Platform notes

- macOS needs Accessibility permission for the app that runs ggcode (System
  Settings > Privacy & Security). Input goes through CGEvent, the element
  tree through System Events (JXA).
- The element walk has a time and node budget; large containers (terminal
  grids, long tables) are skipped and the result says
  `[element walk truncated by time/node budget]`. Use the screenshot for
  them, or `observe: "full"` for a deeper tree.
- On Linux the element list comes from AT-SPI (`python3-gi`); on Windows
  observations carry the screenshot only.
