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
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Instructions are unavailable in this session.")}, true)
		s.SetStatus(s.trUI("Instructions unavailable"))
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
		Title:       s.trUI("Instructions & memory"),
		Width:       88,
		ScrollBody:  true,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	md := s.newMarkdown("instructions.body", s.markdownOpts(contextDocsMarkdown(docs)))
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

// gitDiffFile is one parsed file section of a unified git diff.
type gitDiffFile struct {
	Path      string
	Status    string // A, M, D or R
	Additions int
	Deletions int
	Text      string
}

// parseGitDiffFiles splits a unified diff into per-file sections with status
// and line counts. Unknown/plain diffs fall back to a single synthetic file.
func parseGitDiffFiles(text string) []gitDiffFile {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	var files []gitDiffFile
	cur := gitDiffFile{Status: "M"}
	// Accumulate each file section in a Builder. Repeated `cur.Text += line`
	// copies the whole section for every line, which is O(n²) in the diff size
	// and froze the UI for seconds on large diffs.
	var body strings.Builder
	flush := func() {
		cur.Text = body.String()
		body.Reset()
		if strings.TrimSpace(cur.Text) != "" {
			if cur.Path == "" {
				cur.Path = "(changes)"
			}
			files = append(files, cur)
		}
	}
	inHunk := false
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			cur = gitDiffFile{Status: "M"}
			inHunk = false
		}
		switch {
		case strings.HasPrefix(line, "new file mode "):
			cur.Status = "A"
		case strings.HasPrefix(line, "deleted file mode "):
			cur.Status = "D"
		case strings.HasPrefix(line, "rename from "):
			cur.Status = "R"
		case strings.HasPrefix(line, "rename to "):
			cur.Path = strings.TrimSpace(strings.TrimPrefix(line, "rename to "))
		case strings.HasPrefix(line, "+++ "):
			if p := strings.TrimSpace(strings.TrimPrefix(line, "+++ ")); p != "/dev/null" {
				cur.Path = strings.TrimPrefix(p, "b/")
			}
		case strings.HasPrefix(line, "--- ") && cur.Path == "":
			if p := strings.TrimSpace(strings.TrimPrefix(line, "--- ")); p != "/dev/null" {
				cur.Path = strings.TrimPrefix(p, "a/")
			}
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		}
		if inHunk {
			switch {
			case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++ "):
				cur.Additions++
			case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--- "):
				cur.Deletions++
			}
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	flush()
	if len(files) == 0 {
		files = append(files, gitDiffFile{Path: "(changes)", Status: "M", Text: text})
	}
	return files
}

