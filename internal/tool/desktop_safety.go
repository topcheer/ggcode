package tool

// Safety gates of desktop_control: actions that can lose the user's work
// (quitting an app, closing a window, quit key combos, a line break in typed
// text) refuse unless the caller passes confirm_risky=true, destructive shell
// text and force-quit chords are refused outright (confirm_risky does not
// override them), and typing into a password field never echoes the text.

import (
	"fmt"
	"sort"
	"strings"
)

// desktopRiskyAction reports whether the action needs confirm_risky, with
// the reason that is echoed back to the model.
func desktopRiskyAction(p desktopParams) (reason string, risky bool) {
	switch p.Action {
	case "quit_app":
		return fmt.Sprintf("quit_app %q closes the app; unsaved changes in it are lost", strings.TrimSpace(p.Text)), true
	case "close_window":
		return "close_window may discard unsaved changes in that window", true
	case "type":
		if strings.ContainsAny(p.Text, "\n\r") {
			return "type text contains a line break: typing presses Return, which submits forms and runs commands in a terminal", true
		}
	case "key_press", "key_combo", "hold_key":
		if combo := desktopNormalizeKeyCombo(p.Text); combo != "" {
			if _, quit := desktopQuitCombos[combo]; quit {
				return fmt.Sprintf("key combo %q quits the frontmost app; unsaved changes are lost", combo), true
			}
			if _, send := desktopSendCombos[combo]; send {
				return fmt.Sprintf("key combo %q is a send shortcut: the message or form is submitted", combo), true
			}
		}
	}
	return "", false
}

// desktopDeniedAction reports an action that is refused outright: typed shell
// text that destroys data or escalates privileges, and the OS force-quit
// chords. confirm_risky does not override a deny.
func desktopDeniedAction(p desktopParams) (reason string, denied bool) {
	switch p.Action {
	case "type":
		if pat := desktopDangerousShellText(p.Text); pat != "" {
			return fmt.Sprintf("typed text matches the destructive shell pattern %q", pat), true
		}
	case "key_press", "key_combo", "hold_key":
		if combo := desktopNormalizeKeyCombo(p.Text); combo != "" {
			if _, bad := desktopDenyCombos[combo]; bad {
				return fmt.Sprintf("key combo %q opens an OS force-quit / security screen", combo), true
			}
		}
	}
	return "", false
}

func desktopDeniedMessage(reason string) string {
	return fmt.Sprintf("refused: %s. This action is denied outright (confirm_risky does not override it).", reason)
}

// desktopSendCombos are the always-confirm send shortcuts: they submit the
// message or form in mail, chat and most web apps.
var desktopSendCombos = map[string]bool{
	"cmd+return": true, "cmd+enter": true,
	"ctrl+return": true, "ctrl+enter": true,
}

// desktopDenyCombos are the destructive OS chords: Cmd+Option+Esc opens the
// Force Quit dialog on macOS and Ctrl+Alt+Delete the security screen on
// Windows/Linux.
var desktopDenyCombos = map[string]bool{
	"alt+cmd+esc": true, "alt+ctrl+delete": true,
}

// desktopDangerousShellText returns the pattern matched by typed text, or "".
// The check is deliberately literal: it looks for the shell constructs that
// destroy data or pipe a download into a shell, on a whitespace-collapsed
// lowercase copy of the text.
func desktopDangerousShellText(text string) string {
	collapsed := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if collapsed == "" {
		return ""
	}
	if pat := desktopDangerousDeleteTarget(collapsed); pat != "" {
		return pat
	}
	for _, pat := range []string{
		"sudo ", "doas ",
		"mkfs", "dd if=", ":(){ :|:& };:", ":(){:|:&};:",
		"> /dev/", "of=/dev/",
		"diskutil erasedisk", "diskutil erasevolume", "format c:",
		"chmod -r 777 /", "chown -r root /", "shutdown -h", "shutdown /s", "reboot",
	} {
		if strings.Contains(collapsed, pat) {
			return strings.TrimSpace(pat)
		}
	}
	for _, pipe := range []string{"| sh", "|sh", "| bash", "|bash", "| zsh", "|zsh", "| python", "|python", "| perl"} {
		if strings.Contains(collapsed, pipe) {
			return strings.TrimSpace(pipe)
		}
	}
	return ""
}

