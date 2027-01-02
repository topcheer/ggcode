//go:build darwin

package tool

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type iosBackend struct {
	xcrunPath string

	mu         sync.Mutex
	cachedUDID string

	// idb-first control (see mobile_ios_idb_darwin.go). snapshots holds the
	// last accessibility tree per UDID for @eN refs; idbConnected caches the
	// companion connection per UDID. The locator is shared process-wide so the
	// (slow, one-shot) auto-install attempt happens at most once.
	snapshots    map[string]*uiElement
	idbConnected map[string]bool
	idbLocator   *idbLocator
	run          simCmdRunner                                         // idb command runner override (tests)
	paste        func(ctx context.Context, device, text string) error // pasteboard writer override (tests)
}

func newIOSBackend() *iosBackend {
	path, err := exec.LookPath("xcrun")
	if err != nil {
		return nil
	}
	return &iosBackend{
		xcrunPath:    path,
		snapshots:    map[string]*uiElement{},
		idbConnected: map[string]bool{},
		idbLocator:   sharedIDBLocator,
	}
}

// idbPath resolves the idb client (installing it on first use when missing).
// Empty string means "use the AppleScript fallback".
func (b *iosBackend) idbPath(ctx context.Context) string {
	if b.idbLocator == nil {
		b.idbLocator = sharedIDBLocator
	}
	p, _ := b.idbLocator.resolve(ctx)
	return p
}

// resolveRef maps an @eN reference from the last snapshot to a logical point.
func (b *iosBackend) resolveRef(device, ref string) (int, int, error) {
	if !strings.HasPrefix(ref, "@e") {
		return 0, 0, fmt.Errorf("invalid element reference %q (expected @eN)", ref)
	}
	b.mu.Lock()
	root := b.snapshots[device]
	b.mu.Unlock()
	if root == nil {
		return 0, 0, fmt.Errorf("element reference %q requires a prior snapshot - call snapshot first", ref)
	}
	el := findElementByID(root, ref)
	if el == nil || el.Rect == nil {
		return 0, 0, fmt.Errorf("element %q not found in the last snapshot - the UI may have changed; take a new snapshot", ref)
	}
	cx, cy := el.Rect.center()
	return cx, cy, nil
}

func (b *iosBackend) defaultDevice() string {
	b.mu.Lock()
	if b.cachedUDID != "" {
		defer b.mu.Unlock()
		return b.cachedUDID
	}
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, _, err := runCommand(ctx, 10*time.Second, b.xcrunPath, "simctl", "list", "devices", "available", "--json")
	if err != nil {
		return ""
	}
	var list struct {
		Devices map[string][]struct {
			UDID  string `json:"udid"`
			State string `json:"state"`
			Name  string `json:"name"`
		} `json:"devices"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return ""
	}

	for _, devs := range list.Devices {
		for _, d := range devs {
			if d.State == "Booted" {
				b.mu.Lock()
				b.cachedUDID = d.UDID
				b.mu.Unlock()
				return d.UDID
			}
		}
	}
	return ""
}

func (b *iosBackend) devices(ctx context.Context) (Result, error) {
	out, stderr, err := runCommand(ctx, 10*time.Second, b.xcrunPath, "simctl", "list", "devices", "available", "--json")
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("simctl list failed: %v\n%s", err, stderr)}, nil
	}

	var list struct {
		Devices map[string][]struct {
			UDID  string `json:"udid"`
			State string `json:"state"`
			Name  string `json:"name"`
		} `json:"devices"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to parse devices: %v", err)}, nil
	}

	var sb strings.Builder
	sb.WriteString("Available iOS Simulators:\n")
	bootedCount := 0
	totalCount := 0

	runtimes := make([]string, 0, len(list.Devices))
	for rt := range list.Devices {
		runtimes = append(runtimes, rt)
	}
	sort.Strings(runtimes)

	for _, runtime := range runtimes {
		devs := list.Devices[runtime]

		var realDevs []struct {
			UDID  string `json:"udid"`
			State string `json:"state"`
			Name  string `json:"name"`
		}
		for _, d := range devs {
			if d.Name != "" {
				realDevs = append(realDevs, d)
			}
		}
		if len(realDevs) == 0 {
			continue
		}
		shortRT := runtime
		if idx := strings.LastIndex(runtime, "."); idx >= 0 {
			shortRT = runtime[idx+1:]
		}
		sb.WriteString(fmt.Sprintf("\n  %s:\n", shortRT))
		for _, d := range realDevs {
			totalCount++
			state := d.State
			if state == "Booted" {
				bootedCount++
				state = "Booted"
			}
			sb.WriteString(fmt.Sprintf("    %s [%s] %s\n", d.Name, state, d.UDID))
		}
	}
	sb.WriteString(fmt.Sprintf("\n%d device(s), %d booted.\n", totalCount, bootedCount))
	if totalCount == 0 {
		sb.WriteString("No simulators installed. Run: xcrun simctl create ...")
	}
	return Result{Content: sb.String()}, nil
}

