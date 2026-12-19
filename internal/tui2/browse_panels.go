package tui2

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/topcheer/ggcode/internal/filemention"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

// OpenSkills opens the searchable skills browser. Selecting a skill inserts a
// ready-to-send prompt that invokes it into the composer.
func (s *Shell) OpenSkills() {
	if s.skillsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	var catalog SkillCatalog
	if s.backend != nil {
		catalog, _ = s.backend.(SkillCatalog)
	}
	if catalog == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Skills are unavailable in this session."}, true)
		s.SetStatus("Skills unavailable")
		return
	}
	s.skillsList = catalog.Skills()
	if s.opts.OnSkillsChanged != nil {
		s.opts.OnSkillsChanged()
	}
	p := s.openListPanel(listPanelConfig{
		ID:          "skills.panel",
		Title:       fmt.Sprintf("Skills (%d)", len(s.skillsList)),
		Placeholder: "Filter skills by name, description or source\u2026",
		Width:       84,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.skillsList))
			for _, sk := range s.skillsList {
				hay := strings.ToLower(strings.Join([]string{sk.Name, sk.Description, sk.Source, sk.Path, sk.WhenToUse}, " "))
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				desc := compactOneLine(sk.Description, 74)
				if desc == "" {
					desc = sk.Source
				}
				items = append(items, widgets.SelectItem{ID: sk.Name, Label: sk.Name, Description: desc})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, sk := range s.skillsList {
				if sk.Name != item.ID {
					continue
				}
				lines := []string{}
				if sk.Description != "" {
					lines = append(lines, compactOneLine(sk.Description, 150))
				}
				if sk.WhenToUse != "" {
					lines = append(lines, s.trUI("when")+": "+compactOneLine(sk.WhenToUse, 140))
				}
				meta := []string{}
				if sk.Source != "" {
					meta = append(meta, s.trUI("source")+": "+sk.Source)
				}
				if sk.Path != "" {
					meta = append(meta, s.trUI("path")+": "+sk.Path)
				}
				if sk.ArgumentHint != "" {
					meta = append(meta, s.trUI("args")+": "+sk.ArgumentHint)
				}
				if len(meta) > 0 {
					lines = append(lines, compactOneLine(strings.Join(meta, " \u00b7 "), 150))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		Hint: func(n int) string {
			if len(s.skillsList) == 0 {
				return s.trUI("no skills configured") + " \u00b7 " + s.trUI("add skills in .ggcode/skills or ~/.ggcode/skills") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %s \u00b7 %s", n, len(s.skillsList), s.trUI("skills"), s.trUI("enter insert prompt"), s.trUI("esc close"))
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, sk := range s.skillsList {
				if sk.Name == item.ID {
					return s.skillDetailMarkdown(sk)
				}
			}
			return ""
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.insertSkillPrompt(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Insert prompt" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.insertSkillPrompt(pl, item)
					}
				},
			},
		},
		OnClose: func() { s.skillsPanel = nil },
	})
	s.skillsPanel = p
}

// OpenTools opens the searchable tool registry browser. Selecting a tool
// copies its name to the clipboard for use in prompts or configs.
func (s *Shell) OpenTools() {
	if s.toolsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	var catalog ToolCatalog
	if s.backend != nil {
		catalog, _ = s.backend.(ToolCatalog)
	}
	if catalog == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "The tool registry is unavailable in this session."}, true)
		s.SetStatus("Tools unavailable")
		return
	}
	s.toolsList = catalog.Tools()
	p := s.openListPanel(listPanelConfig{
		ID:          "tools.panel",
		Title:       fmt.Sprintf("Tools (%d)", len(s.toolsList)),
		Placeholder: "Filter tools by name or description\u2026",
		Width:       84,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := make([]widgets.SelectItem, 0, len(s.toolsList))
			for _, tl := range s.toolsList {
				hay := strings.ToLower(tl.Name + " " + tl.Description)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				items = append(items, widgets.SelectItem{
					ID:          tl.Name,
					Label:       tl.Name,
					Description: compactOneLine(tl.Description, 78),
				})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, tl := range s.toolsList {
				if tl.Name == item.ID {
					return compactOneLine(tl.Description, 220)
				}
			}
			return ""
		},
		Hint: func(n int) string {
			if len(s.toolsList) == 0 {
				return s.trUI("no tools registered") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d/%d %s \u00b7 %s \u00b7 %s", n, len(s.toolsList), s.trUI("tools"), s.trUI("enter copy tool name"), s.trUI("esc close"))
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, ti := range s.toolsList {
				if ti.Name == item.ID {
					return s.toolDetailMarkdown(ti)
				}
			}
			return ""
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.copyToolName(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Copy name" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.copyToolName(pl, item)
					}
				},
			},
		},
		OnClose: func() { s.toolsPanel = nil },
	})
	s.toolsPanel = p
}

func humanFileSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func (s *Shell) fileDisplayDir() string {
	dir := filepath.ToSlash(strings.TrimPrefix(s.fileDir, string(os.PathSeparator)))
	if dir == "" || dir == "." {
		return "/"
	}
	return "/" + dir
}

func (s *Shell) fileTitle() string {
	return "Files \u00b7 " + s.fileDisplayDir()
}

func (s *Shell) fileAbsPath(rel string) string {
	if rel == "" || rel == "." {
		return s.fileRoot
	}
	return filepath.Join(s.fileRoot, rel)
}

func (s *Shell) fileEnterDir(dir string) {
	clean := filepath.Clean(dir)
	if clean == "." || clean == "" {
		clean = ""
	}
	s.fileDir = clean
	if s.filesPanel != nil {
		if s.filesPanel.dlg != nil && s.filesPanel.dlg.Title != nil {
			s.filesPanel.dlg.Title.SetText(s.fileTitle())
		}
		if s.filesPanel.filter != nil {
			s.filesPanel.filter.SetValue("")
		}
		s.filesPanel.refresh(false)
	}
}

func (s *Shell) fileGoParent() {
	if s.fileDir == "" || s.fileDir == "." {
		return
	}
	parent := filepath.Dir(s.fileDir)
	if parent == "." {
		parent = ""
	}
	s.fileEnterDir(parent)
}

func (s *Shell) fileListItems(query string) []widgets.SelectItem {
	q := strings.ToLower(strings.TrimSpace(query))
	includeHidden := strings.HasPrefix(q, ".")
	var items []widgets.SelectItem
	if s.fileDir != "" && (q == "" || strings.Contains("..", q)) {
		items = append(items, widgets.SelectItem{ID: "dir:..", Label: "../", Description: "parent directory"})
	}
	dirPath := s.fileAbsPath(s.fileDir)
	entries, truncated, err := filemention.ReadDirBudgeted(dirPath, filemention.MaxDirEntries)
	if err != nil {
		items = append(items, widgets.SelectItem{ID: "error", Label: "unreadable directory", Description: compactOneLine(err.Error(), 70)})
		return items
	}
	if truncated {
		items = append(items, widgets.SelectItem{ID: "truncated", Label: "…", Description: fmt.Sprintf("listing capped at %d entries", filemention.MaxDirEntries)})
	}
	var dirs, files []os.DirEntry
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !includeHidden {
			continue
		}
		if e.IsDir() {
			dirs = append(dirs, e)
		} else {
			files = append(files, e)
		}
	}
	add := func(list []os.DirEntry, isDir bool) {
		for _, e := range list {
			name := e.Name()
			if q != "" && !strings.Contains(strings.ToLower(name), q) {
				continue
			}
			if isDir {
				items = append(items, widgets.SelectItem{ID: "dir:" + name, Label: name + "/", Description: "directory"})
				continue
			}
			desc := "file"
			if info, err := e.Info(); err == nil {
				desc = humanFileSize(info.Size()) + " \u00b7 " + info.ModTime().Format("01-02 15:04")
			}
			items = append(items, widgets.SelectItem{ID: "file:" + name, Label: name, Description: desc})
		}
	}
	add(dirs, true)
	add(files, false)
	return items
}

// OpenFiles opens the workspace file browser. Enter opens directories or
// inserts the selected file's relative path into the composer.
func (s *Shell) OpenFiles() {
	s.openFiles(false)
}

// openMentionPicker opens the file browser in @-mention mode: selecting a
// file inserts an @relative/path token instead of a bare path.
func (s *Shell) openMentionPicker() {
	s.openFiles(true)
}

