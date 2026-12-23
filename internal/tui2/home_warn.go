package tui2

import (
	"strings"
	"sync/atomic"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// HomeWarnText returns the localized HOME-directory warning copy. It is kept
// in tui2 so the default frontend never needs the legacy Bubble Tea dialog.
// Every line is a catalog key (S3#57): zh and any later catalog come from the
// same table as the rest of the chrome instead of a second inline copy.
func homeWarnText(lang string) (title, message, continueLabel, exitLabel string) {
	// The dialog runs before a Shell exists, so the language is only a code
	// from the CLI/config; any zh* spelling selects the Chinese catalog.
	l := "en"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		l = "zh"
	}
	return trUILang(l, "⚠  You are in your HOME directory"),
		trUILang(l, "ggcode works best when launched inside a project directory.\nRunning in HOME may expose personal files and produce noisy results.\n\nPlease cd into your project folder and try again."),
		trUILang(l, "Continue anyway"),
		trUILang(l, "Exit — I'll cd into a project first")
}

type homeWarnResult struct {
	confirmed atomic.Bool
	done      atomic.Bool
}

func buildHomeWarnApp(lang string, screen tcell.Screen) (*opentui.App, *homeWarnResult) {
	title, message, continueLabel, exitLabel := homeWarnText(lang)
	app := opentui.New(opentui.Options{Screen: screen, Mouse: true, Title: "ggcode"})
	result := &homeWarnResult{}
	th := DefaultTheme()
	root := app.Root()
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Height = core.Percent(100)
	root.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: th.Bg})
	}

	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "home-warn",
		Title:       title,
		Width:       68,
		Style:       core.Style{Bg: th.Panel, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Warning},
	})
	dlg.Body.Style.Gap = 1
	msg := widgets.NewText("home-warn.message", widgets.TextOptions{
		Text:  message,
		Style: core.Style{Fg: th.Text},
		Wrap:  textutil.WrapWord,
	})
	dlg.Body.AddChild(msg.Node)

	finish := func(ok bool) {
		result.confirmed.Store(ok)
		result.done.Store(true)
		app.Quit()
	}
	sel := widgets.NewSelect("home-warn.options", widgets.SelectOptions{
		Items: []widgets.SelectItem{
			{ID: "continue", Label: "[c] " + continueLabel},
			{ID: "exit", Label: "[e] " + exitLabel},
		},
		Style:         core.Style{Fg: th.Text},
		SelectedStyle: core.Style{Fg: th.Success, Bold: true},
		Padding:       core.Symmetric(0, 1),
		OnSelect: func(item widgets.SelectItem, _ int) {
			finish(item.ID == "continue")
		},
	})
	dlg.Body.AddChild(sel.Node)
	root.AddChild(dlg.Root)

	km := app.Keymap()
	km.Bind("c", "home-warn.continue")
	km.Bind("e", "home-warn.exit")
	km.Bind("esc", "home-warn.exit")
	km.On("home-warn.continue", func() { finish(true) })
	km.On("home-warn.exit", func() { finish(false) })
	app.Focus(sel.Node)
	return app, result
}

// ConfirmHomeDir asks the user to confirm launching inside their HOME
// directory using the native opentui dialog instead of the legacy Bubble Tea
// frontend. It returns true on I/O errors to preserve the legacy fallback.
func ConfirmHomeDir(lang string) bool {
	app, result := buildHomeWarnApp(lang, nil)
	if err := app.Run(); err != nil {
		return true
	}
	return result.confirmed.Load()
}
