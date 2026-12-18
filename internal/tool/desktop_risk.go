package tool

// Offline target-risk heuristic for desktop_control: the multilingual
// fallback of the design's risk score. A click whose target names an
// irreversible action (delete / format / reset / pay, 删除 / 格式化 / 付款)
// needs confirm_risky, while a BACKS_OUT button (Cancel / 取消 / No) is
// always safe - backing out of a dangerous dialog must never be blocked.

import (
	"fmt"
	"strings"
	"unicode"
)

// desktopTargetLabel returns the text that names what a click-family action
// will hit: the element a ref points at, the text a finder searches for, or
// the last segment of a menu path. Every action that can press a target is
// included - a press is a click however it is spelled (mouse_down / mouse_up,
// drag, right / middle click), so a "Delete" button must not become reachable
// by renaming the action. Actions that cannot destroy anything by themselves
// (typing, scrolling, moving) return "".
func desktopTargetLabel(p desktopParams) string {
	switch p.Action {
	case "menu_select":
		return desktopLastMenuSegment(p.Text)
	case "find_and_click", "wait_and_click":
		return strings.TrimSpace(p.Text)
	case "click", "double_click", "triple_click", "modifier_click",
		"right_click", "middle_click", "mouse_down", "mouse_up", "drag":
		if p.Ref != "" {
			if e, ok := desktopRefElement(p.Ref); ok {
				return e.Label
			}
		}
		// A drag names its start target by text when no ref resolves.
		if p.Action == "drag" {
			return strings.TrimSpace(p.Text)
		}
	}
	return ""
}

// desktopLastMenuSegment returns the item a menu path clicks ("File > Move to
// Trash" -> "Move to Trash"); separators follow the tool's accepted spellings.
func desktopLastMenuSegment(path string) string {
	parts := strings.FieldsFunc(path, func(r rune) bool {
		return r == '>' || r == '/' || r == '→'
	})
	if len(parts) == 0 {
		return ""
	}
	return strings.TrimSpace(parts[len(parts)-1])
}

// desktopHeuristicRisk reports whether a target label names an irreversible
// action. A BACKS_OUT label is explicitly safe.
func desktopHeuristicRisk(label string) (reason string, risky bool) {
	label = strings.ToLower(strings.TrimSpace(label))
	if label == "" {
		return "", false
	}
	if desktopBacksOutLabel(label) {
		return "", false
	}
	if kw := desktopIrreversibleKeyword(label); kw != "" {
		return fmt.Sprintf("%q is an irreversible action (%s)", label, kw), true
	}
	return "", false
}

// desktopBacksOutLabel: buttons that cancel or dismiss a dangerous dialog.
var desktopBacksOutLabels = []string{
	"cancel", "取消", "no", "否", "don't allow", "不允许", "not now", "暂不",
	"back", "返回", "close", "关闭", "keep", "保留", "keep both", "保留两者",
	"revert", "撤销", "skip", "跳过", "later", "以后", "dismiss", "忽略",
	"don't delete", "不删除", "keep file", "保留文件",
}

func desktopBacksOutLabel(label string) bool {
	for _, b := range desktopBacksOutLabels {
		// Chinese needs no word space: "取消删除" starts with "取消".
		if label == b || strings.HasPrefix(label, b+" ") || (desktopHasNonASCII(b) && strings.HasPrefix(label, b)) {
			return true
		}
	}
	return false
}

// desktopIrreversibleKeywords: targets that destroy data, settings or money.
// English entries are matched on word boundaries, Chinese as substrings.
var desktopIrreversibleKeywords = []string{
	// data loss
	"delete", "remove", "erase", "wipe", "purge", "destroy", "move to trash",
	"discard", "don't save", "do not save", "overwrite", "replace all",
	"clear all", "clear history", "clear data", "empty trash",
	// system / settings
	"format", "reset", "uninstall", "factory", "restore factory", "erase all",
	// money
	"pay", "payment", "purchase", "buy now", "checkout", "transfer money",
	// Chinese: data loss
	"删除", "移除", "清除", "清空", "丢弃", "放弃", "不保存", "覆盖", "移到废纸篓", "清倒废纸篓",
	// Chinese: system / settings
	"格式化", "重置", "卸载", "恢复出厂", "抹掉",
	// Chinese: money
	"付款", "支付", "转账", "购买", "结账",
}

// desktopIrreversibleKeyword returns the keyword the label contains, or "".
func desktopIrreversibleKeyword(label string) string {
	for _, kw := range desktopIrreversibleKeywords {
		if desktopKeywordMatch(label, kw) {
			return kw
		}
	}
	return ""
}

func desktopKeywordMatch(label, kw string) bool {
	if desktopHasNonASCII(kw) {
		return strings.Contains(label, kw)
	}
	return desktopContainsWord(label, kw)
}

func desktopHasNonASCII(s string) bool {
	for _, r := range s {
		if r > unicode.MaxASCII {
			return true
		}
	}
	return false
}

// desktopContainsWord reports whether kw occurs in label on word boundaries,
// so "reset" matches "Reset All" but not "preset".
func desktopContainsWord(label, kw string) bool {
	for start := 0; ; {
		i := strings.Index(label[start:], kw)
		if i < 0 {
			return false
		}
		start += i
		end := start + len(kw)
		if desktopWordBoundary(label, start, end) {
			return true
		}
		start++
	}
}

func desktopWordBoundary(label string, start, end int) bool {
	isWord := func(b byte) bool {
		return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z')
	}
	if start > 0 && isWord(label[start-1]) {
		return false
	}
	if end < len(label) && isWord(label[end]) {
		return false
	}
	return true
}