func (s *Shell) openFiles(mention bool) {
	if s.filesPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	root := strings.TrimSpace(s.info().WorkingDir)
	if root == "" {
		if wd, err := os.Getwd(); err == nil {
			root = wd
		}
	}
	if root == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "File browser unavailable: no working directory."}, true)
		return
	}
	if abs, err := filepath.Abs(root); err == nil {
		root = abs
	}
	s.fileRoot = root
	s.fileDir = ""
	s.fileMentionMode = mention
	p := s.openListPanel(listPanelConfig{
		ID:          "files.panel",
		Title:       s.fileTitle(),
		Placeholder: "Filter this directory\u2026",
		Width:       84,
		Items: func(q string) []widgets.SelectItem {
			return s.fileListItems(q)
		},
		DetailBuilder: func(pl *listPanelState, idx int) *core.Node {
			return s.fileDetailNode(pl)
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return s.trUI("directory") + ": " + s.fileDisplayDir()
			}
			switch {
			case strings.HasPrefix(item.ID, "dir:"):
				name := strings.TrimPrefix(item.ID, "dir:")
				if name == ".." {
					return s.trUI("parent directory")
				}
				return s.trUI("directory") + ": " + strings.TrimPrefix(s.fileDisplayDir(), "/") + "/" + name
			case strings.HasPrefix(item.ID, "file:"):
				name := strings.TrimPrefix(item.ID, "file:")
				rel := filepath.ToSlash(filepath.Join(s.fileDir, name))
				info, _ := os.Stat(filepath.Join(s.fileAbsPath(s.fileDir), name))
				if info != nil {
					return fmt.Sprintf("%s\n%s \u00b7 %s", rel, humanFileSize(info.Size()), info.ModTime().Format("2006-01-02 15:04"))
				}
				return rel
			}
			return item.Description
		},
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("empty directory") + " \u00b7 " + s.trUI("filter") + ": " + s.fileDisplayDir() + " \u00b7 " + s.trUI("backspace up") + " \u00b7 " + s.trUI("esc close")
			}
			return fmt.Sprintf("%d %s \u00b7 %s \u00b7 %s \u00b7 %s \u00b7 %s", n, s.trUI("entries"), s.fileDisplayDir(), s.trUI("enter open/insert"), s.trUI("backspace up"), s.trUI("esc close"))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.activateFileItem(pl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Up" },
				OnClick: func(pl *listPanelState) {
					if s.fileDir != "" {
						s.fileGoParent()
					}
				},
			},
			{
				Label: func(pl *listPanelState) string {
					if item, ok := pl.selected(); ok && strings.HasPrefix(item.ID, "dir:") {
						return "Open"
					}
					return "Insert path"
				},
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.activateFileItem(pl, item)
					}
				},
			},
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key == core.KeyBackspace && strings.TrimSpace(pl.query()) == "" && s.fileDir != "" {
				s.fileGoParent()
				return true
			}
			return false
		},
		OnClose: func() {
			s.filesPanel = nil
			s.fileMentionMode = false
			if s.composer != nil {
				s.app.Focus(s.composer.Node)
			}
		},
	})
	s.filesPanel = p
}

// sortToolInfos keeps tools ordered by name for stable display.
func sortToolInfos(list []ToolInfo) {
	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name)
	})
}

func (s *Shell) insertSkillPrompt(pl *listPanelState, item widgets.SelectItem) {
	prompt := fmt.Sprintf("Use the %q skill: ", item.ID)
	s.composer.SetValue(prompt)
	s.composer.Node.MarkDirty()
	s.app.Focus(s.composer.Node)
	pl.close()
	s.SetStatus("Inserted skill prompt: " + item.ID)
}

func (s *Shell) copyToolName(pl *listPanelState, item widgets.SelectItem) {
	if s.app.CopyText(item.ID) {
		s.toast("Copied tool name: "+item.ID, s.theme.Success)
	} else {
		s.toast("Tool: "+item.ID, s.theme.Success)
	}
	pl.close()
	s.SetStatus("Tool: " + item.ID)
}

func (s *Shell) activateFileItem(pl *listPanelState, item widgets.SelectItem) {
	switch {
	case strings.HasPrefix(item.ID, "dir:"):
		name := strings.TrimPrefix(item.ID, "dir:")
		if name == ".." {
			s.fileGoParent()
		} else {
			s.fileEnterDir(filepath.Join(s.fileDir, name))
		}
	case strings.HasPrefix(item.ID, "file:"):
		name := strings.TrimPrefix(item.ID, "file:")
		rel := filepath.ToSlash(filepath.Join(s.fileDir, name))
		if s.fileMentionMode {
			s.insertMentionToken(rel)
			pl.close()
			return
		}
		cur := strings.TrimSpace(s.composer.Value())
		if cur == "" {
			s.composer.SetValue(rel)
		} else {
			s.composer.SetValue(strings.TrimRight(cur, " \n") + " " + rel)
		}
		s.composer.Node.MarkDirty()
		s.app.Focus(s.composer.Node)
		pl.close()
		s.toast("Inserted path: "+rel, s.theme.Success)
		s.SetStatus("Inserted path: " + rel)
	}
}

func (s *Shell) insertMentionToken(rel string) {
	cur := strings.TrimSpace(s.composer.Value())
	token := "@" + rel + " "
	if cur == "" {
		s.composer.SetValue(token)
	} else {
		s.composer.SetValue(strings.TrimRight(cur, " \n") + " " + token)
	}
	s.composer.Node.MarkDirty()
	s.app.Focus(s.composer.Node)
	s.toast("Inserted mention: "+token, s.theme.Success)
	s.SetStatus("Inserted mention: " + token)
}
