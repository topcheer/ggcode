package tui2

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

// A prompt from another source (LAN chat, IM, cron, WebUI, tunnel) that lands
// while the human is typing must not take the composer over: the typed draft
// and the pasted images stay for the human's own submission, and only the
// external message's own images travel with it.
func TestSubmitExternalKeepsHumanDraftAndPastedImages(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	type turn struct {
		prompt  string
		content []provider.ContentBlock
	}
	turns := make(chan turn, 4)
	backend := &fakeBackend{}
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		turns <- turn{prompt: prompt, content: req.Content}
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "external-draft", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	humanImage := attachedImage{
		filename:    "pasted.png",
		placeholder: "[pasted image]",
		img:         ggimage.Image{Data: []byte("x"), MIME: "image/png"},
	}
	nextTurn := func(what string) turn {
		select {
		case got := <-turns:
			return got
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: the external turn never started", what)
			return turn{}
		}
	}
	imagesIn := func(blocks []provider.ContentBlock) int {
		n := 0
		for _, b := range blocks {
			if b.Type == "image" {
				n++
			}
		}
		return n
	}

	// Idle agent: the external prompt starts a turn right away, without the
	// human's pasted image; the draft and the image stay in the composer.
	uiEval(t, app, func() bool {
		sh.composer.SetValue("half typed")
		sh.pendingImages = []attachedImage{humanImage}
		return true
	})
	sh.SubmitExternalFrom("qq", "from im")
	if got := nextTurn("idle"); got.prompt != "from im" || len(got.content) != 0 {
		t.Fatalf("idle external turn = %+v, want the prompt alone (no human images)", got)
	}
	waitForUI(t, app, "draft restored while idle", func() bool { return sh.composer.Value() == "half typed" })
	if n := uiEval(t, app, func() int { return len(sh.pendingImages) }); n != 1 {
		t.Fatalf("pasted images after the external turn = %d, want 1 kept for the human", n)
	}
	if !uiEval(t, app, func() bool { return sh.composerPreview.Visible }) {
		t.Fatal("the pending-image preview must come back with the kept image")
	}
	waitForUI(t, app, "turn completes", func() bool { return !sh.running })

	// Running agent: the external prompt is queued, again without the human's
	// image, and the draft survives the queueing.
	uiEval(t, app, func() bool {
		sh.composer.SetValue("second draft")
		sh.pendingImages = []attachedImage{humanImage}
		sh.running = true
		return true
	})
	sh.SubmitExternal("[LAN Chat from peer]: status?")
	queued := uiEval(t, app, func() queuedPrompt {
		if len(sh.queued) != 1 {
			return queuedPrompt{}
		}
		q := sh.queued[0]
		sh.queued = nil
		sh.running = false
		return q
	})
	if queued.text != "[LAN Chat from peer]: status?" || len(queued.images) != 0 {
		t.Fatalf("queued external prompt = %+v, want the text with no human images", queued)
	}
	waitForUI(t, app, "draft restored while running", func() bool {
		return sh.composer.Value() == "second draft" && len(sh.pendingImages) == 1
	})

	// The external message's own images still travel with it, and only those.
	uiEval(t, app, func() bool {
		sh.composer.SetValue("third draft")
		sh.pendingImages = []attachedImage{humanImage}
		return true
	})
	if reason := sh.SubmitExternalContent("ggcode03", "what is this?", []provider.ContentBlock{
		provider.ImageBlock("image/png", testPNGBase64(t)),
	}); reason != "" {
		t.Fatalf("external image message was not accepted: %q", reason)
	}
	got := nextTurn("images")
	if got.prompt != "what is this?" || imagesIn(got.content) != 1 {
		t.Fatalf("external image turn = %+v, want the prompt with exactly its own image", got)
	}
	waitForUI(t, app, "draft restored after the image message", func() bool {
		return sh.composer.Value() == "third draft"
	})
	kept := uiEval(t, app, func() []attachedImage { return sh.pendingImages })
	if len(kept) != 1 || kept[0].filename != "pasted.png" {
		t.Fatalf("pending images after the external image message = %+v, want only the human's pasted image", kept)
	}
}

