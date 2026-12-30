# Post-write integrity checks

Code: `internal/agent/write_integrity.go` (gate + registry), `internal/agent/check_registry.go`
(runner), one `internal/agent/*_check.go` per detector.

## The gate

`checkWriteIntegrity(filePath, oldContent, newContent)` runs after every successful
`edit_file` / `write_file` write (`executeFileTool` in `internal/agent/agent_tool.go`) and
after every written file of `multi_file_edit` / `multi_edit_file` / `multi_file_write` /
`batch_replace` (`executeMultiFileTool` -> `runPostWriteWarnings`). Go content is `gofmt`-
mirrored first (`mirrorWriteTimeGoFormat`) so the agent sees what the formatter leaves on disk.

1. Re-read the file from disk. If it differs from what was written, the result starts with
   `post-write mismatch: file on disk differs from what was written (starts "...") - the write
   may be partial, or something (formatter/other agent) rewrote it immediately; re-read before
   further edits`, followed by ` | ` and the check output for the on-disk content.
2. Build a `CheckContext` (`FilePath`, `OldContent`, `NewContent`, `Lang` via
   `detectLanguage`, and for Go a parsed `GoAST`/`GoFset` when the file parses).
3. Run every registered check whose `Langs` matches (`runChecksParallel`): at most 8
   workers, each check wrapped in `recover()` and a 2 s timeout (`checkTimeout`); a panic or
   timeout yields no warnings and is logged under the `integrity` debug category.
4. Sort results critical-severity first, then registry order. `formatWarnings` keeps only
   the first warning (`maxIntegrityWarnings = 1`), logs every warning under `integrity`, and
   appends `... and %d more integrity warning(s) suppressed (see debug log: integrity)`.
5. The text is prefixed `[Post-write integrity check]` and appended to the tool result via
   `appendGuidance` (`internal/agent/guidance_append.go`): identical text is deduplicated and
   the per-turn guidance budget applies (see [guidance-injection-trim.md](guidance-injection-trim.md)).
   The write itself is never blocked.

There is no config key or env var to disable the gate; the only knobs are the constants in the
check files.

## Delta gating

Almost every check reports only instances that are new in `NewContent` relative to
`OldContent`, so a re-write that does not add instances stays silent. Three wrappers in
`write_integrity.go` implement the common shapes:

- `stringCheck` / `sliceCheck` pass `(path, old, new)` to the detector, which does its own
  fingerprint comparison (most detectors) or none (binary-corruption, content-loss,
  hardcoded-secret compares multisets of matches).
- `deltaGateNew(fn)` runs `fn(path, new)` only when the content actually changed and suppresses
  the result when `fn(path, old)` produces the same message after
  `normalizeIntegrityMsg` strips line numbers (`line 12`, `lines 3, 4`). Used by
  merge-conflict-markers, python-indentation, tag-balance, delimiter-balance, config-syntax.

## Registered checks

Registry order (`registerAllChecks`). Langs: **all** = every language, otherwise the
`detectLanguage` class. Sev **C** = `SeverityCritical`. "Message" quotes the opening of the
warning text verbatim; `%…` are format verbs.

### File integrity

