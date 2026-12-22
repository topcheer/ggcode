package tool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

// newFakeChromeBrowser returns a Browser whose "default" profile already owns
// a tab, so no action starts a real Chrome: the tab context is a chromedp
// context over an allocator whose executable does not exist. The first
// chromedp call on it fails inside Allocate - and, once the caller's
// cancellation reaches it, fails with the context error before any process
// is started (chromedp checks ctx before launching).
func newFakeChromeBrowser(t *testing.T) (*Browser, *browserTab) {
	t.Helper()
	b := NewBrowser()
	t.Cleanup(func() { _ = b.Close() })
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(),
		chromedp.ExecPath("/nonexistent/chrome-for-test"),
		chromedp.Flag("no-sandbox", true),
		chromedp.Headless,
	)
	tabCtx, tabCancel := chromedp.NewContext(allocCtx)
	tab := &browserTab{ctx: tabCtx, cancel: tabCancel}
	b.profiles["default"] = &browserProfile{
		allocCtx: allocCtx, allocCancel: allocCancel,
		tabs: map[string]*browserTab{"default": tab},
	}
	return b, tab
}

// TestBrowserActionCtxPropagatesCallerCancel: actionCtx derives the action
// budget from the tab and lets the caller's cancellation through - an already
// cancelled caller yields a done context at once, a later cancellation ends
// the budget early, and the budget itself still expires on time.
func TestBrowserActionCtxPropagatesCallerCancel(t *testing.T) {
	b, tab := newFakeChromeBrowser(t)

	caller, cancel := context.WithCancel(context.Background())
	cancel()
	actCtx, done := b.actionCtx(caller, tab, time.Minute)
	defer done()
	if !errors.Is(actCtx.Err(), context.Canceled) {
		t.Fatalf("already cancelled caller: action ctx err = %v, want context.Canceled", actCtx.Err())
	}

	caller2, cancel2 := context.WithCancel(context.Background())
	actCtx2, done2 := b.actionCtx(caller2, tab, time.Minute)
	if actCtx2.Err() != nil {
		t.Fatalf("live caller: action ctx already done: %v", actCtx2.Err())
	}
	cancel2()
	select {
	case <-actCtx2.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("cancelling the caller did not reach the action context")
	}
	if !errors.Is(actCtx2.Err(), context.Canceled) {
		t.Errorf("action ctx err = %v, want context.Canceled", actCtx2.Err())
	}
	done2()

	actCtx3, done3 := b.actionCtx(context.Background(), tab, 20*time.Millisecond)
	defer done3()
	select {
	case <-actCtx3.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the action budget did not expire")
	}
	if !errors.Is(actCtx3.Err(), context.DeadlineExceeded) {
		t.Errorf("action ctx err = %v, want context.DeadlineExceeded", actCtx3.Err())
	}
}

