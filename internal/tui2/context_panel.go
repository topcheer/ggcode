package tui2

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

func contextDocsMarkdown(docs ContextDocs) string {
	var b strings.Builder
	b.WriteString("# Instructions & memory\n\n")
	if docs.WorkingDir != "" {
		b.WriteString("- **workspace:** `" + docs.WorkingDir + "`\n")
	}
	if len(docs.ProjectMemoryFiles) > 0 {
		b.WriteString("\n## Project memory files\n\n")
		for _, f := range docs.ProjectMemoryFiles {
			b.WriteString("- `" + f + "`\n")
		}
	} else {
		b.WriteString("\n## Project memory files\n\n_None_\n")
	}
	if len(docs.KeyedInstructions) > 0 {
		b.WriteString("\n## Keyed instructions\n\n")
		for _, ki := range docs.KeyedInstructions {
			actor := ""
			if ki.Actor != "" {
				actor = " _(" + ki.Actor + ")_"
			}
			b.WriteString("### " + ki.Key + actor + "\n\n")
			b.WriteString(ki.Value + "\n\n")
		}
	}
	b.WriteString("\n## System prompt\n\n")
	sp := strings.TrimSpace(docs.SystemPrompt)
	if sp == "" {
		sp = "_No system prompt is active._"
	}
	r := []rune(sp)
	if len(r) > 24000 {
		sp = string(r[:24000]) + "\n\n\u2026 (truncated; full prompt is longer)"
	}
	b.WriteString(sp)
	return b.String()
}

// OpenInstructions opens a scrollable view of the active instructions,
// project memory files, keyed instructions and system prompt.
func (s *Shell) OpenInstructions() {
	if s.contextOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	var catalog ContextCatalog
	if s.backend != nil {
		catalog, _ = s.backend.(ContextCatalog)
	}
	if catalog == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Instructions are unavailable in this session."}, true)
		s.SetStatus("Instructions unavailable")
		return
	}
	docs := catalog.ContextDocs()
	s.contextOpen = true
	th := s.theme
	cleanup := func() {
		s.contextOpen = false
		s.contextDLG = nil
		s.contextMD = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "instructions",
		Title:       "Instructions & memory",
		Width:       88,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := widgets.NewMarkdown("instructions.body", s.markdownOpts(contextDocsMarkdown(docs)))
	md.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(md.Node)
	bindDialogScrollKeys(dlg)
	hint := widgets.NewText("instructions.hint", widgets.TextOptions{
		Text:  "\u2191\u2193 pgup/pgdn scroll \u00b7 esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.contextDLG = dlg
	s.contextMD = md
	r := route.Route{Kind: route.Dialog, ID: "instructions"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func runGitDiff(root string) (string, error) {
	run := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := run("diff", "--no-color", "HEAD", "--"); err == nil {
		if strings.TrimSpace(out) != "" {
			return trimTrailingNewlines(out), nil
		}
		// HEAD exists but no diff: also check staged separately (some setups
		// treat HEAD differently) and return a friendly empty message.
		return "", nil
	}
	if out, err := run("rev-parse", "--is-inside-work-tree"); err == nil && strings.TrimSpace(out) == "true" {
		if diff, derr := run("diff", "--no-color", "--"); derr == nil && strings.TrimSpace(diff) != "" {
			return trimTrailingNewlines(diff), nil
		}
		if diff, derr := run("diff", "--no-color", "--cached", "--"); derr == nil && strings.TrimSpace(diff) != "" {
			return trimTrailingNewlines(diff), nil
		}
		return "", nil
	}
	return "", fmt.Errorf("not a git repository: %s", root)
}

func trimTrailingNewlines(s string) string {
	return strings.TrimRight(s, "\r\n")
}

// OpenGitDiff opens a scrollable viewer for the current working-tree diff.
func (s *Shell) OpenGitDiff() {
	if s.diffOpen || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	root := strings.TrimSpace(s.info().WorkingDir)
	if root == "" {
		if wd, err := os.Getwd(); err == nil {
			root = wd
		}
	}
	if root == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Diff unavailable: no working directory."}, true)
		return
	}
	s.diffRoot = root
	th := s.theme
	s.diffOpen = true
	cleanup := func() {
		s.diffOpen = false
		s.diffDLG = nil
		s.diffView = nil
	}
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "git.diff",
		Title:       "Working tree diff",
		Width:       96,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	diffView := widgets.NewDiff("git.diff.body", widgets.DiffOptions{
		Style: core.Style{Fg: th.Text},
		Wrap:  true,
	})
	diffView.Node.Style.Width = core.Percent(100)
	dlg.Body.AddChild(diffView.Node)
	load := func() {
		text, err := runGitDiff(root)
		if err != nil {
			diffView.SetText("Diff unavailable: " + err.Error())
			dlg.Title.SetText("Working tree diff \u00b7 unavailable")
			return
		}
		if strings.TrimSpace(text) == "" {
			diffView.SetText("No uncommitted changes in " + root)
			dlg.Title.SetText("Working tree diff \u00b7 clean")
			return
		}
		diffView.SetText(text)
		dlg.Title.SetText("Working tree diff \u00b7 " + root)
	}
	load()
	bindDialogScrollKeys(dlg)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods == 0 && (ev.Rune == 'r' || ev.Rune == 'R') {
			load()
			if dlg.Scroll != nil {
				dlg.Scroll.ScrollToTop()
			}
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	hint := widgets.NewText("git.diff.hint", widgets.TextOptions{
		Text:  "\u2191\u2193 pgup/pgdn scroll \u00b7 r reload \u00b7 esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	s.diffDLG = dlg
	s.diffView = diffView
	r := route.Route{Kind: route.Dialog, ID: "git.diff"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
