package tui2

import (
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// SpawnNewSessionID is the picker id of "a fresh session".
const SpawnNewSessionID = "__new__"

// SpawnSessionPickerOptions configures OpenSpawnSessionPicker: which role is
// being spawned, in which workspace, and that workspace's sessions.
type SpawnSessionPickerOptions struct {
	Role      string
	Workspace string
	Sessions  []SessionSummary
	// OnPick receives the chosen session id, or SpawnNewSessionID.
	OnPick func(sessionID string)
}

// OpenSpawnSessionPicker asks which session a new agent loads: the
// workspace's sessions with keyword search (title, preview, detail, id) and
// "New session" pinned on top. It is the spawn-time counterpart of the
// sessions sidebar and works from any screen (the panel is an overlay).
func (s *Shell) OpenSpawnSessionPicker(opts SpawnSessionPickerOptions) {
	if s.sessionsPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	if opts.OnPick == nil {
		return
	}
	pick := func(id string) {
		opts.OnPick(id)
	}
	p := s.openListPanel(listPanelConfig{
		ID:          "sessions.spawn",
		Title:       s.trf("New agent %s · load a session of %s", opts.Role, displayWorkspace(opts.Workspace)),
		Placeholder: s.trUI("Search sessions by keyword…"),
		Width:       82,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			items := []widgets.SelectItem{{ID: SpawnNewSessionID, Label: s.trUI("New session"), Description: s.trUI("start fresh")}}
			for _, sess := range opts.Sessions {
				hay := strings.ToLower(sess.ID + " " + sess.Title + " " + sess.Detail + " " + sess.Preview)
				if q != "" && !strings.Contains(hay, q) {
					continue
				}
				label := sess.Title
				if label == "" {
					label = sess.ID
				}
				desc := sess.Detail
				if len(sess.Tags) > 0 {
					desc = "#" + strings.Join(sess.Tags, " #") + " · " + desc
				}
				items = append(items, widgets.SelectItem{ID: sess.ID, Label: label, Description: desc})
			}
			return items
		},
		Detail: func(pl *listPanelState, idx int) string {
			item, ok := pl.selected()
			if !ok {
				return ""
			}
			if item.ID == SpawnNewSessionID {
				return "A fresh session in " + opts.Workspace
			}
			for _, sess := range opts.Sessions {
				if sess.ID != item.ID {
					continue
				}
				lines := []string{"title: " + sess.Title, "id: " + sess.ID}
				if strings.TrimSpace(sess.Preview) != "" {
					lines = append(lines, "preview: "+compactOneLine(sess.Preview, 120))
				}
				if sess.Detail != "" {
					lines = append(lines, "detail: "+sess.Detail)
				}
				return strings.Join(lines, "\n")
			}
			return ""
		},
		Hint: func(n int) string {
			return s.trf("%d sessions · enter select · esc cancel", len(opts.Sessions))
		},
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			pl.close()
			pick(item.ID)
		},
		OnClose: func() { s.sessionsPanel = nil },
	})
	s.sessionsPanel = p
}

// displayWorkspace shortens a workspace path for a title.
func displayWorkspace(ws string) string {
	ws = strings.TrimSpace(ws)
	if i := strings.LastIndex(ws, "/"); i >= 0 && i < len(ws)-1 && !strings.HasSuffix(ws, "/.") {
		return "…" + ws[i:]
	}
	return ws
}
