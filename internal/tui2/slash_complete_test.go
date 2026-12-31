package tui2

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestSlashCompletionTabAndArrows(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "complete", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	// Partial command shows one suggestion; Tab completes with a trailing space.
	sim.InjectKeyBytes([]byte("/he"))
	waitForUI(t, app, "one slash suggestion for /he", func() bool {
		return sh.slashBar != nil && sh.slashBar.Node.Visible && len(sh.slashList) == 1 &&
			sh.slashList[0].name == "/help"
	})
	text := waitText(t, app, sim, "▸ /help")
	if !strings.Contains(text, "tab complete") {
		t.Fatalf("slash bar missing completion hint:\n%s", text)
	}
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab completes /help and hides bar", func() bool {
		return sh.composer.Value() == "/help " && sh.slashBar != nil && !sh.slashBar.Node.Visible
	})
	waitForUI(t, app, "focus remains on composer after Tab", func() bool {
		return app.Focused() == sh.composer.Node
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "completed slash command executes", func() bool { return sh.helpOpen })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "help closed", func() bool { return !sh.helpOpen })
	waitForUI(t, app, "composer focused again", func() bool {
		return app.Focused() == sh.composer.Node
	})

	// A bare "/" lists all commands; arrows move the highlighted suggestion.
	sim.InjectKeyBytes([]byte("/"))
	waitForUI(t, app, "all slash suggestions shown", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == len(slashCommandSpecs)
	})
	waitText(t, app, sim, "/help")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down selects /new", func() bool {
		return sh.slashIdx == 1 && sh.slashList[sh.slashIdx].name == "/new"
	})
	waitText(t, app, sim, "▸ /new")
	sim.InjectKey(tcell.KeyUp, 0, 0)
	waitForUI(t, app, "up returns to /help", func() bool { return sh.slashIdx == 0 })
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down selects /new again", func() bool { return sh.slashIdx == 1 })
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab completes selected /new", func() bool {
		return sh.composer.Value() == "/new " && !sh.slashBar.Node.Visible
	})

	// Clear the composer with Ctrl+U; suggestions hide for arguments/text.
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	waitForUI(t, app, "composer cleared", func() bool { return sh.composer.Value() == "" })
	sim.InjectKeyBytes([]byte("/m"))
	waitForUI(t, app, "/m matches model, mode, mcp, mem, memory and memstat", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 6
	})
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down selects /mode", func() bool {
		return sh.slashList[sh.slashIdx].name == "/mode"
	})
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab completes /mode with space", func() bool {
		return sh.composer.Value() == "/mode " && !sh.slashBar.Node.Visible
	})
	// Exact matches are preferred over other prefix matches (/mode vs /model).
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	waitForUI(t, app, "composer cleared before exact test", func() bool { return sh.composer.Value() == "" })
	sim.InjectKeyBytes([]byte("/mode"))
	waitForUI(t, app, "exact /mode selected over /model", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 2 &&
			sh.slashList[sh.slashIdx].name == "/mode"
	})
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "exact match completes directly", func() bool {
		return sh.composer.Value() == "/mode " && !sh.slashBar.Node.Visible
	})

	// Esc clears the draft as well as hiding suggestions.
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	waitForUI(t, app, "composer cleared before esc test", func() bool { return sh.composer.Value() == "" })
	sim.InjectKeyBytes([]byte("/he"))
	waitForUI(t, app, "suggestion visible before esc", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 1
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "esc hides suggestions and clears text", func() bool {
		return !sh.slashBar.Node.Visible && sh.composer.Value() == ""
	})
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	waitForUI(t, app, "composer cleared after esc test", func() bool { return sh.composer.Value() == "" })
	sim.InjectKeyBytes([]byte("/mod"))
	waitForUI(t, app, "suggestion visible for /mod", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 2
	})
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForUI(t, app, "down highlights /mode", func() bool {
		return sh.slashList[sh.slashIdx].name == "/mode"
	})
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "completed /mode for argument test", func() bool {
		return sh.composer.Value() == "/mode " && !sh.slashBar.Node.Visible
	})
	// Adding an argument keeps suggestions hidden.
	sim.InjectKeyBytes([]byte("bypass"))
	waitForUI(t, app, "argument keeps suggestions hidden", func() bool {
		return !sh.slashBar.Node.Visible && sh.composer.Value() == "/mode bypass"
	})
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	waitForUI(t, app, "composer cleared again", func() bool { return sh.composer.Value() == "" })
	sim.InjectKeyBytes([]byte("hello"))
	waitForUI(t, app, "normal text has no suggestions", func() bool { return !sh.slashBar.Node.Visible })
	sim.InjectKey(tcell.KeyCtrlJ, 0, 0)
	sim.InjectKeyBytes([]byte("/more"))
	waitForUI(t, app, "multiline slash text has no suggestions", func() bool {
		return !sh.slashBar.Node.Visible
	})
}