func (b *iosBackend) boot(ctx context.Context, device string) (Result, error) {
	_, stderr, err := runCommand(ctx, 60*time.Second, b.xcrunPath, "simctl", "boot", device)
	if err != nil {

		if strings.Contains(stderr, "already booted") || strings.Contains(stderr, "Unable to boot device in current state") {
			return Result{Content: fmt.Sprintf("Device %s is already booted.", device)}, nil
		}
		return Result{IsError: true, Content: fmt.Sprintf("boot failed: %v\n%s", err, stderr)}, nil
	}

	// Bring the simulator frontend to the foreground: DeviceHub on newer
	// macOS, Simulator on older. Probe-based; failure stays silent because
	// the boot itself already succeeded.
	frontend := simFrontendApp(ctx, runCommand)
	_ = startDetached(exec.Command("open", "-a", frontend))
	return Result{Content: fmt.Sprintf("Booted simulator %s.", device)}, nil
}

func (b *iosBackend) install(ctx context.Context, device, appPath string) (Result, error) {
	_, stderr, err := runCommand(ctx, 60*time.Second, b.xcrunPath, "simctl", "install", device, appPath)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("install failed: %v\n%s", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Installed %s on %s.", appPath, device)}, nil
}

func (b *iosBackend) uninstall(ctx context.Context, device, pkg string) (Result, error) {
	_, stderr, err := runCommand(ctx, 30*time.Second, b.xcrunPath, "simctl", "uninstall", device, pkg)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("uninstall failed: %v\n%s", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Uninstalled %s from %s.", pkg, device)}, nil
}

func (b *iosBackend) launch(ctx context.Context, device, pkg string) (Result, error) {
	out, stderr, err := runCommand(ctx, 15*time.Second, b.xcrunPath, "simctl", "launch", device, pkg)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("launch failed: %v\n%s", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Launched %s.\n%s", pkg, out)}, nil
}

func (b *iosBackend) close(ctx context.Context, device, pkg string) (Result, error) {
	_, stderr, err := runCommand(ctx, 10*time.Second, b.xcrunPath, "simctl", "terminate", device, pkg)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("terminate failed: %v\n%s", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Terminated %s.", pkg)}, nil
}

func (b *iosBackend) snapshot(ctx context.Context, device string) (Result, error) {
	devInfo := fmt.Sprintf("Platform: iOS\nDevice: %s\n", device)

	out, _, err := runCommand(ctx, 10*time.Second, b.xcrunPath, "simctl", "spawn", device, "launchctl", "list")
	if err == nil && out != "" {
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, "Application") || strings.Contains(line, "UIKitApplication") {
				devInfo += "Running apps detected.\n"
				break
			}
		}
	}

	// idb path: real accessibility tree with @eN refs usable by tap/type/swipe.
	if idb := b.idbPath(ctx); idb != "" {
		raw, stderr, err := b.idb(ctx, idb, device, 20*time.Second, "ui", "describe-all", "--json")
		if err == nil {
			root, perr := parseIDBDescribeAll(raw, device)
			if perr == nil {
				b.mu.Lock()
				b.snapshots[device] = root
				b.mu.Unlock()
				devInfo += fmt.Sprintf("Driver: idb (%d elements)\n", len(root.Children))
				return Result{Content: formatSnapshot(root, devInfo)}, nil
			}
			devInfo += fmt.Sprintf("\nidb describe-all returned unusable data (%v); falling back.\n", perr)
		} else {
			devInfo += fmt.Sprintf("\nidb describe-all failed (%v %s); falling back.\n", err, strings.TrimSpace(stderr))
		}
	} else if b.idbLocator != nil {
		if _, reason := b.idbLocator.resolve(ctx); reason != "" {
			devInfo += fmt.Sprintf("\nidb unavailable: %s\n", reason)
		}
	}

	devInfo += "\nNote: without idb the iOS UI tree is not available.\n" +
		"Use action=\"screenshot\" to visually inspect the UI, or install idb (brew install idb-companion) and retry snapshot for element refs."

	return Result{Content: devInfo}, nil
}

func (b *iosBackend) screenshot(ctx context.Context, device, format string, quality int, headless bool) (Result, error) {
	tmpFile := filepath.Join(os.TempDir(), fmt.Sprintf("ggcode_ios_screenshot_%d.png", time.Now().UnixNano()))
	defer os.Remove(tmpFile)

	_, stderr, err := runCommand(ctx, 15*time.Second, b.xcrunPath, "simctl", "io", device, "screenshot", tmpFile)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("screenshot failed: %v\n%s", err, stderr)}, nil
	}

	data, err := os.ReadFile(tmpFile)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("failed to read screenshot: %v", err)}, nil
	}
	if len(data) == 0 {
		return Result{IsError: true, Content: "screenshot captured 0 bytes"}, nil
	}

	if headless {
		return Result{Content: fmt.Sprintf("Screenshot captured (%d bytes, PNG).", len(data))}, nil
	}

	return imageResult(data, format, quality,
		fmt.Sprintf("Screenshot captured (%d bytes, %s). The image is included for visual analysis.", len(data), strings.ToUpper(format))), nil
}