// OpenGitDiff opens a two-pane workbench: changed files on the left, the
// selected unified diff with an aligned line-number gutter on the right.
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
		s.appendEntry(&Entry{Kind: EntrySystem, Text: s.trUI("Diff unavailable: no working directory.")}, true)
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
		Title:       s.trUI("Working tree diff"),
		Width:       120,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Card.Style.Height = core.Percent(88)
	dlg.Root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}
	dlg.Body.Style.Direction = core.Row
	dlg.Body.Style.Gap = 1

	left := core.NewNode("git.diff.files")
	left.Style.Direction = core.Column
	left.Style.Width = core.Percent(36)
	left.Style.MinWidth = core.Px(28)
	left.Style.Height = core.Percent(100)
	listTitle := widgets.NewText("git.diff.files.title", widgets.TextOptions{
		Text: s.trUI("Changed files"), Style: core.Style{Fg: th.Muted, Bold: true}, Wrap: textutil.NoWrap,
	})
	listTitle.Node.Style.Height = core.Px(1)
	left.AddChild(listTitle.Node)
	fileList := widgets.NewSelect("git.diff.file-list", widgets.SelectOptions{
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Bg: th.Accent, Fg: th.Bg, Bold: true},
		HoverStyle:    core.Style{Bg: th.Panel, Fg: th.Text},
		Description:   core.Style{Fg: th.Muted},
		MaxVisible:    30,
	})
	fileList.Node.Style.FlexGrow = 1
	fileList.Node.Style.MinHeight = core.Px(4)
	left.AddChild(fileList.Node)

	right := core.NewNode("git.diff.detail")
	right.Style.Direction = core.Column
	right.Style.FlexGrow = 1
	right.Style.MinWidth = core.Px(40)
	right.Style.Height = core.Percent(100)
	detailHeader := widgets.NewText("git.diff.detail.header", widgets.TextOptions{
		Style: core.Style{Fg: th.Text, Bold: true}, Wrap: textutil.NoWrap,
	})
	detailHeader.Node.Style.Height = core.Px(1)
	right.AddChild(detailHeader.Node)
	scroll := widgets.NewScrollBox("git.diff.scroll", widgets.ScrollBoxOptions{
		Background:    core.Style{Bg: th.Panel},
		Scrollbar:     core.Style{Fg: th.Muted},
		ShowScrollbar: true,
	})
	scroll.Node.Style.FlexGrow = 1
	scroll.Node.Style.MinHeight = core.Px(4)
	diffView := widgets.NewDiff("git.diff.body", widgets.DiffOptions{
		Style:           core.Style{Fg: th.Text, Bg: th.Panel},
		AddStyle:        core.Style{Fg: th.Success},
		DelStyle:        core.Style{Fg: th.Danger},
		HunkStyle:       core.Style{Fg: th.Accent, Bold: true},
		FileStyle:       core.Style{Fg: th.Text, Bold: true},
		MetaStyle:       core.Style{Fg: th.Muted},
		LineNumberStyle: core.Style{Fg: th.Muted},
		LineNumbers:     true,
		Wrap:            true,
	})
	diffView.Node.Style.Width = core.Percent(100)
	scroll.Content.AddChild(diffView.Node)
	right.AddChild(scroll.Node)

	dlg.Body.AddChild(left)
	dlg.Body.AddChild(right)

	var files []gitDiffFile
	selected := 0
	update := func(index int) {
		if len(files) == 0 {
			detailHeader.SetText("")
			diffView.SetText("")
			return
		}
		if index < 0 || index >= len(files) {
			index = 0
		}
		selected = index
		f := files[index]
		detailHeader.SetText(fmt.Sprintf("%s  %s  +%d -%d", f.Status, f.Path, f.Additions, f.Deletions))
		diffView.SetText(f.Text)
		scroll.ScrollToTop()
	}
	load := func() {
		text, err := runGitDiff(root)
		if err != nil {
			files = nil
			fileList.SetItems(nil)
			detailHeader.SetText("")
			diffView.SetText(s.trUI("Diff unavailable") + ": " + err.Error())
			dlg.Title.SetText("Working tree diff · unavailable")
			return
		}
		files = parseGitDiffFiles(text)
		items := make([]widgets.SelectItem, 0, len(files))
		for _, f := range files {
			items = append(items, widgets.SelectItem{
				ID:          f.Path,
				Label:       f.Status + "  " + f.Path,
				Description: fmt.Sprintf("+%d -%d", f.Additions, f.Deletions),
			})
		}
		fileList.SetItems(items)
		if len(files) == 0 {
			detailHeader.SetText("")
			diffView.SetText(fmt.Sprintf(s.trUI("No uncommitted changes in %s"), root))
			dlg.Title.SetText("Working tree diff · clean")
			return
		}
		fileList.SetSelected(0)
		update(0)
		dlg.Title.SetText("Working tree diff · " + root)
	}
	fileList.OnMove = func(index int) { update(index) }
	// "enter/y copy path": Enter on the list copies too, not just y.
	var copyPath func()
	fileList.OnSelect = func(_ widgets.SelectItem, index int) {
		update(index)
		if copyPath != nil {
			copyPath()
		}
	}
	origListKey := fileList.Node.KeyFunc
	fileList.Node.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyRune && ev.Mods == 0 {
			delta := 0
			switch ev.Rune {
			case 'j', 'J':
				delta = 1
			case 'k', 'K':
				delta = -1
			}
			if delta != 0 {
				fileList.SetSelected(selected + delta)
				update(fileList.SelectedIndex())
				return true
			}
		}
		if origListKey != nil {
			return origListKey(n, ev)
		}
		return false
	}
	copyPath = func() {
		if selected < 0 || selected >= len(files) {
			return
		}
		path := files[selected].Path
		if s.app.CopyText(path) {
			s.toast(s.trUI("Copied path")+": "+path, s.theme.Success)
			s.SetStatus(s.trUI("Copied diff path"))
		} else {
			s.toast("Path: "+path, s.theme.Warning)
		}
	}
	load()
	scrollKeys := scrollBoxKeyHandler(scroll)
	origRootKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if scrollKeys != nil && scrollKeys(ev) {
			return true
		}
		if ev.Key == core.KeyRune && ev.Mods == 0 {
			switch ev.Rune {
			case 'r', 'R':
				load()
				return true
			case 'y', 'Y':
				copyPath()
				return true
			case 'j', 'J':
				if s.app.Focused() != fileList.Node {
					fileList.SetSelected(selected + 1)
					update(fileList.SelectedIndex())
					return true
				}
			case 'k', 'K':
				if s.app.Focused() != fileList.Node {
					fileList.SetSelected(selected - 1)
					update(fileList.SelectedIndex())
					return true
				}
			}
		}
		if ev.Key == core.KeyEnter && s.app.Focused() != fileList.Node {
			copyPath()
			return true
		}
		if origRootKey != nil {
			return origRootKey(n, ev)
		}
		return false
	}
	hint := widgets.NewText("git.diff.hint", widgets.TextOptions{
		Text:  "↑↓/jk files · enter/y copy path · r reload · esc close",
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	copyBtn := widgets.NewButton("git.diff.copy", widgets.ButtonOptions{
		Label: "Copy path", Style: core.Style{Fg: th.Accent},
		Padding: core.Symmetric(0, 1), OnClick: copyPath,
	})
	copyBtn.Node.Style.FlexShrink = 0
	dlg.Footer.AddChild(copyBtn.Node)
	s.diffDLG = dlg
	s.diffView = diffView
	r := route.Route{Kind: route.Dialog, ID: "git.diff"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: fileList.Node, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}
