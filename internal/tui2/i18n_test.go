package tui2

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestLanguageSwitchTranslatesPanelChrome(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "i18n", Backend: &fakeBackend{}, Language: "zh",
		PluginProvider: func() []PluginInfo { return nil },
	})
	startRun(t, app)

	typeAndEnter(sim, "/help")
	waitForUI(t, app, "help opens", func() bool { return sh.helpDLG != nil })
	if got := sh.helpDLG.Title.Value; got != "帮助与快捷键" {
		t.Fatalf("zh help title = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "help closes", func() bool { return !sh.helpOpen })

	typeAndEnter(sim, "/plugins")
	waitForUI(t, app, "plugins opens", func() bool { return sh.pluginsPanel != nil })
	if got := sh.pluginsPanel.cfg.Title; got != "插件" {
		t.Fatalf("zh plugins title = %q", got)
	}
	if got := sh.pluginsPanel.cfg.Placeholder; got != "按名称或工具过滤插件…" {
		t.Fatalf("zh plugins placeholder = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "plugins closes", func() bool { return sh.pluginsPanel == nil })

	typeAndEnter(sim, "/onboard")
	waitForUI(t, app, "onboarding opens", func() bool { return sh.onboardPanel != nil })
	if got := sh.onboardPanel.cfg.Title; got != "欢迎使用 ggcode" {
		t.Fatalf("zh onboarding title = %q", got)
	}
	if got := sh.onboardPanel.cfg.ListTitle; got != "初始设置" {
		t.Fatalf("zh onboarding list title = %q", got)
	}
	items := sh.onboardPanel.cfg.Items("")
	if len(items) == 0 || items[0].Label != "服务商 / 模型" {
		t.Fatalf("zh onboarding items = %#v", items)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "onboarding closes", func() bool { return sh.onboardPanel == nil })

	uiEval(t, app, func() bool { sh.SetLanguage("en"); return true })
	typeAndEnter(sim, "/help")
	waitForUI(t, app, "english help opens", func() bool { return sh.helpDLG != nil })
	if got := sh.helpDLG.Title.Value; got != "Help & shortcuts" {
		t.Fatalf("english help title = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "english help closes", func() bool { return !sh.helpOpen })

	typeAndEnter(sim, "/plugins")
	waitForUI(t, app, "english plugins opens", func() bool { return sh.pluginsPanel != nil })
	if got := sh.pluginsPanel.cfg.Title; got != "Plugins" {
		t.Fatalf("english plugins title = %q", got)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "english plugins closes", func() bool { return sh.pluginsPanel == nil })
}
