package tool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// BrowserViewer receives a live mirror of the tab the agent is driving with
// the browser tool. The desktop Preview panel is the reference consumer
// (docs/design/desktop-preview-panel.md): frames are relayed to an MJPEG
// stream, Navigated feeds the read-only URL bar, Closed explains a frozen
// last frame. Frame is delivered from a per-binding frame goroutine while
// Active/Navigated/Closed come from the viewer's follow goroutine, so
// implementations must be safe for concurrent use and must never block
// in Frame (drop frames instead).
type BrowserViewer interface {
	// Frame delivers one JPEG screencast frame of the viewed tab.
	Frame(jpeg []byte)
	// Navigated reports the viewed tab's current URL (once on bind, then
	// on change).
	Navigated(url string)
	// Active reports which profile/session is being mirrored; profile ""
	// means nothing is mirrored (waiting for the agent's first action).
	Active(profile, session string)
	// Closed reports that the mirrored browser went away (idle reaped,
	// closed by the agent, crashed). The viewer keeps following: the next
	// browser action binds a fresh tab.
	Closed(reason string)
	// Annotate marks where the agent is about to act, in CSS pixels of the
	// page viewport (VW x VH), so the panel can draw a ripple at the spot.
	// Best effort: an unresolvable selector reports the viewport centre.
	Annotate(ev ViewAnnotation)
	// Layout reports the mirrored tab's viewport size in CSS pixels (so the
	// panel can map pointer events back to page coordinates).
	Layout(vw, vh float64)
}