func (b *iosBackend) tap(ctx context.Context, device, ref string, x, y int) (Result, error) {

	if ref != "" {
		cx, cy, rerr := b.resolveRef(device, ref)
		if rerr != nil {
			return Result{IsError: true, Content: rerr.Error()}, nil
		}
		x, y = cx, cy
	} else {
		sx, sy := b.scaleForDevice(device)
		if sx > 1 || sy > 1 {
			x, y = x/sx, y/sy
		}
	}
	return b.tapLogical(ctx, device, x, y)
}

// tapLogical taps a simulator point (logical coordinates) through idb, or via
// the AppleScript fallback when idb is unavailable.
func (b *iosBackend) tapLogical(ctx context.Context, device string, x, y int) (Result, error) {
	if idb := b.idbPath(ctx); idb != "" {
		if _, stderr, err := b.idb(ctx, idb, device, 15*time.Second, "ui", "tap", fmt.Sprint(x), fmt.Sprint(y)); err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("idb tap failed: %v %s", err, strings.TrimSpace(stderr))}, nil
		}
		return Result{Content: fmt.Sprintf("Tapped at (%d, %d) via idb.", x, y)}, nil
	}
	script := tapAppleScript(simFrontendApp(ctx, runCommand), x, y)
	_, stderr, err := runCommand(ctx, 10*time.Second, "osascript", "-e", script)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("tap failed: %v\n%s\nNote: Grant Accessibility permission to Terminal/ggcode in System Preferences > Security & Privacy > Privacy > Accessibility", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Tapped at (%d, %d).", x, y)}, nil
}

var iosLogicalWidths = []int{320, 375, 390, 393, 402, 414, 428, 430, 440, 744, 768, 1024}

func probeLogicalScale(pxW int) (int, int) {
	for _, logical := range iosLogicalWidths {
		if pxW%logical == 0 {
			s := pxW / logical
			if s >= 1 && s <= 3 {
				return s, s
			}
		}
	}
	return 1, 1
}