// TestBrowserActionsReturnOnCancelledCaller: with the tool call already
// cancelled, every action returns at once with the context error instead of
// blocking for its budget. Before the fix only navigate bridged the caller's
// context; the others ran on the tab's long-lived context alone.
func TestBrowserActionsReturnOnCancelledCaller(t *testing.T) {
	b, _ := newFakeChromeBrowser(t)
	headless := true
	cases := []struct {
		name string
		run  func(context.Context) (Result, error)
		// wantOK: a status report swallows the probe error and still answers;
		// it must simply not block.
		wantOK bool
	}{
		{name: "navigate", run: func(c context.Context) (Result, error) {
			return b.doNavigate(c, "default", "default", "https://example.com/", "", 30, &headless)
		}},
		{name: "click", run: func(c context.Context) (Result, error) {
			return b.doClick(c, "default", "default", "#x", "", 30, &headless)
		}},
		{name: "type", run: func(c context.Context) (Result, error) {
			return b.doType(c, "default", "default", "#x", "hello", "", 30, &headless)
		}},
		{name: "extract", run: func(c context.Context) (Result, error) {
			return b.doExtract(c, "default", "default", "body", "", &headless)
		}},
		{name: "screenshot", run: func(c context.Context) (Result, error) {
			return b.doScreenshot(c, "default", "default", "", &headless, "")
		}},
		{name: "evaluate", run: func(c context.Context) (Result, error) {
			return b.doEvaluate(c, "default", "default", "1 + 1", "", &headless)
		}},
		{name: "wait", run: func(c context.Context) (Result, error) {
			return b.doWait(c, "default", "default", "#x", 30, &headless)
		}},
		{name: "wait_not", run: func(c context.Context) (Result, error) {
			return b.doWaitNot(c, "default", "default", "#x", 30, &headless)
		}},
		{name: "links", run: func(c context.Context) (Result, error) {
			return b.doLinks(c, "default", "default", &headless)
		}},
		{name: "scroll", run: func(c context.Context) (Result, error) {
			return b.doScroll(c, "default", "default", "", &headless)
		}},
		{name: "back", run: func(c context.Context) (Result, error) {
			return b.doBack(c, "default", "default", &headless)
		}},
		{name: "content", run: func(c context.Context) (Result, error) {
			return b.doContent(c, "default", "default", &headless)
		}},
		{name: "hover", run: func(c context.Context) (Result, error) {
			return b.doHover(c, "default", "default", "#x", &headless)
		}},
		{name: "press", run: func(c context.Context) (Result, error) {
			return b.doPress(c, "default", "default", "Enter", &headless)
		}},
		{name: "select", run: func(c context.Context) (Result, error) {
			return b.doSelect(c, "default", "default", "#x", "a", "", 30, &headless)
		}},
		{name: "drag", run: func(c context.Context) (Result, error) {
			return b.doDrag(c, "default", "default", "#a", "#b", &headless)
		}},
		{name: "resize", run: func(c context.Context) (Result, error) {
			return b.doResize(c, "default", "default", 800, 600, &headless)
		}},
		{name: "snapshot", run: func(c context.Context) (Result, error) {
			return browserActions["snapshot"](b, c, &browserActionArgs{Profile: "default", Session: "default", Headless: &headless})
		}},
		{name: "status", run: func(c context.Context) (Result, error) {
			return b.doStatus(c)
		}, wantOK: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caller, cancel := context.WithCancel(context.Background())
			cancel()
			start := time.Now()
			res, err := tc.run(caller)
			elapsed := time.Since(start)
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("unexpected error %v", err)
			}
			if elapsed > 5*time.Second {
				t.Errorf("blocked %v under a cancelled caller: the cancellation is not propagated", elapsed)
			}
			if tc.wantOK {
				if res.IsError {
					t.Errorf("status report failed: %+v", res)
				}
				return
			}
			if !res.IsError || !strings.Contains(res.Content, "context canceled") {
				t.Errorf("got %+v (err %v), want a context-canceled failure", res, err)
			}
		})
	}
}

// TestBrowserStatusCancelledCallerReturnsAtOnce pins the step of the status
// report that the table test above cannot make deterministic: besides the
// per-tab probe (which actionCtx already cancels) the report spawns
// `chrome --version`, and that spawn - not chromedp - is what blocked the
// status subtest for exactly its 5s cap in a full package run (the first
// Chrome exec of the test binary took 3.8-5.0s on a loaded macOS machine,
// 0.03s warm). With the tab an earlier action left behind still present, a
// cancelled caller must get the report at once: it still succeeds, still lists
// the leftover tab, and carries no version because the probe is skipped - an
// already-cancelled context never starts the process.
func TestBrowserStatusCancelledCallerReturnsAtOnce(t *testing.T) {
	b, _ := newFakeChromeBrowser(t) // the profile's "default" tab is the leftover

	caller, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	res, err := b.doStatus(caller)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("status under a cancelled caller: %v", err)
	}
	if res.IsError {
		t.Fatalf("status report failed: %+v", res)
	}
	if !strings.Contains(res.Content, "Session: default [active]") {
		t.Errorf("status report does not list the leftover tab:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "(v") {
		t.Errorf("a cancelled caller still waited for the chrome --version probe (version in report):\n%s", res.Content)
	}
	if elapsed > time.Second {
		t.Errorf("status blocked %v under a cancelled caller", elapsed)
	}
}

// slowChromeStandIn writes an executable that answers `--version` never (it
// sleeps 30s). `exec sleep` keeps the PID of the stand-in so the context kill
// reaches the process that holds the output pipe; a plain `sleep 30` child
// would keep the pipe open after the shell dies and Output would wait for it.
func slowChromeStandIn(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a /bin/sh script")
	}
	path := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestGetChromeVersionHonoursCallerCancel: the version probe's own 5s cap is
// not the caller's budget. An already-cancelled caller must not start the
// process at all, and a cancellation landing mid-probe must kill it instead
// of waiting for the cap. Before the fix the probe took no context and sat
// out the full 5s on a Chrome that did not answer.
func TestGetChromeVersionHonoursCallerCancel(t *testing.T) {
	chrome := slowChromeStandIn(t)

	caller, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if ver := getChromeVersion(caller, chrome); ver != 0 {
		t.Errorf("version = %d under a cancelled caller, want 0", ver)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("an already-cancelled caller waited %v for the chrome --version probe", elapsed)
	}

	caller2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	timer := time.AfterFunc(100*time.Millisecond, cancel2)
	defer timer.Stop()
	start = time.Now()
	getChromeVersion(caller2, chrome)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("cancelling mid-probe still waited %v (the probe's own cap is 5s)", elapsed)
	}
}
