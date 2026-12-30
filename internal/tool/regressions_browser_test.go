// browser regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// ---- from zz_browser_edge_fallback_test.go ----

func TestBrowserEdgeFallbackPaths(t *testing.T) {
	src, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)

	for _, p := range []string{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	} {
		if !strings.Contains(body, p) {
			t.Errorf("Edge install location missing from Windows lookup: %s", p)
		}
	}
	if !strings.Contains(body, strings.Join([]string{"AppData", "Local", "Microsoft", "Edge", "Application", "msedge.exe"}, `\`)) &&
		!strings.Contains(body, `AppData\Local\Microsoft\Edge\Application\msedge.exe`) {
		t.Error("per-user Edge location missing from Windows lookup")
	}

	firstEdge := strings.Index(body, `Microsoft\Edge\Application\msedge.exe`)
	if firstEdge < 0 {
		t.Fatal("no Edge path found at all")
	}
	lastChrome := strings.LastIndex(body, `Google\Chrome\Application\chrome.exe`)
	if lastChrome > firstEdge {
		t.Errorf("Chrome must precede Edge in the Windows lookup (Chrome at %d, Edge at %d)", lastChrome, firstEdge)
	}

	windowsHint := `winget install Microsoft.Edge to restore it`
	if !strings.Contains(body, windowsHint) {
		t.Error("windows not-found hint should mention the Edge fallback")
	}
}

// ---- from zz_browser_timeout_pin_test.go ----

func TestBrowserWindowsTimeoutPins(t *testing.T) {
	b, err := os.ReadFile("browser.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)

	i := strings.Index(src, "func getChromeVersion")
	if i < 0 {
		t.Fatal("getChromeVersion not found")
	}
	body := src[i:]
	if !strings.Contains(body, "exec.CommandContext") || !strings.Contains(body, "WithTimeout") {
		t.Fatal("getChromeVersion must run under a deadline (Windows chrome.exe hang guard)")
	}

	j := strings.Index(src, "taskCtx, cancel := chromedp.NewContext")
	if j < 0 {
		t.Fatal("tab creation site not found")
	}
	span := src[j : j+3000]

	if !strings.Contains(span, `startDone <- chromedp.Do(taskCtx)`) || !strings.Contains(span, "safego.Go(") {
		t.Fatal("tab-start chromedp.Do must race a timer goroutine (safego-wrapped) for its bound")
	}
	if !strings.Contains(span, "time.After(60 * time.Second)") {
		t.Fatal("tab-start bound must remain 60s")
	}
	if strings.Contains(span, "WithTimeout(taskCtx") {
		t.Fatal("forbidden: a WithTimeout wrapper on the first Run context kills the session (chromedp docs)")
	}
}

// ---- from zz_issue2612_char_test.go ----

func TestBrowserExecuteValidationCharacterization(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"navigate missing url", `{"action":"navigate"}`, "url is required for navigate action"},
		{"click missing selector", `{"action":"click"}`, "selector is required for click action"},
		{"type missing selector", `{"action":"type"}`, "selector is required for type action"},
		{"evaluate missing expression", `{"action":"evaluate"}`, "expression is required for evaluate action"},
		{"wait missing wait_for", `{"action":"wait"}`, "wait_for selector is required for wait action"},
		{"select missing selector", `{"action":"select"}`, "selector is required for select action"},
		{"hover missing selector", `{"action":"hover"}`, "selector is required for hover action"},
		{"press missing key", `{"action":"press"}`, "key is required for press action"},
		{"upload missing selector", `{"action":"upload"}`, "selector is required for upload action (the input[type=file] element)"},
		{"upload missing path", `{"action":"upload","selector":"#f"}`, "path is required for upload action"},
		{"resize missing dims", `{"action":"resize"}`, "width and height are required for resize action"},
		{"wait_not missing wait_for", `{"action":"wait_not"}`, "wait_for selector is required for wait_not action"},
		{"drag missing selector", `{"action":"drag"}`, "selector (source element) is required for drag action"},
		{"drag missing value", `{"action":"drag","selector":"#a"}`, "value (target CSS selector) is required for drag action"},
		{"unknown action", `{"action":"nope"}`, "unknown action: nope"},
	}
	b := &Browser{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, err := b.Execute(context.Background(), json.RawMessage(tc.input))
			if err != nil {
				t.Fatalf("Execute returned err %v (validation must be a Result, not err)", err)
			}
			if !result.IsError {
				t.Fatalf("expected IsError result, got: %s", result.Content)
			}
			if !strings.Contains(result.Content, tc.want) {
				t.Fatalf("error copy changed:\n want: %s\n  got: %s", tc.want, result.Content)
			}
		})
	}
}

// ---- from zz_issue5304_test.go ----

// #5304: the frame wrapper must evaluate the expression as a PURE
// EXPRESSION (value returned) with document/window shadowed to the
// iframe's content document - not wrap it in new Function as a body
// (which statement-evaluates, discards the value, and always returned
// undefined: silent false results).
func TestFrameScopeJSPureExpression(t *testing.T) {
	wrapped := frameScopeJS("iframe#content", "document.querySelectorAll(\"a\").length")

	if strings.Contains(wrapped, "new Function") {
		t.Fatal("wrapper must not use new Function: it evaluates the expression as a function body and always returns undefined")
	}
	if !strings.Contains(wrapped, "((document, window) => (") {
		t.Fatal("wrapper must shadow document/window via an arrow-function parameter list so bare identifiers resolve to the iframe's realm")
	}
	if !strings.Contains(wrapped, `document.querySelectorAll("a").length`) {
		t.Fatal("expression must be embedded verbatim")
	}
	if !strings.Contains(wrapped, "iframe not found: iframe#content") {
		t.Fatal("wrapper must throw a descriptive error when the iframe selector matches nothing")
	}
	if !strings.Contains(wrapped, "cannot access iframe contentDocument") {
		t.Fatal("wrapper must throw a descriptive error on cross-origin frames")
	}
	if !strings.Contains(wrapped, "const w = d.defaultView") || !strings.Contains(wrapped, "const d = f.contentDocument") {
		t.Fatal("window must bind to the iframe's contentDocument.defaultView")
	}
}

func execBrowserAction(t *testing.T, action string, extra map[string]any) (string, bool) {
	t.Helper()
	input := map[string]any{"action": action, "description": "unit"}
	for k, v := range extra {
		input[k] = v
	}
	raw, _ := json.Marshal(input)
	res, err := NewBrowser().Execute(context.Background(), raw)
	if err != nil {
		t.Fatalf("execute %s: %v", action, err)
	}
	return res.Content, res.IsError
}

// #5304: frame used to be silently ignored for click/type while the schema
// promised support - now it must fail loudly instead of acting on the main
// frame's elements.
func TestBrowserClickTypeFrameExplicitError(t *testing.T) {
	content, isErr := execBrowserAction(t, "click", map[string]any{"selector": "#x", "frame": "iframe#f"})
	if !isErr {
		t.Fatalf("click+frame must be an explicit error, got success: %s", content)
	}
	if !strings.Contains(content, "frame is not supported for click") {
		t.Fatalf("click+frame error must name the limitation, got: %s", content)
	}

	content, isErr = execBrowserAction(t, "type", map[string]any{"selector": "#x", "text": "hi", "frame": "iframe#f"})
	if !isErr {
		t.Fatalf("type+frame must be an explicit error, got success: %s", content)
	}
	if !strings.Contains(content, "frame is not supported for type") {
		t.Fatalf("type+frame error must name the limitation, got: %s", content)
	}
}

func TestBrowserExtractFrameRequiresSelector(t *testing.T) {
	content, isErr := execBrowserAction(t, "extract", map[string]any{"frame": "iframe#f"})
	if !isErr {
		t.Fatalf("extract+frame without selector must be an explicit error, got success: %s", content)
	}
	if !strings.Contains(content, "frame extraction requires a CSS selector") {
		t.Fatalf("unexpected error content: %s", content)
	}
}
