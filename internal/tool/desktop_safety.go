package tool

// Safety gates of desktop_control: actions that can lose the user's work
// (quitting an app, closing a window, quit key combos) refuse unless the
// caller passes confirm_risky=true, and typing into a password field never
// echoes the text.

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
	case "key_press", "key_combo", "hold_key":
		if combo := desktopNormalizeKeyCombo(p.Text); combo != "" {
			if _, quit := desktopQuitCombos[combo]; quit {
				return fmt.Sprintf("key combo %q quits the frontmost app; unsaved changes are lost", combo), true
			}
		}
	}
	return "", false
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
