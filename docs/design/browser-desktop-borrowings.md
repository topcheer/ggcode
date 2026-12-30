# Browser Tool: Snapshot Budget, Visible-Match Targeting, Focus Guard, Error Codes

`internal/tool/browser.go`, `browser_refs.go`, `browser_resolve_target.go`, `browser_focus_token.go`, `browser_errors.go`

Four hardenings of the `browser` tool (chromedp/CDP) that came out of studying other computer-use implementations; the OS bindings stay ggcode's own. The `@eN` ref system, the navigation-invalidation guidance and the Go-native CDP stack (no Node dependency) predate them and are kept.

## 1. Layered snapshot budget (`browser_refs.go`)

A snapshot of a deep SPA used to run under the generic CDP timeout. Now the traversal is bounded at three levels:

- top level: `snapshotTopLevelBudget(wait_timeout)` = the user-supplied `wait_timeout` (default `snapshotTopLevelDefault` 3 s) clamped to `snapshotTopLevelHardCap` 8 s, enforced through the action context (`actionCtx`);
- iframes: a shared 1 s budget across all child frames (`IFRAME_TOTAL_MS`), 500 ms per child frame (`IFRAME_CHILD_MS`), each frame checked against the deadline before it is walked;
- a frame that runs out is marked `[timeout: budget exhausted]` in the output instead of failing the whole snapshot - partial results beat none. `@eN` refs are issued only for fully collected subtrees, so a half-collected frame never yields a ref that points at the wrong element.

## 2. Visible-match target resolution (`browser_resolve_target.go`)

`resolveTarget(ctx, selector)` is the single entry point for click / hover / type: it finds the matches of the selector, keeps the visible ones, and reports

- no match -> `ELEMENT_NOT_FOUND`;
- several visible matches -> `AMBIGUOUS` with the top-5 candidates (no click on the first document-order match);
- exactly one visible match that is *not* the first document-order match (a hidden responsive duplicate precedes it) -> the action is dispatched at that index (`clickAtMatchJS`), and the result names it (`Clicked: <selector> (visible match #n)`); for `type` the result says which visible match received the text.

## 3. Focus token guard before typing (`browser_focus_token.go`)

`runFocusTokenGuard(ctx, selector)` plants a one-time token on the target, focuses it and reads the token back atomically. If the active element is no longer the target (a script moved the focus between focus and typing), typing is refused with `focus hijacked between focus and typing; active element is <tag#id>, refusing to type into wrong target`; the token is cleared through the returned function on both paths.

## 4. Structured error codes (`browser_errors.go`)

`annotateErrcode` is the `Execute`-level choke point for `browser` and `desktop_control`: every `IsError` result leaves with exactly one `[error_code=<CODE>] ` prefix (idempotent; failures already carrying a code pass through) plus a retry hint where one exists. Codes: `ELEMENT_NOT_FOUND`, `ELEMENT_NOT_VISIBLE`, `TIMEOUT`, `NAV_REFUSED`, `CHROME_UNAVAILABLE`, `AMBIGUOUS`, `INVALID_INPUT`, `UNKNOWN`. The text stays human-readable after the prefix, so the model gets a stable classification and an explanation in one string.

## Deliberately not done

Separating the desktop-control helper into its own process with a health probe (crash-domain isolation): an architectural change whose benefit has to be proven under real automation load first.