// /model opens while a turn is running (legacy parity: the legacy panel has no
// running gate), the switch goes through OnModelSwitch at once and the toast
// says when it applies; an approval landing on top closes the picker.
func TestOpenModelPickerDuringRun(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main", Mode: "auto"}}
	var mu sync.Mutex
	var calls []string
	sh := New(Options{
		App: app, SessionName: "model-run", Backend: backend,
		ModelOptions: []ModelOption{
			{Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main"},
			{Vendor: "openai", Endpoint: "main", Model: "model-b", VendorName: "OpenAI", EndpointName: "main"},
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			mu.Lock()
			calls = append(calls, vendor+"/"+endpoint+"/"+model)
			mu.Unlock()
			backend.mu.Lock()
			backend.info.Vendor, backend.info.Endpoint, backend.info.Model = vendor, endpoint, model
			backend.mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "model-a")

	uiEval(t, app, func() bool { sh.running = true; return true })
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitForUI(t, app, "picker opens during a run", func() bool {
		return sh.modelOpen && sh.modelIn != nil && app.Focused() == sh.modelIn.Node
	})
	if uiEval(t, app, func() bool { return sh.running }) != true {
		t.Fatal("the test must keep the turn in flight")
	}
	sim.InjectKeyBytes([]byte("model-b"))
	waitForUI(t, app, "filtered to model-b", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitNoText(t, app, sim, "Switch model")
	waitForUI(t, app, "switch applied mid-run", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(calls) == 1 && calls[0] == "openai/main/model-b" && backend.Info().Model == "model-b"
	})
	waitText(t, app, sim, "the next request")

	// An approval that lands while the picker is open takes the focus.
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitForUI(t, app, "picker reopens during the run", func() bool { return sh.modelOpen })
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-1", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval closes the picker", func() bool { return !sh.modelOpen && sh.approval != nil })
	uiEval(t, app, func() bool { sh.running = false; return true })
}

func TestKeepLastGoodUsage(t *testing.T) {
	good := []UsageInfo{{Vendor: "zhipu", Balance: "12.50", Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 25}}}}
	fail := []UsageInfo{{Vendor: "zhipu", Error: "boom"}}
	kept := keepLastGoodUsage(good, fail)
	if len(kept) != 1 || !kept[0].Stale || kept[0].Balance != "12.50" || kept[0].Error != "boom" || len(kept[0].Windows) != 1 {
		t.Fatalf("a failed probe must keep the last good values flagged stale: %+v", kept)
	}
	// The merge never mutates the good copy the shell keeps.
	if good[0].Stale || good[0].Error != "" {
		t.Fatalf("last good entry mutated: %+v", good[0])
	}
	if got := keepLastGoodUsage(good, []UsageInfo{{Vendor: "openai", Error: "boom"}}); got[0].Error != "boom" || got[0].Stale {
		t.Fatalf("a different vendor shows its failure: %+v", got)
	}
	if got := keepLastGoodUsage(nil, fail); got[0].Stale {
		t.Fatalf("no last good value shows the failure: %+v", got)
	}
	success := []UsageInfo{{Vendor: "zhipu", Balance: "42.00"}}
	if got := keepLastGoodUsage(good, success); got[0].Stale || got[0].Balance != "42.00" {
		t.Fatalf("a successful probe replaces the kept values: %+v", got)
	}
}