| Name | Langs / Sev | Fires when | Message |
|---|---|---|---|
| binary-corruption | all / C | `NewContent` has more NUL bytes than `OldContent` | `This write introduced %d new null byte(s) (\x00) - file now contains %d total.` (or `File contains %d null byte(s) (\x00) - content may be corrupted...` when there were none before) |
| content-loss | all / C | old content non-empty, new content blank | `This edit resulted in an EMPTY file (was %d bytes before). Verify this was intended - the old_text match may have consumed the entire file content.` |
| merge-conflict-markers | all / C, deltaGateNew | `<<<<<<<` / `>>>>>>>` marker lines (plus `=======` inside a conflict block) are present (`artifact_guard.go`) | `File contains %d git merge conflict <marker\|markers> (<<<<<<< ======= >>>>>>>). These cause build failures in every language — resolve the conflict and remove ALL markers.` |
| content-growth | all | old has >= 10 non-empty lines and new/old >= 5x (`artifact_guard.go`) | `File grew from %d to %d lines (%.1fx increase) in a single edit. This often indicates accidental content duplication — verify the file content is correct.` |
| edit-blast-radius | all | old has >= 20 lines and changed lines / max(old, new) >= 60 % | `This edit modified %d of %d lines (%.0f%% of the file): +%d added, -%d removed -> %d lines. This is a high blast-radius change - verify this was intentional...` |
| go-syntax | Go / C | new content does not parse (only when `ctx.GoAST == nil`) | the parser error; after the first, `...and %d more syntax error(s) in %s` (`maxGoSyntaxErrors = 1`) |
| unicode-check | Go, Python, JS/TS, Markup, Config, Ruby, Java | confusable / invisible Unicode characters introduced (`unicode_check.go`) | `%d problematic Unicode character(s) introduced by this edit in %s.` then one line per character type: `%dx %s (U+%04X), first at line %d - CJK context: ...` for CJK, otherwise `%s (U+%04X), replace with '%c'` or `%s (U+%04X), remove it` |
| delimiter-balance | all / C, deltaGateNew | `()[]{}` or string delimiters unbalanced (`delimiter_check.go`; checked for Python, Ruby, JS/TS, JSON, Java/Kotlin, C/C++, Rust, Dart, Swift, CSS/SCSS, YAML - not Go) | `line %d: unexpected '%c' with no matching opening delimiter`, `line %d: '%c' does not match '%c' opened at line %d`, `line %d: unterminated double-quoted string - missing closing double-quote`, ... |
| config-syntax | all / C, deltaGateNew | `.json/.jsonc/.json5/.yaml/.yml/.toml/.xml/.svg/.plist` fails to parse (`config_syntax_check.go`) | `%s syntax error in %s: %s — fix before proceeding, this will cause failures at runtime.`; YAML duplicate keys: `YAML duplicate key in %s: %v — this causes data loss (later keys overwrite earlier ones), fix before proceeding` |
| tag-balance | Markup, JS/TS, deltaGateNew | HTML/JSX tags or fragments not nested correctly (`tag_balance_check.go`) | `line %d: closing tag </%s> with no matching opening tag`, `line %d: closing tag </%s> does not match opening <%s> at line %d (mismatched nesting)`, `line %d: unclosed <%s> tag — missing closing </%s>%s`, `line %d: closing JSX fragment </> with no matching opening <>` |
| hardcoded-path | all | new `/Users/...`, `/home/...`, `C:\Users\...` literals outside comments and route paths (`hardcoded_path_check.go`) | `Introduced %d %s of a machine-specific %s. Absolute paths like "/Users/...", "/home/...", or "C:\Users\..." are specific to one machine and will break portability, CI/CD, Docker containers, ...` |

### Security (all critical)