// desktopDangerousDeleteTarget looks for a recursive forced delete whose
// target is the filesystem root, /*, or the home directory. Deleting a normal
// path (rm -rf /Users/me/build) does not match.
func desktopDangerousDeleteTarget(collapsed string) string {
	fields := strings.Fields(collapsed)
	for i, f := range fields {
		name := f
		if k := strings.LastIndex(name, "/"); k >= 0 {
			name = name[k+1:] // sudo/rm, /bin/rm
		}
		if name != "rm" {
			continue
		}
		recursive, force := false, false
		j := i + 1
		for ; j < len(fields); j++ {
			flag := fields[j]
			if !strings.HasPrefix(flag, "-") || flag == "--" {
				break
			}
			flags := strings.TrimPrefix(flag, "-")
			if strings.ContainsAny(flags, "rR") {
				recursive = true
			}
			if strings.Contains(flags, "f") {
				force = true
			}
		}
		if !recursive || !force || j >= len(fields) {
			continue
		}
		switch fields[j] {
		case "/", "/*", "/.", "~", "~/", "$home", "${home}":
			return "rm -rf " + fields[j]
		}
	}
	return ""
}

func desktopRiskyMessage(reason string) string {
	return fmt.Sprintf("%s. Re-run the same call with confirm_risky=true once you have confirmed with the user (or saved the document first).", reason)
}

// desktopQuitCombos are the key combos that quit the frontmost app
// (normalized: lowercase, modifiers sorted, cmd/ctrl/alt/shift aliases).
var desktopQuitCombos = map[string]bool{
	"cmd+q": true, "ctrl+q": true, "alt+f4": true,
}

// desktopNormalizeKeyCombo turns "Command + Q", "cmd-Q" or "super+q" into
// "cmd+q" so quit combos can be recognised however they were spelled.
// Returns "" when the combo cannot be parsed.
func desktopNormalizeKeyCombo(combo string) string {
	parts := strings.FieldsFunc(strings.ToLower(combo), func(r rune) bool { return r == '+' || r == '-' || r == ' ' })
	if len(parts) == 0 {
		return ""
	}
	mods := make([]string, 0, len(parts))
	var key string
	for _, part := range parts {
		switch part {
		case "":
			continue
		case "cmd", "command", "meta", "super", "win", "windows":
			mods = append(mods, "cmd")
		case "ctrl", "control":
			mods = append(mods, "ctrl")
		case "alt", "option", "opt":
			mods = append(mods, "alt")
		case "shift":
			mods = append(mods, "shift")
		case "fn":
			mods = append(mods, "fn")
		default:
			if key != "" {
				return "" // two non-modifier keys: not a plain combo
			}
			key = part
		}
	}
	if key == "" {
		return ""
	}
	sort.Strings(mods)
	mods = dedupeStrings(mods)
	return strings.Join(append(mods, key), "+")
}

func dedupeStrings(in []string) []string {
	out := in[:0]
	for i, s := range in {
		if i == 0 || in[i-1] != s {
			out = append(out, s)
		}
	}
	return out
}

// desktopSecureRole reports whether a role is a password field.
func desktopSecureRole(role string) bool {
	return strings.Contains(strings.ToLower(role), "secure") || strings.Contains(strings.ToLower(role), "password")
}

// desktopMaskTypeResult replaces the type transcript when the target is a
// password field, so the typed secret never reaches the model or the logs.
func desktopMaskTypeResult(res Result, p desktopParams, secure bool) Result {
	if secure && p.Action == "type" && !res.IsError {
		res.Content = fmt.Sprintf("Typed %d characters into password field %s (value hidden)", len([]rune(p.Text)), p.Ref)
	}
	return res
}

// annotateDesktopErrcode is the desktop_control variant of the Execute-level
// errcode choke point (#5209 D4): same [error_code=X] prefix and classifier
// as the browser tool, but the retry hints speak about the desktop (refs,
// settle, observation) instead of pages and selectors.
func annotateDesktopErrcode(r Result) Result {
	if !r.IsError || strings.Contains(r.Content, errcodePrefixMarker) {
		return r
	}
	code := classifyBrowserErrContent(r.Content)
	content := fmt.Sprintf("%s%s] %s", errcodePrefixMarker, code, r.Content)
	if hint := desktopRetryHint(code, r.Content); hint != "" {
		content += "\n" + hint
	}
	return Result{IsError: true, Content: content, Images: r.Images, SuggestedWorkingDir: r.SuggestedWorkingDir, FollowUpMessages: r.FollowUpMessages}
}

func desktopRetryHint(code browserErrCode, content string) string {
	switch code {
	case browserErrTimeout:
		return "the app may still be working - raise timeout_ms / settle_ms, or run action \"observe\" to see the current screen state"
	case browserErrElementNotFound:
		if strings.Contains(content, "element ref") {
			return "take a fresh observation (action \"observe\") or snapshot_ui, then use the new @d refs"
		}
		return "the element is not in the frontmost app's tree - observe first, or click by x/y from the observation screenshot"
	case browserErrAmbiguous:
		return "several elements match - pass index (1-based) to pick one, or click by @d ref from the observation"
	case browserErrInvalidArg:
		return "fix the parameter values listed in the message"
	default:
		return ""
	}
}
