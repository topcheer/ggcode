# Driving simulators with `mobile_device`

`mobile_device` controls iOS simulators and Android emulators/devices: list devices, boot, install and launch apps, read the accessibility tree (`snapshot`), tap/type/swipe/press, read logs, take screenshots. It is registered when `adb` or Xcode's `xcrun` is available.

## iOS: idb first, AppleScript as fallback

On macOS iOS control goes through [idb](https://github.com/facebook/idb): logical-point taps, text input and the accessibility tree work without a visible Simulator window. The AppleScript path (`System Events` clicks on the simulator window) is used only when idb is unavailable; it needs Accessibility permission, a visible window and screen coordinates that match simulator points only when the window sits at the screen origin.

When `idb` is missing, the first tool run on macOS starts a detached background installer (never blocking the call): `brew install idb-companion` (trusting only the idb maintainers' tap `meta/fb` / `facebook/fb`, which Homebrew 7+ requires), then `fb-idb` into a ggcode-owned virtualenv at `~/.ggcode/idb` (no `pipx`, PEP 668 or `PATH` changes). The triggering action falls back to AppleScript and reports that the installation is running; the next call picks idb up. Log: `~/.ggcode/logs/idb-install.log`. `GGCODE_MOBILE_NO_INSTALL=1` disables the auto-install.

### Coordinates

- `snapshot` returns the accessibility tree with `@eN` refs and `rect` values in **logical points**; prefer `ref=` (the tool taps the element centre).
- Without `ref`, `x`/`y` are **screenshot pixels** of the full-resolution screenshot the tool takes; the tool divides by the device scale on iOS.

### Text input (`type`)

`idb ui text` sends HID keystrokes through the simulator keyboard's input method, which recomposes punctuation and long ASCII runs under a Chinese/Japanese IME. The tool therefore pastes: the text goes to the simulator pasteboard (`pbcopy` / `simctl pbcopy`) and is read back until the device sees it; the tool waits for a text field with keyboard focus (`IsEditing`); on an **empty** field it long-presses and taps the edit menu's **Paste** item (a real user gesture, so no cross-app paste confirmation); otherwise it sends Cmd+V and taps the **Paste** callout if one appears, else falls back to the edit menu - never pasting over a selected word. The result names the path (`Paste menu item`, `Paste callout confirmed`, `no Paste callout appeared`, `keystrokes via idb ui text`). Typing into a field without focus is refused (`no text field has keyboard focus - tap the field first`).

### Caveats

- `@eN` refs index the tree of the **last** `snapshot`; on a screen that keeps updating the ref can drift to a neighbouring element - take a fresh `snapshot` right before tapping.
- `logs` returns the device system log on iOS; for the app's own `debugPrint` output use `xcrun simctl spawn <udid> log show --predicate 'process == "Runner"'`.
- Swipes follow the standard touch direction (finger up scrolls towards newer content); a live chat list may still jump when new events re-pin it to the bottom.
- On a shared Mac other agents may `shutdown` / `delete` simulators; idb then fails with `dtuhidd ... invalidated`. Use a dedicated device for automation.

## Android

Android uses `adb` (`uiautomator` dump for the tree, `input` for taps and swipes, `adb shell input text` for ASCII). Element refs work as on iOS.

## Example

```
mobile_device action=snapshot platform=ios device=<UDID>
mobile_device action=tap ref=@e5 platform=ios device=<UDID>
mobile_device action=type ref=@e7 text="wss://..." platform=ios device=<UDID>
mobile_device action=screenshot platform=ios device=<UDID>
```