| Name | Langs | Fires when | Message |
|---|---|---|---|
| sql-injection | Go | string concatenation or `fmt.Sprintf` feeding `Query/Exec/QueryRow/...` with a non-integer verb (`sql_injection_check.go`); string concat with user input is reported, `Sprintf` with `%d` only is not | `SQL injection risk at %s: %s %s` (reason + parameterized-query advice) |
| path-traversal | Go, JS/TS, Python | request input (`r.URL.Query().Get`, `FormValue`, `req.params`, ...) joined into a file path without `Clean`/`..` rejection; max 3 per write | `[Security] %s%s: %s. Sanitize input with filepath.Clean and reject '..' sequences.` |
| sensitive-json | Go | struct field named password/secret/token/apikey/credential/... without `json:"-"`, or with a serializing tag (`sensitive_json_check.go`) | `%s:%d: sensitive field %q in struct %q has NO json tag - encoding/json serializes it under the field name, leaking it in any marshaled output...` / `... has json tag %q and IS serialized - ...` |
| hardcoded-secret | all | new literal matching a secret pattern (API keys, tokens, private keys, ...; `_test.go` and fixture paths exempt) | `[SECURITY WARNING] Detected %d new %s %s hardcoded in this file. Hardcoded credentials are a critical security vulnerability (OWASP A02:2021). Move secrets to environment variables...` |
| insecure-patterns | Go, JS/TS, Python | weak crypto (MD5/SHA1/DES), TLS bypass (`InsecureSkipVerify`, `rejectUnauthorized: false`), command / code injection, XSS, `math/rand` for security variables | `[Security] %s%s: %s. Review and use a secure alternative.` (`%s` = category, optional ` (line %d)`) |
| http-plaintext | all | new `http://` URL literal | `[Security] Plaintext HTTP URL http://%s introduced in this file. HTTP traffic is unencrypted and vulnerable to interception (OWASP A02:2021). Use https:// instead. If this is a legitimate non-TLS endpoint, add a comment explaining why.` |
| logging-intel | Go, JS/TS | a variable with a sensitive name is passed to a log call / `console.*`; `log.Fatal` inside a library | `[LOGGING WARNING] Sensitive variable in log call at line %d: ... passes sensitive data (%s) to a log function. ...` / `[LOGGING WARNING] Sensitive variable in console.%s at line %d: ...` / `Calling log.Fatal in a library terminates the entire process without giving callers a chance to handle the error. ...` |
| race-verify-hint | Go | the count of `sync.*` / `.Lock()` / `chan ` / `atomic.` markers increased, or sync markers decreased while goroutine launches stayed (`race_verify_hint.go`) | `Concurrency code modified -- data races are invisible to static analysis. Verify with ` + "`go test -race ./...`" + ` to catch concurrent read-write hazards that compile fine but fail non-deterministically at runtime.` |
| dep-major-bump | all | `go.mod` / `package.json` dependency moved to a higher major version (`breaking_change_dep.go`) | `[Major Version Bump] %s upgraded v%d -> v%d in %s. Breaking changes likely under SemVer. %s` (Go: module path changed, update import paths) |
| dependency-vuln | all | added/changed dependency matches a known CVE (`dependency_vuln_check.go`) | `[Dependency Vulnerability] %s %s@%s has %s severity issue (%s): %s. Upgrade to %s+.` / `[Dependency Change] %d dependency(ies) %s in %s - consider running %s to check for known vulnerabilities.` |
| typosquat | all | package name within small edit distance of a well-known package (`typosquat_check.go`) | `[Supply Chain Alert] Package %q closely resembles well-known package %q (edit distance %d). This is a common typosquatting pattern - verify this is the INTENDED package...` |
| new-dep-verify (default sev) | all | new dependency names in a manifest (`new_dep_verify_check.go`) | `[Dependency Verification] New dependencies added to %s: %s. Confirm each name exists in the package registry before proceeding - hallucinated package names that attackers register (slopsquatting)...` |

### Go crashes, races and resource handling

