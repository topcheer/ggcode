package tui2

import (
	"fmt"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// dialogAction is one full-width action row rendered inside a dialog body.
// The label is always shown in full; the description explains what the action
// does in plain language. This replaces cramped footer button rows where
// labels were truncated to "S..." and users could not tell buttons apart.
type dialogAction struct {
	Label   string
	Desc    string
	Style   core.Style
	Hover   core.Style
	OnClick func()
}

// addDialogActionList appends a vertical action list to parent. Buttons do not
// shrink, so their labels are never truncated; the description takes the
// remaining width and wraps. title is the list heading, already translated by
// the caller (the approval dialog passes s.trUI("Actions"), S3#57).
func addDialogActionList(parent *core.Node, id, title string, actions []dialogAction, th Theme) {
	if parent == nil || len(actions) == 0 {
		return
	}
	heading := widgets.NewText(id+".actions.title", widgets.TextOptions{
		Text:  title,
		Style: core.Style{Fg: th.Muted, Bold: true},
		Wrap:  textutil.NoWrap,
	})
	heading.Node.Style.Height = core.Px(1)
	heading.Node.Style.Margin = core.Insets{Top: 1}
	parent.AddChild(heading.Node)

	for i := range actions {
		a := actions[i]
		btn := widgets.NewButton(fmt.Sprintf("%s.action.%d", id, i), widgets.ButtonOptions{
			Label:   a.Label,
			Style:   a.Style,
			Hover:   a.Hover,
			Padding: core.Symmetric(0, 1),
			OnClick: a.OnClick,
		})
		btn.Node.Style.Width = core.Percent(100)
		btn.Node.Style.Height = core.Px(1)
		btn.Node.Style.FlexShrink = 0
		parent.AddChild(btn.Node)
	}
}
