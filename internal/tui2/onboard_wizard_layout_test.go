package tui2

import (
	"strconv"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// wizardFrame is one rendered wizard frame: the laid-out bounds of the step
// card, its subtitle and its hint row, plus the screen rows they were drawn
// to. Everything is captured inside one UI callback after a synchronous
// render, so bounds and cells come from the same frame.
type wizardFrame struct {
	card     core.Rect
	subtitle core.Rect
	summary  core.Rect
	hint     core.Rect
	hintText string
	rows     []string
}

func (f wizardFrame) row(y int) string {
	if y < 0 || y >= len(f.rows) {
		return ""
	}
	return f.rows[y]
}

// captureWizardFrame lays the current tree out and draws it synchronously -
// a step's push() rebuilds the tree and only schedules the draw - then reads
// the node bounds and the screen together.
func captureWizardFrame(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w *onboardWizard) wizardFrame {
	t.Helper()
	return uiEval(t, app, func() wizardFrame {
		app.RenderFrame()
		rect := func(id string) core.Rect {
			if n := findNode(app.Root(), id); n != nil {
				return n.Bounds
			}
			return core.Rect{}
		}
		return wizardFrame{
			card:     rect("onboard.card"),
			subtitle: rect("onboard.subtitle"),
			summary:  rect("onboard.summary"),
			hint:     rect("onboard.hint"),
			hintText: w.hint(),
			rows:     strings.Split(screenText(sim), "\n"),
		}
	})
}

// waitStep waits until the wizard is on step. The step's own title is not
// waited for on screen: in ja / ko the sim reports the trailing cell of a
// wide glyph with the previous frame's content, so the title row is not
// byte-comparable; captureWizardFrame renders the frame the assertions read.
func waitStep(t *testing.T, app *opentui.App, w *onboardWizard, step owStep) {
	t.Helper()
	waitForUI(t, app, "wizard step "+strconv.Itoa(int(step)), func() bool { return w.step == step })
}

// pickLanguage moves the language picker onto lang and confirms it.
func pickLanguage(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w *onboardWizard, lang string) {
	t.Helper()
	waitText(t, app, sim, "Choose language")
	idx := 0
	for i, l := range onboardLanguages {
		if l.code == lang {
			idx = i
		}
	}
	moveDown(sim, idx)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitStep(t, app, w, owVendor)
}

// walkToAPIKeyStep runs the preset flow from the language step to the API-key
// step with the wizard copy in lang.
func walkToAPIKeyStep(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w *onboardWizard, lang string) {
	t.Helper()
	pickLanguage(t, app, sim, w, lang)
	moveDown(sim, firstPresetWithDefaultModel())
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitStep(t, app, w, owEndpoint)
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitStep(t, app, w, owAPIKey)
}

// hintTokens are the hint's ASCII words ("Enter", "Esc", "enter", "next"):
// the cells they occupy are never the trailing cell of a wide glyph, so the
// hint row is found by them whatever the sim leaves in those cells.
func hintTokens(hint string) []string {
	var tokens []string
	for _, f := range strings.Fields(hint) {
		ascii := len(f) >= 3
		for _, r := range f {
			if r < 0x21 || r > 0x7e {
				ascii = false
			}
		}
		if ascii {
			tokens = append(tokens, f)
		}
	}
	return tokens
}

// intactBottomBorder reports whether row is the card's bottom border and
// nothing else: the corner glyphs at the card's edges and a rule between
// them. The sim writes one rune per cell, so rune indexes are columns.
func intactBottomBorder(row string, card core.Rect) bool {
	cells := []rune(row)
	if len(cells) < card.Right() || card.W < 2 {
		return false
	}
	if cells[card.X] != '╰' || cells[card.Right()-1] != '╯' {
		return false
	}
	for x := card.X + 1; x < card.Right()-1; x++ {
		if cells[x] != '─' {
			return false
		}
	}
	return true
}

// assertHintInsideCard checks the N4 invariants on a frame: the hint row
// starts strictly below the subtitle's last row, ends strictly above the
// card's bottom border row, renders on the hint node's row, and the bottom
// border row is intact with no hint text on it.
func assertHintInsideCard(t *testing.T, f wizardFrame, label string) {
	t.Helper()
	if f.card.Empty() || f.subtitle.Empty() || f.hint.Empty() {
		t.Fatalf("%s: card %v subtitle %v hint %v: nodes missing from the frame", label, f.card, f.subtitle, f.hint)
	}
	if f.hint.Y < f.subtitle.Bottom() {
		t.Errorf("%s: hint row %d is not below the subtitle (rows %d..%d)", label, f.hint.Y, f.subtitle.Y, f.subtitle.Bottom()-1)
	}
	if f.hint.Bottom() > f.card.Bottom()-1 {
		t.Errorf("%s: hint rows %d..%d reach the card's bottom border row %d", label, f.hint.Y, f.hint.Bottom()-1, f.card.Bottom()-1)
	}
	tokens := hintTokens(f.hintText)
	if len(tokens) < 2 {
		t.Fatalf("%s: the hint %q has fewer than two ASCII words to find its row by", label, f.hintText)
	}
	row := f.row(f.hint.Y)
	border := f.row(f.card.Bottom() - 1)
	for _, tok := range tokens {
		if !strings.Contains(row, tok) {
			t.Errorf("%s: hint row %d lacks %q: %q", label, f.hint.Y, tok, row)
		}
		if strings.Contains(border, tok) {
			t.Errorf("%s: the hint text %q is drawn on the bottom border row %d: %q", label, tok, f.card.Bottom()-1, border)
		}
	}
	if !intactBottomBorder(border, f.card) {
		t.Errorf("%s: bottom border row %d is not intact: %q", label, f.card.Bottom()-1, border)
	}
}

// TestOnboardWizardHintStaysInsideCardWhenSubtitleWraps (L2b F1 N4): when a
// step subtitle wraps to two or more lines, the hint row must sit strictly
// inside the card, above an intact bottom border. The card used to carry
// Width 84 and MaxWidth 96%: go-opentui measured the children at 80 columns
// (84 minus the 2 + 2 padding; the border is not part of the layout) and
// clamped the card to 72 afterwards, so a subtitle that fit 80 but wrapped
// at 68 (the en API-key prompt, exactly 80 columns by uniseg.StringWidth, and
// the ko one, 71; the ja one is 88 and wrapped at both widths) drew a line the card had not
// reserved and the hint landed on the bottom border.
// The card's width is now the clamped value up front (cardWidth). The tests
// run at the size the sim really has once the app has initialised it
// (80x25), where the API-key subtitle wraps in both languages. Mutation:
// Width back to Px(84) -> both RED.
func TestOnboardWizardHintStaysInsideCardWhenSubtitleWraps(t *testing.T) {
	for _, lang := range []string{"en", "ja"} {
		t.Run(lang, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Language = "en"
			sim := newSim(t, 100, 36)
			app, w := newOnboardWizard(cfg, sim)
			startRun(t, app)
			walkToAPIKeyStep(t, app, sim, w, lang)
			f := captureWizardFrame(t, app, sim, w)
			if f.subtitle.H < 2 {
				t.Fatalf("%s: the API-key subtitle is %d line(s) at %d columns; the pin needs a wrapped subtitle", lang, f.subtitle.H, f.subtitle.W)
			}
			assertHintInsideCard(t, f, lang+" API-key step")
		})
	}
}