| Name | Fires when | Message |
|---|---|---|
| nil-map-write | `var m map[K]V` or a nil map is written without `make()` (`nil_map_write_check.go`) | `  - %s: map '%s' needs ` + "`make()`" + ` before write.` plus `Note: nil maps are valid for reads (return zero value) but PANIC on any write operation.` |
| concurrent-map-access | a map is accessed in a function that spawns goroutines without a Mutex/RWMutex/sync.Map (`concurrent_map_check.go`) | `  - %s: map '%s' is accessed in a function that spawns goroutines without sync (Mutex/RWMutex/sync.Map). Protect with sync.RWMutex, or use sync.Map for concurrent access patterns.` |
| context-leak | `context.Background()` / `context.TODO()` in a function that already receives a `context.Context` (`context_leak_check.go`) | `L%d: context.%s() used in function that receives %s context.Context. Use the passed %s instead to propagate cancellation, deadlines, and trace context.` |
| resource-leak | `os.Open/Create/OpenFile`, `net.Listen`, `http.Get/Post/Head/PostForm` (body) assigned without a `defer .Close()` / cleanup in the same function (`resource_leak_check.go`) | `Possible resource leak: %s acquired (variable %s at %s) but no defer .Close() or cleanup call found in the same function. Verify ownership: ...` |
| unchecked-type-assert | new `x.(T)` without comma-ok (`unchecked_assert_check.go`) | `Introduced %d %s: x.(T) without comma-ok guard. If the assertion fails, Go panics with 'interface conversion'. ...` |
| type-switch-exhaustive | type switch without `default` (max 3, `type_switch_check.go`) | `Type switch at %s has %d case(s) but no default branch: unknown concrete types will silently fall through, potentially returning zero-values or skipping critical logic. ...` |
| lock-without-unlock | `Lock()/RLock()/TryLock()` with no matching unlock on any path of the same function (lock simulation, `lock_without_unlock_check.go`) | `Possible deadlock: ` + "`%s.%s()`" + ` at %s has no corresponding ` + "`%s.%s()`" + ` in the same function. Without an unlock, the goroutine holds the lock forever, blocking all other goroutines. Add ` + "`defer %s.%s()`" + ` immediately after the lock call.` |
| waitgroup-misuse | `wg.Done()` without `defer`; `Done()` without `Add()` in the function; `wg.Add(1)` inside the goroutine body (`waitgroup_check.go`) | `wg.Done() is called without defer. Any early return or panic between Add() and Done() will skip the decrement, causing wg.Wait() to hang forever. Use 'defer wg.Done()' immediately after wg.Add(1).` / `WaitGroup Done() is called but Add() is never called in this function. ...` / `wg.Add(1) is called inside a goroutine body (go func). This is a race condition: ...` (`(%d occurrences)` appended when repeated) |
| copylock | value receiver, value parameter or value return of a struct containing a `sync` type (`copylock_check.go`, max 4) | `Copylock: %s at %s. Copying a sync type by value breaks its internal state (locks become independent, WaitGroup counters reset, sync.Once may run twice). Pass/return it by pointer (*sync.Type) instead.` (`%s` = `value receiver of type %s (contains sync field)` / `value parameter %s of type %s` / `value return of type %s`) |
| channel-safety | double `close`, send after close, `close` inside a loop on a channel not recreated per iteration (`channel_safety_check.go`) | `Double channel close at %s: channel '%s' is closed more than once in the same function scope. The second close() will panic with 'close of closed channel'. ...` / `Send after close at %s: channel '%s' receives a send (ch <- v) after being closed in the same function scope. This will panic with 'send on closed channel'. ...` / `Channel close inside loop at %s: channel '%s' is closed inside a loop body, but the channel is not recreated per iteration. The second iteration's close() will panic. ...` |
| slice-bounds-risk | `parts[1]` on the result of `strings.Split`/`Fields`, `bytes.Split`, `filepath.SplitList`, regexp `FindStringSubmatch`... without a `len()` check (`slice_bounds_check.go`) | `L%d: %s[%d] used after %s() without a length check. This function may return nil or an empty slice - indexing without ...` |
| nil-deref-after-error | a value is dereferenced / used before the `if err != nil` check of its assignment (`nil_deref_check.go`) | `  - %s: '%s' is dereferenced before an 'if err != nil' check. When the error is non-nil, functions often return nil for the primary value. Add ` + "`if err != nil { return err }`" + ` before using '%s'.` |
| empty-error-body | new `if err != nil { }` with an empty / comment-only body (`empty_error_check.go`) | `[Empty Error Check] if err != nil with empty body at line %d: error is checked but nothing is done about it. Either handle the error (return/log/panic) or explicitly suppress with a comment explaining why.` |
| range-nil-ptr | `for ... range *p` without a nil check (max 6, `range_nil_ptr_check.go`) | `%s: range over *%s without nil check -- if %s is nil this will panic with nil pointer dereference. Add ` + "`if %s == nil { return }`" + ` before the loop.` |
| panic-safety | bare `panic()` in library code (`panic_safety_check.go`; `cmd/` and `_test.go` exempt) | `Bare ` + "`panic()`" + ` at %s in library code. panic() crashes the entire process if unrecovered (especially dangerous in goroutines where there is no caller to recover), skips error-handling logic, and makes the function untestable. Return an error instead: ...` |
| retry-quality | retry loop without backoff; unbounded `for {}` retry (`retry_quality_check.go`) | `Retry loop at %s re-attempts on failure with no backoff delay (no time.Sleep/time.After in body) -- this causes retry storms and thundering-herd effects under load. Add exponential backoff ...` / `Unbounded retry loop (for {}) at %s has no attempt cap or max-retries guard -- it will loop forever if the target stays down, ...` |
| init-sideeffect | `init()` launches a goroutine, calls `panic()`, or does I/O / logging (`init_sideeffect_check.go`, max 5) | `%s:%d: init() launches goroutine (go statement). Side effects in init() make packages hard to test and can cause import-time failures. Move to an explicit Setup().` / `%s:%d: init() calls panic() - the package becomes unimportable whenever the guard condition trips. ...` / `%s:%d: init() calls %s() which %s at import time. This makes the package unimportable in test environments. Return an error instead.` / `%s:%d: init() calls %s (%s). I/O and side effects in init() run at import time, ...` |
| constant-conditional | `if` condition folds to a constant boolean (`constant_conditional_check.go`, max 5) | `%s:%d: if-statement has an always-true condition; the else-branch (if any) is dead code. Replace with the real predicate or remove the condition.` / `%s:%d: if-statement has an always-false condition; the then-branch is dead code and will never execute. This is likely a stubbed-out predicate or a logic bug.` |
| unreachable-code | statement after a terminating statement, or branch after a constant condition (`unreachable_code_check.go`) | `Unreachable code at %s:%d: statement after %s will never execute. Remove the dead code or fix the control flow.` / `Unreachable branch at %s:%d: %s -- this code can never execute. Remove the dead branch or fix the condition.` |
| unsafe-usage | pointer arithmetic through `uintptr`, deprecated `reflect` headers, a `uintptr` stored in a struct/variable (`unsafe_usage_check.go`) | `[Unsafe] Pointer arithmetic%s: %s. The GC may move the object between the uintptr conversion and the unsafe.Pointer reconversion, ...` / `[Unsafe] Deprecated reflect header%s: %s is deprecated since Go 1.20. Direct .Data field manipulation is undefined behavior. ...` / `[Unsafe] Stored uintptr%s: %s. A uintptr is not tracked by the GC - if the object moves, the stored value becomes a dangling reference. ...` |
| interface-compliance | the edit changed interface method sets and a type no longer implements them (`interface_compliance_check.go`, max 5 shown) | `[Interface Compliance Warning] Edits to %s changed interface method sets.` + newline + `%d type(s) may no longer satisfy their interface contracts:` + newline + `  Type %s is missing method(s) required by interface %s: %s` |
| deprecated-api | deprecated standard-library import or selector (`deprecated_api_check.go`) | `[Deprecated API detection] The following use deprecated Go standard library APIs:` + newline + `  - %s: '%s' is deprecated. %s Use '%s' instead.` |
| printf-format | non-constant format string; `Println(fmt.Sprintf(...))`; verb/argument count mismatch (`printf_format_check.go`) | `` `%s` (line %d) is called with a non-constant format string (%s). If the value contains a `%%` verb, the output is corrupted or the program panics ...`` / `` `%s(fmt.Sprintf(...))` (line %d) double-formats the string. Sprintf already substitutes format verbs, ...`` / `` `%s` (line %d) format string has %s. This causes a go vet error or garbled output. Ensure the number of `%%` verbs matches the number of arguments passed after the format string.`` |
| suspicious-comparison | self-comparison, `==`/`!=` on float operands, comparison of two constants or a constant boolean, `err == <sentinel>` or `err == err2` instead of `errors.Is` (`suspicious_comparison_check.go`) | `[Suspicious comparison detection] The following comparison(s) have issues:` + newline + `  - %s: '%s %s %s'. %s` |
| value-recv-mutation | a value-receiver method assigns to a receiver field (`value_recv_mutation_check.go`) | `%s:%d: method (%s) %s has a VALUE receiver but mutates %s.%s -- changes are lost (operates on a copy). Use a POINTER receiver (*%s) instead.` |
| unkeyed-struct | positional composite literal `T{a, b}` (max 4, `unkeyed_struct_check.go`) | `Unkeyed struct initialization at L%d: %s{%d positional values}. Use field names: %s{Field1: val1, ...}. Positional init breaks silently if fields are reordered or added.` / `Possible unkeyed struct initialization at L%d: ...` when the type is only heuristic |

