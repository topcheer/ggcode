package agent

import (
	"fmt"
	"regexp"
	"strings"
)

// Helpers of the refusal-rule gate that predate session rules and are kept
// as they were: what counts as a read-only command, which tools can change
// anything, and which parameters of a call carry a path.

var refusalReadOnlyCmdPattern = regexp.MustCompile(
	`^\s*(?:git\s+(?:status|log|diff|show|blame)|grep|rg|cat|head|tail|ls|find|wc|file|stat|which|pwd|echo)\b`)

var refusalCmdWriteEvidence = regexp.MustCompile(
	`(?:\d)?>{1,2}|&>|-delete\b|-exec(dir)?\b|-fprint\w*\b|-fls\b|--output(=|\s)` +
		`|\b(?:tee|sponge|truncate|cpio)\b` +
		`|\bdd\s+[^;|]*\bof=` +
		`|\bxargs\s+(?:\S*/|env\s+|sudo\s+)?(?:rm|rmdir|mv|cp|chmod|chown|truncate|shred|dd|ln|mkdir|touch|tee|sh|bash)\b` +
		`|(?:;|&&|\|\||\||\n)\s*(?:rm|rmdir|mv|cp|chmod|chown|truncate|shred|dd|tee|sponge|ln|mkdir|touch|sh|bash|zsh)\b` +
		`|(?:\||\n|;|&&|\|\|)\s*(?:python\d?|perl|ruby|node|ssh)\b`)

// refusalPathPattern: slash paths, or a dotted token taken as a WHOLE - all
// dot-separated segments, so a version (v1.3.299) or multi-dot name (a.b.c)
// is one anchor. The earlier form allowed a single `.ext` segment, which
// turned "v1.3.299" into the anchor "v1.3" that also matched "v1.3.300".

var refusalWriteTools = map[string]bool{
	"edit_file": true, "multi_edit_file": true, "write_file": true,
	"multi_file_edit": true, "multi_file_write": true, "file_ops": true,
	"batch_replace": true, "notebook_edit": true, "run_command": true,
	"start_command": true, "git_add": true, "git_commit": true,
	"git_checkout": true, "git_reset": true, "git_revert": true,
	"git_tag": true, "git_stash": true, "apply_patch": true,
	// these carry a path or a command under another name
	"merge_worktree": true, "undo_edit": true,
	"write_command_input": true, "scaffold_project": true,
}

var refusalPathKeys = map[string]bool{
	"file_path": true, "path": true, "file": true,
	"notebook_path": true, "notebook": true,
	"source": true, "destination": true, "to_path": true,
	"worktree": true, "output_dir": true, "input": true,
}

func collectPathValues(node any, b *strings.Builder) {
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			if refusalPathKeys[k] {
				if s, ok := child.(string); ok {
					b.WriteString(s)
					b.WriteByte('\n')
				}
			}
			collectPathValues(child, b)
		}
	case []any:
		for _, child := range v {
			collectPathValues(child, b)
		}
	}
}

func refusalAgeWords(secs int64) string {
	h := secs / 3600
	switch {
	case h < 1:
		return "just now"
	case h < 24:
		return fmt.Sprintf("%d hour(s) ago", h)
	default:
		return fmt.Sprintf("%d day(s) ago", h/24)
	}
}