// One failed probe does not blank the balance and quota windows the human was
// looking at: the row keeps the last successful values, flagged "last known
// value", until a probe succeeds again. A vendor that never had a good value
// still shows "probe failed".
func TestSidebarUsageKeepsLastGoodValuesOnProbeFailure(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var calls atomic.Int32
	providerFn := func() []UsageInfo {
		switch calls.Add(1) {
		case 1:
			return []UsageInfo{{Vendor: "zhipu", Balance: "12.50", Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 25}}}}
		case 2, 3:
			return []UsageInfo{{Vendor: "zhipu", Error: "boom"}}
		case 4:
			return []UsageInfo{{Vendor: "zhipu", Balance: "42.00", Windows: []UsageWindowInfo{{Label: "5h", UsedPercent: 60}}}}
		default:
			return []UsageInfo{{Vendor: "openai", Error: "unauthorized"}}
		}
	}
	sh := New(Options{App: app, SessionName: "usage-stale", Backend: &fakeBackend{}, UsageProvider: providerFn})
	startRun(t, app)
	uiEval(t, app, func() bool { sh.startSidebarUsage(); return true })
	t.Cleanup(func() { uiEval(t, app, func() bool { sh.stopSidebarUsage(); return true }) })
	waitText(t, app, sim, "12.50")
	waitForUI(t, app, "first probe landed", func() bool { return len(sh.sidebarUsage) == 1 && sh.sidebarUsage[0].Balance == "12.50" })

	refreshed := func(what string) {
		t.Helper()
		uiEval(t, app, func() bool { sh.refreshSidebarUsage(); return true })
		waitForUI(t, app, what, func() bool { return !sh.sidebarUsageInflight })
	}
	refreshed("second probe landed")
	waitForUI(t, app, "failed probe keeps the last good values", func() bool {
		return len(sh.sidebarUsage) == 1 && sh.sidebarUsage[0].Stale && sh.sidebarUsage[0].Balance == "12.50" && sh.sidebarUsage[0].Error == "boom"
	})
	rows := uiEval(t, app, func() []sidebarDashRow { return sh.sidebarDashboardRows() })
	if findSidebarDashRow(rows, "probe failed") >= 0 {
		t.Fatalf("a stale row must not say probe failed: %v", rows)
	}
	if findSidebarDashRow(rows, "balance") < 0 || findSidebarDashRow(rows, "5h") < 0 || findSidebarDashRow(rows, "last known value") < 0 {
		t.Fatalf("stale row must keep balance + window + the last-known marker: %v", rows)
	}
	// A second consecutive failure still shows the first good values.
	refreshed("third probe landed")
	waitForUI(t, app, "second failure keeps the values too", func() bool {
		return sh.sidebarUsage[0].Stale && sh.sidebarUsage[0].Balance == "12.50" && sh.sidebarUsage[0].Error == "boom"
	})
	// Success replaces them and clears the flag.
	refreshed("fourth probe landed")
	waitText(t, app, sim, "42.00")
	waitForUI(t, app, "success clears the stale flag", func() bool {
		return !sh.sidebarUsage[0].Stale && sh.sidebarUsage[0].Error == "" && sh.sidebarUsage[0].Balance == "42.00"
	})
	// A vendor that never had a good value shows the failure as before.
	refreshed("fifth probe landed")
	waitForUI(t, app, "unknown vendor shows the failure", func() bool {
		return sh.sidebarUsage[0].Vendor == "openai" && !sh.sidebarUsage[0].Stale && sh.sidebarUsage[0].Error == "unauthorized"
	})
	rows = uiEval(t, app, func() []sidebarDashRow { return sh.sidebarDashboardRows() })
	if findSidebarDashRow(rows, "probe failed") < 0 {
		t.Fatalf("a vendor without last good values must say probe failed: %v", rows)
	}
}

// The stale marker is localized like the other rows.
func TestSidebarUsageStaleMarkerLocalized(t *testing.T) {
	app := opentui.New(opentui.Options{})
	sh := New(Options{App: app, SessionName: "usage-zh", Language: "zh"})
	sh.sidebarUsage = []UsageInfo{{Vendor: "zhipu", Balance: "12.50", Error: "boom", Stale: true}}
	rows := sh.sidebarDashboardRows()
	if findSidebarDashRow(rows, "上次成功值") < 0 || findSidebarDashRow(rows, "探测失败") >= 0 {
		t.Fatalf("stale marker not localized or failure shown: %v", rows)
	}
}