### Go design and performance (advisory)

| Name | Fires when | Message |
|---|---|---|
| append-ignored | `append(s, x)` used as a statement (max 4, `append_ignored_check.go`) | `append() return value is discarded at %s -- the original slice is unchanged. Assign the result: ` + "`slice = append(slice, item)`" + `.` |
| interface-design | new interface with > 7 methods; single-method interface with a generic name (`Run`, `Execute`, `Handle`, ...); `any` in a method or return; exported interface with an unexported method; interface with one implementation (max 5, `interface_design_check.go`) | `Interface '%s' has %d methods (>%d threshold): violates the Interface Segregation Principle (ISP). ...` / `Single-method interface '%s' uses generic method '%s' that doesn't match its name. ...` / `Interface '%s' has a method using 'any' (interface{}) in params or returns: ...` / `Exported interface '%s' has an unexported method: ...` / `Function '%s' returns 'any' (interface{}): ...` / `Interface '%s' has only 1 implementation in this package. ...` |
| param-count | function with >= 6 parameters (max 3, `param_count_check.go`) | `Too many parameters: function ` + "`%s`" + ` at %s has %d parameters (%s). Functions with %d+ parameters are hard to maintain and call correctly — consider grouping related parameters into a struct or using a builder/options pattern. (SonarQube S107, Clean Code)` |
| return-count | function with >= 6 `return` statements (max 3, `return_count_check.go`) | `Too many return statements: function ` + "`%s`" + ` at %s has %d return statements. Functions with %d+ returns are harder to maintain and reason about - consider extracting helper functions or restructuring control flow. (SonarQube S114, Structured Programming)` |
| regex-loop | `regexp.Compile` / `MustCompile` inside a loop (`regex_loop_check.go`) | `%s call inside loop at %s:%d. The regex is recompiled on every iteration. Move compilation outside the loop (e.g., to a package-level ...` (single-issue form: `Detected %d regexp.Compile/MustCompile call(s) inside a loop in %s. ...`) |
| nplus1-loop | database / HTTP call inside a loop (`nplus1_loop_check.go`) | `N+1 I/O anti-pattern: %s call inside loop at %s:%d. Each iteration triggers a separate I/O round-trip (N iterations = N calls). Consider batching: use a single query with WHERE IN, bulk insert, or collect IDs first then fetch in one call.` |
| map-prealloc | `make(map[K]V)` without a size hint populated in a loop (max 3, `map_prealloc_check.go`) | `Map preallocation: %q created with make(map[K]V) (no size hint) and populated inside a loop at %s:%d. Each growth triggers a full rehash (O(N) per rehash, ~log(N) rehashes for N entries). ...` |
| missing-prealloc | slice appended in a loop without `make([]T, 0, N)` (max 3, `prealloc_check.go`) | `Missing preallocation: slice %q appended in loop at %s:%d without make([]T, 0, N). Each append beyond capacity triggers a full copy (O(N log N) total allocations for N iterations). ...` |
| magic-numbers | new integer literals >= 3 (max 5, `magic_number_check.go`; `_test.go` skipped) | `[Magic number detection in %s] Consider extracting these numeric literals into named constants for clarity and maintainability:` + newline + `  Line %d: %s (in %s)` |
| unused-param | parameter never referenced in its function (`unused_param_check.go`) | `%s: parameter '%s' is never used in function '%s' -- if the signature is not an interface/callback contract, consider renaming it to '_' (never delete a parameter: implementations of Shutdown(ctx)/ServeHTTP/handler-adapter contracts fail to compile without it)` |
| test-isolation | `_test.go` adds `os.Setenv`, `os.Args`, std redirection or package-variable writes (max 5 details, `test_isolation_check.go`) | `Test isolation risk: %d new global-state mutation(s) detected in test code. Mutating global state makes tests non-hermetic, order-dependent, and flaky under -parallel.` + newline + `  - %d %s` |
| assertion-presence | `Test*` function in `_test.go` without `t.Error*`/`t.Fatal*`/`require.*`/`assert.*`/`quick.*` calls (max 3, `assertion_presence_check.go`) | `Test function %s contains no assertion calls (t.Error, t.Fatal, require.*, assert.*). A test without assertions passes trivially and provides no verification value. Add meaningful assertions to validate the code under test.` (multi: `The following test functions contain no assertion calls: %s. ...`) |

