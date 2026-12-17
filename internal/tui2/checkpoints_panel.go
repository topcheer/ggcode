package tui2

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/widgets"
)

func (s *Shell) checkpointController() CheckpointController {
	if s.backend == nil {
		return nil
	}
	c, _ := s.backend.(CheckpointController)
	return c
}

// OpenCheckpoints opens the file checkpoint browser.
func (s *Shell) OpenCheckpoints() {
	if s.checkpointsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	ctrl := s.checkpointController()
	if ctrl == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Checkpoints are unavailable in this session."}, true)
		s.SetStatus("Checkpoints unavailable")
		return
	}
	s.checkpointsPanel = s.openListPanel(listPanelConfig{
		ID:          "checkpoints.panel",
		Title:       "File checkpoints",
		Placeholder: "Filter checkpoints by file, tool or run\u2026",
		Width:       86,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			list := ctrl.Checkpoints()
			items := make([]widgets.SelectItem, 0, len(list))
			for _, cp := range list {
				hay := strings.ToLower(cp.ID + " " + cp.Path + " " + cp.ToolCall + " " + cp.RunID + " " + cp.Intent)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				base := filepath.Base(cp.Path)
				when := ""
				if !cp.Timestamp.IsZero() {
					when = cp.Timestamp.Format("15:04:05")
				}
				descParts := []string{}
				if cp.ToolCall != "" {
					descParts = append(descParts, cp.ToolCall)
				}
				if when != "" {
					descParts = append(descParts, when)
				}
				if cp.RunID != "" {
					descParts = append(descParts, "run "+compactOneLine(cp.RunID, 12))
				}
				items = append(items, widgets.SelectItem{ID: cp.ID, Label: base, Description: strings.Join(descParts, " \u00b7 ")})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, cp := range ctrl.Checkpoints() {
				if cp.ID != item.ID {
					continue
				}
				lines := []string{"file: " + cp.Path}
				if cp.ToolCall != "" {
					lines = append(lines, "tool: "+cp.ToolCall)
				}
				if cp.Intent != "" {
					lines = append(lines, "intent: "+compactOneLine(cp.Intent, 140))
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			for _, cp := range ctrl.Checkpoints() {
				if cp.ID == item.ID {
					return s.checkpointDetailMarkdown(cp)
				}
			}
			return ""
		},
		Hint: func(n int) string {
			if n == 0 {
				return s.trUI("no checkpoints yet · esc close")
			}
			return fmt.Sprintf("%d checkpoints \u00b7 enter revert selected \u00b7 ctrl+z undo latest \u00b7 ctrl+y redo \u00b7 esc close", n)
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			s.revertCheckpointItem(pl, ctrl, item)
		},
		Actions: []listPanelAction{
			{
				Label: func(*listPanelState) string { return "Revert" },
				OnClick: func(pl *listPanelState) {
					if item, ok := pl.selected(); ok {
						s.revertCheckpointItem(pl, ctrl, item)
					}
				},
			},
			{
				Label: func(*listPanelState) string { return "Undo" },
				OnClick: func(pl *listPanelState) {
					if path, err := ctrl.UndoLastCheckpoint(); err != nil {
						s.toast("Undo failed: "+err.Error(), s.theme.Danger)
					} else {
						s.toast("Undid "+filepath.Base(path), s.theme.Success)
						s.SetStatus("Undid " + path)
					}
					pl.refresh(true)
				},
			},
			{
				Label: func(*listPanelState) string { return "Redo" },
				OnClick: func(pl *listPanelState) {
					if path, err := ctrl.RedoCheckpoint(); err != nil {
						s.toast("Redo failed: "+err.Error(), s.theme.Danger)
					} else {
						s.toast("Redid "+filepath.Base(path), s.theme.Success)
						s.SetStatus("Redid " + path)
					}
					pl.refresh(true)
				},
			},
		},
		OnKey: func(pl *listPanelState, ev *core.KeyEvent) bool {
			if ev.Key != core.KeyRune || ev.Mods&core.ModCtrl == 0 {
				return false
			}
			switch ev.Rune {
			case 'z', 'Z':
				path, err := ctrl.UndoLastCheckpoint()
				if err != nil {
					s.toast("Undo failed: "+err.Error(), s.theme.Danger)
					return true
				}
				s.toast("Undid "+filepath.Base(path), s.theme.Success)
				s.SetStatus("Undid " + path)
				pl.refresh(true)
				return true
			case 'y', 'Y':
				path, err := ctrl.RedoCheckpoint()
				if err != nil {
					s.toast("Redo failed: "+err.Error(), s.theme.Danger)
					return true
				}
				s.toast("Redid "+filepath.Base(path), s.theme.Success)
				s.SetStatus("Redid " + path)
				pl.refresh(true)
				return true
			}
			return false
		},
		OnClose: func() { s.checkpointsPanel = nil },
	})
}

// undoLastCheckpoint handles /undo.
func (s *Shell) undoLastCheckpoint() {
	ctrl := s.checkpointController()
	if ctrl == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Checkpoints are unavailable in this session."}, true)
		return
	}
	if s.running {
		s.toast("Run in progress · stop the run before undo", s.theme.Warning)
		return
	}
	if len(ctrl.Checkpoints()) == 0 {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Nothing to undo."}, true)
		s.SetStatus("Nothing to undo")
		s.toast("Nothing to undo", s.theme.Muted)
		return
	}
	path, err := ctrl.UndoLastCheckpoint()
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "nothing to undo") {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "Nothing to undo."}, true)
			s.SetStatus("Nothing to undo")
			s.toast("Nothing to undo", s.theme.Muted)
			return
		}
		s.appendEntry(&Entry{Kind: EntryError, Text: "Undo failed: " + err.Error()}, true)
		s.SetStatus("Undo failed")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Undid last checkpoint: " + path}, true)
	s.SetStatus("Undid " + path)
}

// undoCheckpointRun handles /undo-run.
func (s *Shell) undoCheckpointRun() {
	ctrl := s.checkpointController()
	if ctrl == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Checkpoints are unavailable in this session."}, true)
		return
	}
	if s.running {
		s.toast("Run in progress \u00b7 stop the run before undo", s.theme.Warning)
		return
	}
	files, err := ctrl.UndoCheckpointRun()
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Undo run failed: " + err.Error()}, true)
		s.SetStatus("Undo run failed")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Undid run changes in %d file(s): %s", len(files), strings.Join(files, ", "))}, true)
	s.SetStatus(fmt.Sprintf("Undid run (%d files)", len(files)))
}

// redoCheckpoint handles /redo.
func (s *Shell) redoCheckpoint() {
	ctrl := s.checkpointController()
	if ctrl == nil {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Checkpoints are unavailable in this session."}, true)
		return
	}
	if s.running {
		s.toast("Run in progress \u00b7 stop the run before redo", s.theme.Warning)
		return
	}
	path, err := ctrl.RedoCheckpoint()
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Redo failed: " + err.Error()}, true)
		s.SetStatus("Redo failed")
		return
	}
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Redid checkpoint: " + path}, true)
	s.SetStatus("Redid " + path)
}

func (s *Shell) revertCheckpointItem(pl *listPanelState, ctrl CheckpointController, item widgets.SelectItem) {
	files, err := ctrl.RevertCheckpoint(item.ID)
	if err != nil {
		s.toast("Revert failed: "+err.Error(), s.theme.Danger)
		return
	}
	label := item.Label
	if len(files) == 1 {
		label = filepath.Base(files[0])
	}
	s.toast("Reverted "+label, s.theme.Success)
	s.SetStatus("Reverted checkpoint " + item.Label)
	pl.refresh(true)
}
