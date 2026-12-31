package tui2

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// handleDebugSlash is /debug with its argument (audit follow-up 5): "export"
// writes the in-memory ring to a temp file, "export <category>" only that
// category's lines - the debug_log tool's export action, from the composer;
// anything else opens the viewer as before.
func (s *Shell) handleDebugSlash(arg string) {
	fields := strings.Fields(arg)
	if len(fields) == 0 || !strings.EqualFold(fields[0], "export") {
		s.OpenDebug()
		return
	}
	category := strings.TrimSpace(strings.Join(fields[1:], " "))
	path, n, err := writeDebugExport(os.TempDir(), category)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: fmt.Sprintf(s.trUI("Debug log export failed: %s"), err.Error())}, true)
		s.SetStatus("Debug export failed")
		return
	}
	if n == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("No debug log entries to export")}, true)
		s.SetStatus("Debug export")
		return
	}
	scope := s.trUI("all categories")
	if category != "" {
		scope = category
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf(s.trUI("Exported %d debug log entries (%s) to: %s"), n, scope, path)}, true)
	s.SetStatus("Debug log exported")
}

// writeDebugExport writes the newest ring entries (2000 at most, as the
// debug_log tool caps them) - only category's when it is not "" - to
// dir/ggcode-debug-<stamp>[-<category>].log and returns the path with the
// number of lines written; ("" , 0, nil) when nothing matched.
func writeDebugExport(dir, category string) (string, int, error) {
	entries := debug.RingHistoryMax(2000, category)
	if len(entries) == 0 {
		return "", 0, nil
	}
	count, capacity := debug.RingStats()
	name := "ggcode-debug-" + time.Now().Format("20060102-150405")
	if category != "" {
		name += "-" + sanitizeDebugExportName(category)
	}
	path := filepath.Join(dir, name+".log")
	var b strings.Builder
	fmt.Fprintf(&b, "# ggcode debug log export\n# Time: %s\n# Category filter: %q\n# Entries: %d (of %d in buffer, capacity %d)\n\n",
		time.Now().Format("2006-01-02 15:04:05 MST"), category, len(entries), count, capacity)
	for _, e := range entries {
		fmt.Fprintf(&b, "[%s] [%s] %s\n", e.Time, e.Category, e.Message)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", 0, err
	}
	return path, len(entries), nil
}

// sanitizeDebugExportName keeps a category usable as a file-name part.
func sanitizeDebugExportName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '/' || r == '\\' || r < 0x20 || r == 0x7f:
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	out := strings.ReplaceAll(b.String(), "..", "_")
	if strings.TrimSpace(out) == "" {
		return "_"
	}
	return out
}

// OpenDebug opens a scrollable viewer for the in-memory debug log ring.
func (s *Shell) OpenDebug() {
	if s.debugOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	entries := debug.RingHistoryMax(200, "")
	var b strings.Builder
	b.WriteString("# " + s.trUI("Debug log") + "\n\n")
	if path := debug.MainLogPath(); path != "" {
		b.WriteString("- " + s.trUI("log file") + ": `" + path + "`\n")
	}
	if len(entries) == 0 {
		b.WriteString("\n_" + s.trUI("No in-memory debug entries yet. Enable GGCODE_DEBUG=1 for file logging.") + "_\n")
	} else {
		b.WriteString(fmt.Sprintf("- %s %d %s\n\n", s.trUI("showing"), len(entries), s.trUI("recent entries (newest first)")))
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			line := fmt.Sprintf("%s [%s] %s", e.Time, e.Category, e.Message)
			if e.Category == "" {
				line = fmt.Sprintf("%s %s", e.Time, e.Message)
			}
			if len([]rune(line)) > 400 {
				line = string([]rune(line)[:400]) + "\u2026"
			}
			b.WriteString(line + "\n\n")
		}
	}
	s.debugOpen = true
	th := s.theme
	cleanup := func() {
		s.debugOpen = false
		s.debugDLG = nil
		s.debugText = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "debug.log",
		Title:       s.trUI("Debug log"),
		Width:       96,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	body := widgets.NewText("debug.body", widgets.TextOptions{
		Text:  b.String(),
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	body.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(body.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("debug.hint", widgets.TextOptions{
		Text:  s.trUI("↑↓ pgup/pgdn scroll · esc close"),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.debugDLG = dlg
	s.debugText = body
	r := route.Route{Kind: route.Dialog, ID: "debug.log"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