### Multi-language advisory

| Name | Langs | Fires when | Message |
|---|---|---|---|
| jsts-antipattern | JS/TS | new `==`/`!=`, `var`, `: any`, `as any`, empty `catch`, `@ts-ignore` (`jsts_antipattern_check.go`) | `[JS/TS Anti-Pattern Warning] Detected %d new anti-pattern(s) introduced by this edit:` + newline + `%d x %s - %s` |
| python-indentation | Python / C, deltaGateNew | lines mixing tabs and spaces in indentation | `line %d: mixed tabs and spaces in indentation - this can cause TabError/IndentationError in Python 3. Use only spaces (PEP 8 recommends 4 spaces per level).` (or `lines %s: ... (%d occurrences)`) |
| hardcoded-output | Go, Python, JS/TS | >= 5 literal entries in a dict/object/map literal, switch or if/elif chain returning literals with <= 30 % non-literal values (`hardcoded_output_check.go`) | `large dict literal with %d hardcoded string-to-literal entries - verify this implements real logic, not input memorization` (variants: `if/elif chain with %d hardcoded string comparisons`, `large object literal with %d ...`, `switch statement with %d hardcoded string cases returning literals`, `large map[string]string with %d hardcoded entries`) |
| placeholder-code | Go, Python, JS/TS, Rust, Java, Kotlin, ... | new `panic("not implemented")`, `raise NotImplementedError`, `throw new Error("TODO")`, `unimplemented!()`, ... (`placeholder_check.go`) | `Introduced %d %s of placeholder/stub code (%s). This looks like incomplete implementation — implement the actual logic or remove the placeholder before reporting the task as done.` |
| suppression-directives | Go, Python, JS/TS, Markup | new `//nolint`, `# type: ignore`, `# pragma: no cover`, `# pylint: disable`, `eslint-disable` (`suppression_directive_check.go`) | `Added %d suppression directive(s): %s%s. This silences diagnostic signals instead of fixing the root cause. Consider addressing the underlying lint/type/coverage issue rather than suppressing it.` |