// resizeWizard resizes the simulation the way a terminal resize reaches the
// app (resizeSim: SetSize plus the resize event the hook reads the width
// from) and waits for the step card to be cardW columns wide.
func resizeWizard(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, w, h, cardW int) {
	t.Helper()
	resizeSim(t, sim, w, h)
	waitForUI(t, app, "card "+strconv.Itoa(cardW)+" columns wide", func() bool {
		n := findNode(app.Root(), "onboard.card")
		return n != nil && n.Bounds.W == cardW
	})
}

// TestOnboardWizardCardWidthFollowsTerminalResize: the card width comes from
// the terminal (cardWidth) and the OnResize hook re-renders, so after a
// resize the subtitle is measured at the width it is drawn at. At 100
// columns the en API-key prompt fits one line; at 64 it wraps to two; the
// hint stays inside the card both times. Mutation: Width back to Px(84) ->
// the 100-column frame still passes (84 fits, nothing is clamped) and the
// 64-column frame is RED (the clamp to 57 lands after the measure).
func TestOnboardWizardCardWidthFollowsTerminalResize(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Language = "en"
	sim := newSim(t, 100, 36)
	app, w := newOnboardWizard(cfg, sim)
	startRun(t, app)
	walkToAPIKeyStep(t, app, sim, w, "en")

	resizeWizard(t, app, sim, 100, 40, 84)
	wide := captureWizardFrame(t, app, sim, w)
	if wide.subtitle.H != 1 {
		t.Errorf("at 100 columns the API-key subtitle is %d lines, want 1 (card %d wide)", wide.subtitle.H, wide.card.W)
	}
	assertHintInsideCard(t, wide, "100 columns")

	resizeWizard(t, app, sim, 64, 30, 57)
	narrow := captureWizardFrame(t, app, sim, w)
	if narrow.subtitle.H < 2 {
		t.Fatalf("at 64 columns the API-key subtitle is %d lines (card %d wide), want a wrapped subtitle", narrow.subtitle.H, narrow.card.W)
	}
	assertHintInsideCard(t, narrow, "64 columns")
}

// TestOnboardCardWidth pins onboardCardWidth's table: 96% of the root's inner
// width on a terminal narrower than the design width (80 -> 72 and 64 -> 57,
// the sizes the resize pin renders at), the design width on one that fits it
// (100 -> 84, not 92), and the design width when the width is not known yet -
// 0 or negative, before the first resize report or from an App.Size that has
// nothing to say - so the first frame never gets a 1-column card. Mutation:
// the `screenW <= 0` branch returning 1 -> the two unknown-width rows RED;
// dropping the design-width cap -> the 100-column row RED.
func TestOnboardCardWidth(t *testing.T) {
	for _, tc := range []struct {
		name    string
		screenW int
		want    int
	}{
		{"unknown width, zero", 0, 84},
		{"unknown width, negative", -5, 84},
		{"80-column terminal", 80, 72},
		{"64-column terminal", 64, 57},
		{"100-column terminal", 100, 84},
	} {
		if got := onboardCardWidth(tc.screenW); got != tc.want {
			t.Errorf("%s: onboardCardWidth(%d) = %d, want %d", tc.name, tc.screenW, got, tc.want)
		}
	}
}