func (b *iosBackend) scaleForDevice(device string) (int, int) {

	tmp, err := os.CreateTemp("", "ggcode-scale-*.png")
	if err != nil {
		return 1, 1
	}
	path := tmp.Name()
	tmp.Close()
	defer os.Remove(path)
	if _, _, err := runCommand(context.Background(), 10*time.Second, "xcrun", "simctl", "io", device, "screenshot", path); err != nil {
		return 1, 1
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 24 {
		return 1, 1
	}
	pxW := int(binary.BigEndian.Uint32(data[16:20]))
	pxH := int(binary.BigEndian.Uint32(data[20:24]))
	if pxW <= 0 || pxH <= 0 {
		return 1, 1
	}

	out, _, _ := runCommand(context.Background(), 10*time.Second, "xcrun", "simctl", "list", "devices", "--json")
	var list struct {
		Devices map[string][]struct {
			UDID string `json:"udid"`
		} `json:"devices"`
	}
	if json.Unmarshal([]byte(out), &list) == nil {
		for _, devs := range list.Devices {
			for _, d := range devs {
				if d.UDID == device {
					return probeLogicalScale(pxW)
				}
			}
		}
	}
	return 1, 1
}

func (b *iosBackend) typeText(ctx context.Context, device, ref, text string, x, y int) (Result, error) {
	fromRef := false
	if ref != "" {
		cx, cy, rerr := b.resolveRef(device, ref)
		if rerr != nil {
			return Result{IsError: true, Content: rerr.Error()}, nil
		}
		x, y = cx, cy
		fromRef = true
	}
	if x != 0 || y != 0 {
		var tapRes Result
		var err error
		if fromRef {
			tapRes, err = b.tapLogical(ctx, device, x, y)
		} else {
			tapRes, err = b.tap(ctx, device, "", x, y)
		}
		if err != nil || tapRes.IsError {

			reason := error(err)
			if reason == nil {
				reason = fmt.Errorf("%s", tapRes.Content)
			}
			return Result{IsError: true, Content: fmt.Sprintf("pre-tap at (%d,%d) failed: %v - aborting type to avoid sending text to the wrong control", x, y, reason)}, nil
		}
		time.Sleep(300 * time.Millisecond)
	}

	if idb := b.idbPath(ctx); idb != "" {
		how, err := b.idbTypeText(ctx, idb, device, text)
		if err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("idb text failed: %v", err)}, nil
		}
		return Result{Content: fmt.Sprintf("Typed: %q via idb (%s)", text, how)}, nil
	}
	escapedText := escapeAppleScriptString(text)
	script := typeAppleScript(simFrontendApp(ctx, runCommand), escapedText)
	_, stderr, err := runCommand(ctx, 10*time.Second, "osascript", "-e", script)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("type failed: %v\n%s", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Typed: %q", text)}, nil
}