## Other checks on the same write path

Two detectors run through `runPostWriteWarnings` instead of the registry:

- `checkDebugStmts` (`debug_stmt_check.go`): new debug prints - Go `fmt.Print*` and builtin
  `print`/`println`, JS/TS `console.*` and `debugger`, Python `pprint`/`breakpoint()`, Rust
  `dbg!`, PHP `var_dump`/`print_r`/`dump`, Swift `debugPrint`/`dump` - produce
  `[DEBUG STATEMENT WARNING] Detected new debug print statement(s): %s. These are typically
  added during debugging and forgotten. Remove them before completing the task, or use a proper
  logging framework if the output is intentional.`
- `CheckMissingTestCompanionWithFS` (`missing_test_check.go`): a new non-`_test.go` Go file
  with >= 10 substantive lines that adds exported functions while no `*_test.go` exists in the
  directory produces `New file %q has %d substantive lines but no test companion (%s_test.go not
  found in %s/). Consider adding tests for the exported functions to maintain coverage and
  prevent regressions.` (`missingTestMinNewExportedFuncs = 1`, `missingTestMinNewLines = 10`).
  Generated and vendored paths are skipped.

## History

The registry was cut twice (critical-only in `fc5c4aada`, then ten more overlapping/advisory
checks in `1a51b8ef3`) and several stripped detectors were later deleted outright after
false-positive probes (#506-#512). Nothing in `internal/agent/write_integrity.go` references
the removed checks; the small leftover type/const declarations in
`exit_call_check.go`, `exit_path_check.go`, `doc_exported_check.go`, `loop_capture_check.go`,
`struct_tag_check.go`, `receiver_consistency_check.go`, `range_copy_check.go` and
`commented_code_check.go` are unused remnants, not checks. Do not document them as live.