// ViewAnnotation is one agent action about to happen on the mirrored tab.
// Kind: click | type | scroll | hover | select | press | drag | upload.
// Label is the selector (or "") for the panel's caption.
type ViewAnnotation struct {
	Kind  string  `json:"kind"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	VW    float64 `json:"vw"`
	VH    float64 `json:"vh"`
	Label string  `json:"label,omitempty"`
}

// ViewDetach ends a viewer attachment. Detach is safe to call more than
// once; after the first call the viewer receives no further callbacks.
type ViewDetach struct {
	once sync.Once
	fn   func()
}

// Detach ends the attachment (idempotent).
func (d *ViewDetach) Detach() { d.once.Do(d.fn) }

// activeBrowser is the process-wide browser tool instance (set by
// NewBrowser). The desktop app runs the agent in-process and attaches its
// Preview viewer through AttachBrowserViewer; there is exactly one Browser
// per process in every runtime (CLI, TUI, desktop).
var activeBrowser atomic.Pointer[Browser]

// ActiveBrowser returns the process-wide browser tool instance, or nil when
// the browser tool has not been constructed yet.
func ActiveBrowser() *Browser { return activeBrowser.Load() }

// AttachBrowserViewer registers v on the process-wide browser tool and
// starts its follow loop. The returned detacher must eventually be called.
func AttachBrowserViewer(v BrowserViewer) (*ViewDetach, error) {
	b := activeBrowser.Load()
	if b == nil {
		return nil, errors.New("browser tool is not initialised in this process")
	}
	return b.attachViewer(v), nil
}

const (
	browserViewMaxFPS      = 15
	browserViewJPEGQuality = 75
	// browserViewMaxFrame: screencast maxWidth/maxHeight. 1920 means "no
	// downscale" for the 1280x800 default viewport, so frame pixels equal
	// CSS pixels (DPR 1) and the panel can map pointer coordinates 1:1.
	browserViewMaxFrame  = 1920
	browserViewBindEvery = 500 * time.Millisecond
	browserViewURLEvery  = time.Second
)

type browserViewTarget struct {
	profile string
	session string
}

type browserViewBinding struct {
	target browserViewTarget
	vctx   context.Context
	cancel context.CancelFunc
}

// browserViewRegistry is the set of attached viewers (guarded by Browser.mu).
type browserViewRegistry struct {
	entries map[int64]BrowserViewer
	nextID  int64
}

func (b *Browser) attachViewer(v BrowserViewer) *ViewDetach {
	b.mu.Lock()
	if b.viewers.entries == nil {
		b.viewers.entries = make(map[int64]BrowserViewer)
	}
	id := b.viewers.nextID
	b.viewers.nextID++
	b.viewers.entries[id] = v
	b.mu.Unlock()

	stop := make(chan struct{})
	safego.Go("browser.view", func() { b.runViewer(id, v, stop) })
	debug.Log("browser", "viewer %d attached to the browser tool", id)

	return &ViewDetach{fn: func() {
		close(stop)
		b.mu.Lock()
		delete(b.viewers.entries, id)
		b.mu.Unlock()
		b.viewFPSMu.Lock()
		delete(b.viewFPS, id)
		b.viewFPSMu.Unlock()
		debug.Log("browser", "viewer %d detached", id)
	}}
}

// viewerCountLocked reports how many viewers follow the browser tool.
// Caller holds b.mu.
func (b *Browser) viewerCountLocked() int { return len(b.viewers.entries) }

// recordViewTarget notes the (profile, session) the action about to run
// drives, so viewers bind to that tab as soon as it exists.
func (b *Browser) recordViewTarget(profile, session string) {
	b.mu.Lock()
	b.viewTarget = &browserViewTarget{profile: profile, session: session}
	b.mu.Unlock()
}

// annotateAction tells viewers where the agent is about to act. It runs one
// JS probe on the page (centre of the first VISIBLE match of selector, or
// the viewport centre) and returns immediately when nobody is watching.
// Cosmetic: any failure is silent.
func (b *Browser) annotateAction(ctx context.Context, kind, selector, label string) {
	b.mu.Lock()
	viewers := make([]BrowserViewer, 0, len(b.viewers.entries))
	for _, v := range b.viewers.entries {
		viewers = append(viewers, v)
	}
	b.mu.Unlock()
	if len(viewers) == 0 {
		return
	}
	q, _ := json.Marshal(selector)
	expr := fmt.Sprintf(`(() => {
		const vw = window.innerWidth, vh = window.innerHeight;
		let x = vw / 2, y = vh / 2;
		const sel = %s;
		if (sel) {
			const visible = e => { const r = e.getBoundingClientRect(); const cs = getComputedStyle(e); return r.width > 0 && r.height > 0 && cs.visibility !== 'hidden' && cs.display !== 'none'; };
			const e = [...document.querySelectorAll(sel)].find(visible);
			if (e) { const r = e.getBoundingClientRect(); x = Math.min(Math.max(r.left + r.width / 2, 0), vw); y = Math.min(Math.max(r.top + r.height / 2, 0), vh); }
		}
		return { x, y, vw, vh };
	})()`, string(q))
	probeCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	pt, err := chromedp.Run(probeCtx, chromedp.Evaluate[annotPoint](expr))
	if err != nil || pt.VW <= 0 {
		return
	}
	ev := ViewAnnotation{Kind: kind, X: pt.X, Y: pt.Y, VW: pt.VW, VH: pt.VH, Label: label}
	for _, v := range viewers {
		v.Annotate(ev)
	}
}

type annotPoint struct {
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	VW float64 `json:"vw"`
	VH float64 `json:"vh"`
}

// ApplyViewDevice resizes the mirrored tab's viewport (emulated device
// metrics) so the user can watch the agent work at a phone/tablet width.
// Requires a mirrored target; the agent's subsequent actions on that tab
// (screenshots, content) see the same width.
func (b *Browser) ApplyViewDevice(width, height int) error {
	target, tab := b.currentViewTab()
	if tab == nil {
		return errors.New("no agent browser tab to resize yet - the agent has not browsed anything in this session")
	}
	if width < 200 || height < 200 || width > 7680 || height > 4320 {
		return fmt.Errorf("unsupported viewport %dx%d", width, height)
	}
	res, err := b.doResize(context.Background(), target.profile, target.session, width, height, nil)
	if err != nil {
		return err
	}
	if res.IsError {
		return errors.New(res.Content)
	}
	return nil
}

// DispatchViewInput forwards a user pointer event to the mirrored tab
// (co-browsing): the user drives the agent's page while the agent watches.
// kind: move | down | up | click | wheel; x, y in page CSS pixels; deltaY in
// CSS pixels for wheel. The agent remains the authority - its next action
// navigates or clicks wherever it decides.
func (b *Browser) DispatchViewInput(kind string, x, y, deltaY float64) error {
	_, tab := b.currentViewTab()
	if tab == nil {
		return errors.New("no agent browser tab to control yet")
	}
	type step struct {
		evt    input.DispatchMouseEventType
		button input.MouseButton
		clicks int64
	}
	var steps []step
	switch kind {
	case "move":
		steps = []step{{input.DispatchMouseEventTypeMouseMoved, input.MouseButtonNone, 0}}
	case "down":
		steps = []step{{input.DispatchMouseEventTypeMousePressed, input.MouseButtonLeft, 1}}
	case "up":
		steps = []step{{input.DispatchMouseEventTypeMouseReleased, input.MouseButtonLeft, 1}}
	case "click":
		steps = []step{
			{input.DispatchMouseEventTypeMouseMoved, input.MouseButtonNone, 0},
			{input.DispatchMouseEventTypeMousePressed, input.MouseButtonLeft, 1},
			{input.DispatchMouseEventTypeMouseReleased, input.MouseButtonLeft, 1},
		}
	case "wheel":
		steps = []step{{input.DispatchMouseEventTypeMouseWheel, input.MouseButtonNone, 0}}
	default:
		return fmt.Errorf("unsupported input kind %q", kind)
	}
	ctx, cancel := context.WithTimeout(tab.ctx, 3*time.Second)
	defer cancel()
	for _, s := range steps {
		p := input.DispatchMouseEventParams{Type: s.evt, X: x, Y: y, Button: s.button, ClickCount: s.clicks}
		if s.evt == input.DispatchMouseEventTypeMouseWheel {
			p.DeltaX, p.DeltaY = 0, deltaY
		}
		if s.evt == input.DispatchMouseEventTypeMousePressed {
			p.Buttons = 1
		}
		if _, err := cdp.Call(ctx, chromedp.FromContext(ctx).Target, input.DispatchMouseEvent, p); err != nil {
			return err
		}
	}
	return nil
}

// freezeProfileAfterAction is the post-action freeze with the viewer
// exception: every tab of the profile goes to sleep except the tab a viewer
// is mirroring.
func (b *Browser) freezeProfileAfterAction(profile, session string) {
	b.mu.Lock()
	var tabs []*browserTab
	if p, ok := b.profiles[profile]; ok {
		tabs = b.tabsToFreezeAfterActionLocked(p, profile, session)
	}
	b.mu.Unlock()
	setTabsLifecycle(tabs, page.SetWebLifecycleStateStateFrozen)
}

// viewerFollowsLocked reports whether a viewer is currently mirroring (or
// waiting to mirror) profile. Called from the idle reaper under b.mu: such
// a profile must not be reaped - the user is looking at it.
func (b *Browser) viewerFollowsLocked(profile string) bool {
	return b.viewTarget != nil && b.viewTarget.profile == profile && b.viewerCountLocked() > 0
}

// tabsToFreezeAfterActionLocked returns the tabs the post-action freeze must
// put to sleep: every tab of the profile except the one viewers are
// mirroring (a frozen page stops rendering and the screencast goes black).
// Caller holds b.mu.
func (b *Browser) tabsToFreezeAfterActionLocked(p *browserProfile, profile, session string) []*browserTab {
	var tabs []*browserTab
	if !p.headless {
		return tabs
	}
	viewed := b.viewTarget != nil && b.viewTarget.profile == profile && b.viewTarget.session == session && b.viewerCountLocked() > 0
	for id, t := range p.tabs {
		if viewed && id == session {
			continue
		}
		tabs = append(tabs, t)
	}
	return tabs
}

// runViewer is the per-viewer follow loop: bind to the tab the latest
// browser action drives, stream screencast frames until the tab dies or the
// target moves, then rebind. Poll-based on purpose: binding never creates a
// tab or a browser, it only attaches to one the agent started.
func (b *Browser) runViewer(id int64, v BrowserViewer, stop <-chan struct{}) {
	var cur *browserViewBinding
	var announced browserViewTarget // last target announced via Active ("" = none)
	idleAnnounced := false
	tick := time.NewTicker(browserViewBindEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			if cur != nil {
				cur.cancel()
			}
			return
		case <-tick.C:
		}
		target, tab := b.currentViewTab()
		if target.profile == "" || tab == nil || tab.ctx.Err() != nil {
			// Nothing to mirror (yet). Tell the viewer once per state.
			if cur != nil {
				cur.cancel()
				cur = nil
			}
			if !idleAnnounced {
				reason := "waiting for the agent's first browser action"
				if target.profile != "" {
					reason = "waiting for the agent's browser tab"
				}
				if announced.profile != "" {
					reason = "the agent's browser was closed"
				}
				v.Active("", "")
				v.Closed(reason)
				idleAnnounced = true
				announced = browserViewTarget{}
			}
			continue
		}
		if cur != nil && cur.target == target {
			continue // already mirroring this tab
		}
		if cur != nil {
			cur.cancel()
		}
		vctx, cancel := context.WithCancel(tab.ctx)
		cur = &browserViewBinding{target: target, vctx: vctx, cancel: cancel}
		idleAnnounced = false
		announced = target
		v.Active(target.profile, target.session)
		b.runBinding(id, v, cur, stop)
		// Binding ended (tab died or screencast failed): drop it so the next
		// tick re-evaluates instead of treating a dead binding as live.
		cur = nil
	}
}

// currentViewTab returns the latest action's target and its live tab (nil
// when the tab does not exist yet or the profile is gone).
func (b *Browser) currentViewTab() (browserViewTarget, *browserTab) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var target browserViewTarget
	if b.viewTarget != nil {
		target = *b.viewTarget
	}
	if target.profile == "" {
		return target, nil
	}
	p, ok := b.profiles[target.profile]
	if !ok {
		return target, nil
	}
	return target, p.tabs[target.session]
}

// screencastQueue is the frame hand-off between chromedp's listener (which
// runs on chromedp's read goroutine) and the frame pump. It is deliberately
// never closed: runListeners checks the listener ctx and then calls the
// callback, so the callback can run once more after the binding was canceled,
// and a send on a closed channel would panic a goroutine we cannot recover.
// The pump leaves on ctx.Done() instead (and never waits for a closed queue).
type screencastQueue struct {
	ctx    context.Context
	frames chan *page.EventScreencastFrame
}

func newScreencastQueue(ctx context.Context) *screencastQueue {
	return &screencastQueue{ctx: ctx, frames: make(chan *page.EventScreencastFrame, 64)}
}

// push is the chromedp.Listen callback; it must not block.
func (q *screencastQueue) push(ev any) {
	f, ok := ev.(*page.EventScreencastFrame)
	if !ok {
		return
	}
	select {
	case q.frames <- f:
	case <-q.ctx.Done(): // binding torn down: drop
	default: // queue full: drop, Chrome resends on the next repaint
	}
}

// run acks every queued frame (an un-acked frame stalls the screencast) and
// delivers the ones inside the fps budget, until ctx ends.
func (q *screencastQueue) run(ack func(ctx context.Context, f *page.EventScreencastFrame), deliver func(jpeg []byte)) {
	for {
		select {
		case <-q.ctx.Done():
			return
		case f := <-q.frames:
			ackCtx, cancel := context.WithTimeout(q.ctx, 2*time.Second)
			ack(ackCtx, f)
			cancel()
			deliver(f.Data)
		}
	}
}

// runBinding starts the screencast on one tab and blocks until the tab
// context ends (tab closed, browser reaped/crashed) or stop fires.
func (b *Browser) runBinding(id int64, v BrowserViewer, bind *browserViewBinding, stop <-chan struct{}) {
	tabCtx := bind.vctx
	defer bind.cancel()
	// chromedp rule: a Listen callback must not run a command (the read
	// goroutine would wait on itself), so frames are queued here and acked by
	// the pump below.
	target := chromedp.FromContext(tabCtx).Target
	queue := newScreencastQueue(tabCtx)
	if lerr := chromedp.Listen(tabCtx, queue.push); lerr != nil {
		debug.Log("browser", "viewer %d: listen failed: %v", id, lerr)
		return
	}
	frameDone := make(chan struct{})
	safego.Go("browser.viewFrames", func() {
		defer close(frameDone)
		queue.run(
			func(ackCtx context.Context, f *page.EventScreencastFrame) {
				if target != nil {
					_, _ = cdp.Call(ackCtx, target, page.ScreencastFrameAck, page.ScreencastFrameAckParams{SessionID: f.SessionID})
				}
			},
			func(jpeg []byte) {
				if b.viewFrameAllowed(id) {
					v.Frame(jpeg)
				}
			})
	})
	defer func() {
		// Teardown order matters. Cancel the binding first so the listener
		// stops (its ctx is the binding ctx) and the pump leaves on
		// ctx.Done(); only then wait for the pump. The old order closed the
		// queue while the listener was still live, which could panic
		// chromedp's read goroutine with "send on closed channel".
		bind.cancel()
		<-frameDone
		// StopScreencast on a dead context is a no-op error; best effort. The
		// binding ctx is canceled by now, so use a fresh one with the target.
		sctx, c := context.WithTimeout(context.Background(), time.Second)
		if target != nil {
			_, _ = cdp.Call(sctx, target, page.StopScreencast, cdp.Empty{})
		}
		c()
	}()
	// The tab was frozen after the previous action; a frozen page emits no
	// frames, so wake it for the duration of the binding.
	wakeCtx, cancelWake := context.WithTimeout(tabCtx, 3*time.Second)
	_, _ = cdp.Call(wakeCtx, chromedp.FromContext(wakeCtx).Target, page.SetWebLifecycleState, page.SetWebLifecycleStateParams{State: page.SetWebLifecycleStateStateActive})
	cancelWake()
	quality := int64(browserViewJPEGQuality)
	startCtx, cancelStart := context.WithTimeout(tabCtx, 5*time.Second)
	_, err := cdp.Call(startCtx, chromedp.FromContext(startCtx).Target, page.StartScreencast, page.StartScreencastParams{
		Format:        page.StartScreencastFormatJpeg,
		Quality:       &quality,
		MaxWidth:      browserViewMaxFrame,
		MaxHeight:     browserViewMaxFrame,
		EveryNthFrame: 1,
	})
	cancelStart()
	if err != nil {
		debug.Log("browser", "viewer %d: screencast start failed: %v", id, err)
		return
	}
	debug.Log("browser", "viewer %d mirroring %s/%s", id, bind.target.profile, bind.target.session)

	// URL + viewport tracker: once, then on change, 1/s.
	urlTick := time.NewTicker(browserViewURLEvery)
	defer urlTick.Stop()
	lastURL := ""
	var lastLayout annotPoint
	for {
		select {
		case <-stop:
			return
		case <-tabCtx.Done():
			return
		case <-urlTick.C:
			lctx, cancel := context.WithTimeout(tabCtx, 2*time.Second)
			url, err := chromedp.Run(lctx, chromedp.Location())
			cancel()
			if err != nil {
				continue
			}
			if url != lastURL {
				lastURL = url
				v.Navigated(url)
			}
			mctx, cancelM := context.WithTimeout(tabCtx, 2*time.Second)
			metrics, merr := cdp.Call(mctx, chromedp.FromContext(mctx).Target, page.GetLayoutMetrics, cdp.Empty{})
			cancelM()
			if merr == nil && metrics.CSSVisualViewport != nil {
				lp := annotPoint{VW: metrics.CSSVisualViewport.ClientWidth, VH: metrics.CSSVisualViewport.ClientHeight}
				if lp != lastLayout {
					lastLayout = lp
					v.Layout(lp.VW, lp.VH)
				}
			}
		}
	}
}

// viewFrameAllowed applies the fps budget for viewer id.
func (b *Browser) viewFrameAllowed(id int64) bool {
	b.viewFPSMu.Lock()
	defer b.viewFPSMu.Unlock()
	if b.viewFPS == nil {
		b.viewFPS = make(map[int64]time.Time)
	}
	now := time.Now()
	if last, ok := b.viewFPS[id]; ok && now.Sub(last) < time.Second/browserViewMaxFPS {
		return false
	}
	b.viewFPS[id] = now
	return true
}