func (b *iosBackend) swipe(ctx context.Context, device, ref string, x, y int, endX, endY *int) (Result, error) {

	if endX == nil || endY == nil {
		return Result{IsError: true, Content: "swipe requires end_x and end_y (the swipe destination); provide both explicitly"}, nil
	}
	ex, ey := *endX, *endY
	if ref != "" {
		cx, cy, rerr := b.resolveRef(device, ref)
		if rerr != nil {
			return Result{IsError: true, Content: rerr.Error()}, nil
		}
		x, y = cx, cy
	} else if x == 0 && y == 0 && ex == 0 && ey == 0 {
		return Result{IsError: true, Content: "swipe requires explicit start/end coordinates (got all zeros)"}, nil
	}

	sx, sy := b.scaleForDevice(device)
	if sx > 1 || sy > 1 {
		x, y, ex, ey = x/sx, y/sy, ex/sx, ey/sy
	}
	if idb := b.idbPath(ctx); idb != "" {
		if _, stderr, err := b.idb(ctx, idb, device, 20*time.Second, "ui", "swipe", fmt.Sprint(x), fmt.Sprint(y), fmt.Sprint(ex), fmt.Sprint(ey), "--duration", "0.3"); err != nil {
			return Result{IsError: true, Content: fmt.Sprintf("idb swipe failed: %v %s", err, strings.TrimSpace(stderr))}, nil
		}
		return Result{Content: fmt.Sprintf("Swiped from (%d,%d) to (%d,%d) via idb.", x, y, ex, ey)}, nil
	}
	script := swipeAppleScript(simFrontendApp(ctx, runCommand), x, y, ex, ey)
	_, stderr, err := runCommand(ctx, 15*time.Second, "osascript", "-e", script)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("swipe failed: %v\n%s", err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Swiped from (%d,%d) to (%d,%d).", x, y, ex, ey)}, nil
}

func (b *iosBackend) press(ctx context.Context, device, key string) (Result, error) {
	if strings.EqualFold(key, "back") {
		return Result{IsError: true, Content: "iOS does not have a hardware back button. Use swipe from left edge (or the app's own back control)."}, nil
	}
	if idb := b.idbPath(ctx); idb != "" {
		var args []string
		switch strings.ToLower(key) {
		case "home":
			args = []string{"ui", "button", "HOME"}
		case "lock", "sleep":
			args = []string{"ui", "button", "LOCK"}
		case "siri":
			args = []string{"ui", "button", "SIRI"}
		case "side_button", "sidebutton":
			args = []string{"ui", "button", "SIDE_BUTTON"}
		default:
			if code, ok := idbKeyFor(key); ok {
				args = []string{"ui", "key", fmt.Sprint(code)}
			} else if len(key) == 1 {
				// A single character is typed, not pressed.
				args = []string{"ui", "text", key}
			}
		}
		if args != nil {
			if _, stderr, err := b.idb(ctx, idb, device, 15*time.Second, args...); err != nil {
				return Result{IsError: true, Content: fmt.Sprintf("idb press %s failed: %v %s", key, err, strings.TrimSpace(stderr))}, nil
			}
			return Result{Content: fmt.Sprintf("Pressed %s via idb.", key)}, nil
		}
	}
	script, ok := pressAppleScript(simFrontendApp(ctx, runCommand), key)
	if !ok {
		return Result{IsError: true, Content: "iOS does not have a hardware back button. Use swipe from left edge."}, nil
	}
	_, stderr, err := runCommand(ctx, 10*time.Second, "osascript", "-e", script)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("press %s failed: %v\n%s", key, err, stderr)}, nil
	}
	return Result{Content: fmt.Sprintf("Pressed %s.", key)}, nil
}

func (b *iosBackend) logs(ctx context.Context, device, pkg string, lines int) (Result, error) {

	args := []string{"simctl", "spawn", device, "log", "show", "--last", fmt.Sprintf("%dm", 5), "--style", "compact"}
	if pkg != "" {
		args = append(args, "--predicate", fmt.Sprintf("subsystem CONTAINS %q OR processImagePath CONTAINS %q", pkg, pkg))
	}
	out, stderr, err := runCommand(ctx, 30*time.Second, b.xcrunPath, args...)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("log show failed: %v\n%s", err, stderr)}, nil
	}
	allLines := strings.Split(strings.TrimSpace(out), "\n")
	if len(allLines) > lines {
		allLines = allLines[len(allLines)-lines:]
	}
	return Result{Content: strings.Join(allLines, "\n")}, nil
}

func escapeAppleScriptString(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	return strings.ReplaceAll(s, "\"", "\\\"")
}

// simCmdRunner mirrors the signature of runCommand so tests can inject a
// fake System Events process table and open result.
type simCmdRunner func(ctx context.Context, timeout time.Duration, name string, args ...string) (string, string, error)

