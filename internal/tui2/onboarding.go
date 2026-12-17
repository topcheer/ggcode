package tui2

import (
	"fmt"
	"strings"

	"github.com/topcheer/go-opentui/widgets"
)

// OpenOnboarding shows a bounded first-run flow: model, permission mode and
// theme. Each step uses the existing pickers/settings paths; Finish closes.
func (s *Shell) OpenOnboarding() {
	if s.onboardPanel != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	mode := strings.ToUpper(strings.TrimSpace(s.info().Mode))
	if mode == "" {
		mode = "SUPERVISED"
	}
	modelDesc := s.trUI("Choose vendor, endpoint and model")
	for _, opt := range s.modelOptions {
		if s.isCurrentModel(opt) {
			if opt.KeyMissing {
				modelDesc = s.trUI("key missing")
			} else if opt.KeyStatus != "" {
				modelDesc = s.trUI(opt.KeyStatus)
			}
			break
		}
	}
	items := []widgets.SelectItem{
		{ID: "model", Label: s.trUI("Provider / model"), Description: modelDesc},
		{ID: "mode", Label: s.trUI("Permission mode"), Description: "Current: " + mode},
		{ID: "theme", Label: s.trUI("Theme"), Description: "Current: " + strings.TrimSpace(s.opts.ThemeName)},
		{ID: "skip", Label: s.trUI("Skip and explore"), Description: s.trUI("Close setup and start chatting")},
	}
	s.onboardPanel = s.openListPanel(listPanelConfig{
		ID:          "onboarding.panel",
		Title:       s.trUI("Welcome to ggcode"),
		ListTitle:   s.trUI("Setup"),
		Placeholder: s.trUI("Filter setup steps…"),
		Width:       92,
		Items: func(q string) []widgets.SelectItem {
			q = strings.ToLower(strings.TrimSpace(q))
			out := make([]widgets.SelectItem, 0, len(items))
			for _, item := range items {
				if q == "" || strings.Contains(strings.ToLower(item.Label+" "+item.Description), q) {
					out = append(out, item)
				}
			}
			return out
		},
		DetailMarkdown: func(pl *listPanelState, idx int) string {
			if idx < 0 || idx >= len(items) {
				return "Choose a step."
			}
			switch items[idx].ID {
			case "model":
				return "## Provider / model\n\nOpen the model picker to choose a vendor, endpoint and model. The selection is persisted by the existing model-switch path."
			case "mode":
				return "## Permission mode\n\nChoose **Supervised** for confirmations or **Bypass** for cruise mode. You can change this later with `/mode` or Shift+Tab."
			case "skip":
				return "## Skip and explore\n\nClose setup and start chatting. Reopen it any time with `/onboard`."
			default:
				return "## Theme\n\nOpen Settings to choose dark, light or high-contrast. The choice is persisted immediately."
			}
		},
		Hint: func(int) string { return s.trUI("model · mode · theme · finish") },
		OnSelect: func(pl *listPanelState, item widgets.SelectItem, _ int) {
			if item.ID == "skip" {
				pl.close()
			}
		},
		Actions: []listPanelAction{
			{
				Label:   func(*listPanelState) string { return s.trUI("Open model picker") },
				OnClick: func(pl *listPanelState) { pl.close(); s.OpenModelPicker() },
			},
			{
				Label: func(*listPanelState) string { return s.trUI("Supervised") },
				OnClick: func(pl *listPanelState) {
					if setter, ok := s.backend.(PermissionModeSetter); ok {
						if _, err := setter.SetPermissionMode("supervised"); err != nil {
							s.toast(err.Error(), s.theme.Danger)
							return
						}
						s.updateInfo()
					}
					pl.refresh(true)
				},
			},
			{
				Label: func(*listPanelState) string { return s.trUI("Bypass") },
				OnClick: func(pl *listPanelState) {
					if setter, ok := s.backend.(PermissionModeSetter); ok {
						if _, err := setter.SetPermissionMode("bypass"); err != nil {
							s.toast(err.Error(), s.theme.Danger)
							return
						}
						s.updateInfo()
					}
					pl.refresh(true)
				},
			},
			{
				Label:   func(*listPanelState) string { return s.trUI("Theme settings") },
				OnClick: func(pl *listPanelState) { pl.close(); s.OpenSettingsForm() },
			},
			{
				Label:   func(*listPanelState) string { return s.trUI("Finish") },
				OnClick: func(pl *listPanelState) { pl.close() },
			},
		},
		OnClose: func() { s.onboardPanel = nil },
	})
}

func (s *Shell) onboardingSummary() string {
	return fmt.Sprintf("mode=%s theme=%s", s.info().Mode, s.opts.ThemeName)
}