func TestPaletteExposesEditRetryAndScrollCommands(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "palette", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	openPaletteCommand(t, sim, app, "edit last prompt")
	waitText(t, app, sim, "Nothing to edit yet.")
	waitForUI(t, app, "composer focused after palette edit", func() bool {
		return app.Focused() == sh.composer.Node
	})

	openPaletteCommand(t, sim, app, "retry last prompt")
	waitText(t, app, sim, "Nothing to retry yet.")
	waitForUI(t, app, "composer focused after palette retry", func() bool {
		return app.Focused() == sh.composer.Node
	})

	for _, title := range []string{"Scroll transcript to top", "Scroll transcript to bottom"} {
		sim.InjectKey(tcell.KeyCtrlP, 0, 0)
		waitText(t, app, sim, "Commands")
		sim.InjectKeyBytes([]byte(strings.ToLower(title)))
		waitText(t, app, sim, title)
		sim.InjectKey(tcell.KeyEsc, 0, 0)
		waitNoText(t, app, sim, "Commands")
		waitForUI(t, app, "composer focused after palette "+title, func() bool {
			return app.Focused() == sh.composer.Node
		})
	}
}

// TestSlashArgCompletion: a host's argument completer (the fleet registers
// one for /agent) offers its words after "/agent ": subcommands, then flags
// or names for the chosen one; Tab applies the whole line. A command
// without a completer keeps the old rule: a space hides the bar.
func TestSlashArgCompletion(t *testing.T) {
	sim := newSim(t, 100, 28)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "args", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	sh.SetSlashArgCompleter("agent", func(args []string, partial string) []SlashSuggestion {
		switch {
		case len(args) == 0:
			return []SlashSuggestion{{"spawn", "new agent"}, {"close", "close an agent"}, {"list", "the roster"}}
		case args[0] == "close":
			return []SlashSuggestion{{"alice", "developer"}, {"bob", "tester"}}
		case args[0] == "spawn" && strings.HasPrefix(partial, "-"):
			return []SlashSuggestion{{"--model", "model to use"}, {"--workspace", "working directory"}}
		}
		return nil
	})

	// typeIn clears the composer, injects the keys and waits until it holds
	// exactly text (key events are queued; a SetValue right after them
	// would race, and so would the next step).
	typeIn := func(text string) {
		clearComposer(t, app, sh)
		sim.InjectKeyBytes([]byte(text))
		waitForUI(t, app, "typed "+text, func() bool { return sh.composer.Value() == text })
	}
	typeIn("/agent ")
	waitForUI(t, app, "subcommands offered after /agent", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 3 && sh.slashList[0].name == "/agent spawn"
	})
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab applies the whole line", func() bool {
		return sh.composer.Value() == "/agent spawn "
	})
	typeIn("/agent spawn --")
	waitForUI(t, app, "flags offered after --", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 2 && sh.slashList[0].name == "/agent spawn --model"
	})
	typeIn("/agent spawn --wo")
	waitForUI(t, app, "the partial word narrows the list", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 1 && sh.slashList[0].name == "/agent spawn --workspace"
	})
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab applies the flag", func() bool {
		return sh.composer.Value() == "/agent spawn --workspace "
	})
	// A free word (the new agent's name) offers nothing and hides the bar.
	waitForUI(t, app, "no suggestion for a free name", func() bool { return !sh.slashBar.Node.Visible })

	// Agent names after "/agent close ".
	typeIn("/agent close ")
	waitForUI(t, app, "agent names offered after close", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 2 && sh.slashList[1].name == "/agent close bob"
	})
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyTab, 0, 0)
	waitForUI(t, app, "Tab applies the selected name", func() bool {
		return sh.composer.Value() == "/agent close bob "
	})

	// A command without a completer: a space hides the bar as before.
	typeIn("/unknowncmd ")
	waitForUI(t, app, "no argument completion without a completer", func() bool { return !sh.slashBar.Node.Visible })
	// Case-insensitive command match.
	typeIn("/AGENT ")
	waitForUI(t, app, "the command matches case-insensitively", func() bool {
		return sh.slashBar.Node.Visible && len(sh.slashList) == 3
	})
}

// clearComposer empties the composer and waits for the app to apply it
// (SetValue runs on the app goroutine; typing right after it would race).
func clearComposer(t *testing.T, app *opentui.App, sh *Shell) {
	t.Helper()
	sh.composer.SetValue("")
	waitForUI(t, app, "composer cleared", func() bool { return sh.composer.Value() == "" })
}