// A slash command's own put-back wins over the draft restore: an external
// "/edit" leaves the last prompt in the composer, not the half-typed draft.
func TestSubmitExternalEditPutBackWins(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "external-edit", Backend: &fakeBackend{}})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	uiEval(t, app, func() bool {
		sh.lastPrompt = "the last prompt"
		sh.composer.SetValue("half typed")
		return true
	})
	sh.SubmitExternal("/edit")
	waitForUI(t, app, "/edit put the last prompt back", func() bool {
		return sh.composer.Value() == "the last prompt"
	})
}

// An external command that switches the session (/new through the WebUI
// command bridge) must not write the old session's draft or images under the
// new one; the old session keeps its draft.
func TestSubmitExternalSessionSwitchKeepsOldSessionDraft(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "external-switch", Backend: &fakeBackend{}, DraftsDir: t.TempDir()})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	before := uiEval(t, app, func() string {
		sh.composer.SetValue("old draft")
		sh.onComposerChange("old draft")
		sh.pendingImages = []attachedImage{{
			filename: "pasted.png", placeholder: "[pasted image]",
			img: ggimage.Image{Data: []byte("x"), MIME: "image/png"},
		}}
		return sh.activeSess
	})
	// The external message carries an image too: a switching command's images
	// belong to that command, not to the session it switched to.
	sh.SubmitExternalContent("", "/new", []provider.ContentBlock{provider.ImageBlock("image/png", testPNGBase64(t))})
	waitForUI(t, app, "session switched", func() bool { return sh.activeSess != before })
	type composerState struct {
		text   string
		images int
	}
	got := uiEval(t, app, func() composerState { return composerState{sh.composer.Value(), len(sh.pendingImages)} })
	if got.text != "" || got.images != 0 {
		t.Fatalf("new session composer = %q with %d images, want empty", got.text, got.images)
	}
	if draft := uiEval(t, app, func() string { return sh.loadSessionDraft(before) }); draft != "old draft" {
		t.Fatalf("the old session's stored draft = %q, want the typed draft kept with its session", draft)
	}
}

// The mid-run switch toast is localized as a whole (the zh toast must not mix
// an English "Switched model to" with a zh suffix): reverting trUI on either
// fragment leaves the package green unless the rendered zh text is pinned.
func TestModelSwitchDuringRunToastLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{Model: "model-a", Vendor: "openai", Endpoint: "main", Mode: "auto"}}
	sh := New(Options{
		App: app, SessionName: "model-run-zh", Backend: backend, Language: "zh",
		ModelOptions: []ModelOption{
			{Vendor: "openai", Endpoint: "main", Model: "model-a", VendorName: "OpenAI", EndpointName: "main"},
			{Vendor: "openai", Endpoint: "main", Model: "model-b", VendorName: "OpenAI", EndpointName: "main"},
		},
		OnModelSwitch: func(vendor, endpoint, model string) error {
			backend.mu.Lock()
			backend.info.Vendor, backend.info.Endpoint, backend.info.Model = vendor, endpoint, model
			backend.mu.Unlock()
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "model-a")
	uiEval(t, app, func() bool { sh.running = true; return true })
	sim.InjectKey(tcell.KeyRune, 'm', tcell.ModAlt)
	waitForUI(t, app, "picker opens during a run", func() bool {
		return sh.modelOpen && sh.modelIn != nil && app.Focused() == sh.modelIn.Node
	})
	sim.InjectKeyBytes([]byte("model-b"))
	waitForUI(t, app, "filtered to model-b", func() bool { return len(sh.modelHits) == 1 })
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "switch applied mid-run", func() bool { return backend.Info().Model == "model-b" })
	// The simulation screen renders each CJK glyph double-wide with a space in
	// between, so the text is compared with the spaces removed (home_warn_test).
	waitForUI(t, app, "zh toast", func() bool {
		text := strings.ReplaceAll(screenText(sim), " ", "")
		return strings.Contains(text, "模型已切换为") && strings.Contains(text, "自下一次请求起生效")
	})
	uiEval(t, app, func() bool { sh.running = false; return true })
}