// simFrontendApp returns the name of the application acting as the iOS
// simulator frontend. Recent macOS releases removed Simulator.app in favor
// of DeviceHub.app (/Applications/Xcode.app/Contents/Applications/DeviceHub.app).
// It probes the System Events process list: a running "DeviceHub" wins,
// otherwise a running "Simulator" (older macOS) is used. If neither is
// running it tries `open -a DeviceHub`; on failure it silently falls back
// to "Simulator" so callers degrade like the old behavior. No caching:
// the probe takes well under a second.
func simFrontendApp(ctx context.Context, run simCmdRunner) string {
	if run == nil {
		run = runCommand
	}
	out, _, err := run(ctx, 5*time.Second, "osascript", "-e", `tell application "System Events" to get name of processes`)
	if err == nil {
		if strings.Contains(out, "DeviceHub") {
			return "DeviceHub"
		}
		if strings.Contains(out, "Simulator") {
			return "Simulator"
		}
	}
	if _, _, openErr := run(ctx, 15*time.Second, "open", "-a", "DeviceHub"); openErr == nil {
		return "DeviceHub"
	}
	return "Simulator"
}

// tapAppleScript builds the click-at-coordinates script targeting the given
// simulator frontend app name.
func tapAppleScript(app string, x, y int) string {
	return fmt.Sprintf(`tell application %q to activate
delay 0.2
tell application "System Events"
    click at {%d, %d}
end tell`, app, x, y)
}

// typeAppleScript builds the keystroke script targeting the given simulator
// frontend app name; text must already be AppleScript-escaped.
func typeAppleScript(app, escapedText string) string {
	return fmt.Sprintf(`tell application %q to activate
delay 0.2
tell application "System Events"
    keystroke "%s"
end tell`, app, escapedText)
}

// swipeAppleScript builds a drag script with interpolated mouse moves,
// activating the given simulator frontend app first.
func swipeAppleScript(app string, x, y, ex, ey int) string {
	const steps = 8
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("tell application %q to activate\n", app))
	sb.WriteString("delay 0.2\n")
	sb.WriteString("tell application \"System Events\"\n")
	sb.WriteString(fmt.Sprintf("  mouse move to {%d, %d}\n", x, y))
	sb.WriteString("  mouse down\n")
	for i := 1; i <= steps; i++ {
		interX := x + (ex-x)*i/steps
		interY := y + (ey-y)*i/steps
		sb.WriteString(fmt.Sprintf("  mouse move to {%d, %d}\n", interX, interY))
	}
	sb.WriteString("  mouse up\n")
	sb.WriteString("end tell")
	return sb.String()
}

// pressAppleScript builds the key-press script for key, activating the given
// simulator frontend app first. ok=false means the key is unsupported on iOS.
func pressAppleScript(app, key string) (script string, ok bool) {
	switch strings.ToLower(key) {
	case "home":
		return fmt.Sprintf(`tell application %q to activate
delay 0.1
tell application "System Events" to keystroke (ASCII character 28) using {shift down, command down}`, app), true
	case "back":
		return "", false
	case "enter":
		return fmt.Sprintf(`tell application %q to activate
delay 0.1
tell application "System Events" to keystroke return`, app), true
	case "escape":
		return fmt.Sprintf(`tell application %q to activate
delay 0.1
tell application "System Events" to key code 53`, app), true
	default:
		return fmt.Sprintf(`tell application %q to activate
delay 0.1
tell application "System Events" to keystroke "%s"`, app, escapeAppleScriptString(key)), true
	}
}

func (b *iosBackend) listApps(ctx context.Context, device string) (Result, error) {
	out, stderr, err := runCommand(ctx, 15*time.Second, b.xcrunPath, "simctl", "listapps", device)
	if err != nil {
		return Result{IsError: true, Content: fmt.Sprintf("listapps failed: %v\n%s", err, stderr)}, nil
	}

	var sb strings.Builder
	sb.WriteString("Installed apps:\n")
	count := 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "CFBundleIdentifier") {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) == 2 {
				bundleID := strings.Trim(strings.TrimSpace(parts[1]), "\"; ")
				if bundleID == "" || strings.HasPrefix(bundleID, "com.apple.") {
					continue
				}
				sb.WriteString(fmt.Sprintf("  %s\n", bundleID))
				count++
			}
		}
	}
	if count == 0 {
		sb.WriteString("  (no third-party apps found)")
	}
	return Result{Content: sb.String()}, nil
}
