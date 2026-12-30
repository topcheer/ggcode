# Write-time checks

After every successful `write_file` / `edit_file` write - and per written file of `multi_edit_file`,
`multi_file_edit`, `multi_file_write`, `batch_replace` - ggcode runs 66 deterministic checks on the new
content (`internal/agent/write_integrity.go`, `check_registry.go`). No LLM cost, a 2 s timeout per check,
the write itself is never blocked. Go content is checked after `gofmt`, so formatting-only edits stay silent.

## What you see

```
[Post-write integrity check]
<one warning>
... and 3 more integrity warning(s) suppressed (see debug log: integrity)
```

- One warning per write: results are sorted critical first, then registry order, and only the first is shown.
- Every warning is in the debug ring (`debug_log` with `category="integrity"`) and, when debug logging is on
  with `GGCODE_DEBUG=1`, in the debug log file.
- If the file on disk differs from what was written, the text starts with
  `post-write mismatch: file on disk differs from what was written ...`; the checks ran on the on-disk content.
- The warning rides the tool result through the per-turn guidance budget
  ([agent-quality.md](agent-quality.md#guidance-budget-stats-and-overrides)).
- Multi-file tools additionally run the `[DEBUG STATEMENT WARNING]` check (leftover `fmt.Print`,
  `console.log`, `debugger`, `pprint`, `dbg!`, ...) and the missing-test-companion check (a new Go file or new
  exported functions with no `_test.go`); single-file edits do not.

## What is checked

Most checks are delta-aware: only instances new in this edit are reported. Trigger, language scope and exact
message of every check: [write-integrity-checks.md](../design/write-integrity-checks.md).

| Group | Checks |
|---|---|
| File integrity | `binary-corruption`, `content-loss`, `merge-conflict-markers`, `content-growth` (non-empty lines ≥ 5×), `edit-blast-radius` (≥ 60 % of a ≥ 20-line file), `go-syntax`, `unicode-check`, `delimiter-balance`, `config-syntax`, `tag-balance`, `hardcoded-path` |
| Security (critical) | `hardcoded-secret` (`[SECURITY WARNING]`), `insecure-patterns`, `http-plaintext`, `sql-injection`, `path-traversal`, `sensitive-json`, `logging-intel` (`[LOGGING WARNING]`), `race-verify-hint`, `typosquat` (`[Supply Chain Alert]`), `new-dep-verify` (`[Dependency Verification]`) |
| Dependency manifests | `dep-major-bump` (`[Major Version Bump] <pkg> upgraded v1 -> v2 in go.mod. ...` with a migration hint for known from/to pairs) and `dependency-vuln` (`[Dependency Vulnerability] ... Upgrade to X+.` against a fixed CVE table; Go pseudo-versions are never flagged), both for added or changed dependencies in `go.mod`, `package.json`, `requirements.txt`, `Pipfile`, `pyproject.toml`, `Cargo.toml`. When no changed dependency is in the CVE table: `[Dependency Change] N dependency(ies) added in <file> - consider running `govulncheck ./...` (or `npm audit`, `pip-audit`, `cargo audit`)`. |
| Go crashes and races | `nil-map-write`, `concurrent-map-access`, `context-leak`, `resource-leak`, `unchecked-type-assert`, `type-switch-exhaustive`, `lock-without-unlock`, `waitgroup-misuse`, `copylock`, `channel-safety`, `slice-bounds-risk`, `nil-deref-after-error`, `empty-error-body`, `range-nil-ptr`, `panic-safety`, `retry-quality`, `init-sideeffect`, `constant-conditional`, `unreachable-code`, `unsafe-usage`, `interface-compliance`, `deprecated-api`, `printf-format`, `suspicious-comparison`, `value-recv-mutation`, `unkeyed-struct` |
| Design and tests (advisory) | `append-ignored`, `interface-design`, `param-count`, `return-count`, `regex-loop`, `nplus1-loop`, `map-prealloc`, `missing-prealloc`, `magic-numbers`, `unused-param`, `test-isolation`, `assertion-presence` |
| Other languages | `jsts-antipattern` (`[JS/TS Anti-Pattern Warning]`: `==`, `var`, `any`, empty `catch`, `@ts-ignore`), `python-indentation`, `hardcoded-output`, `placeholder-code`, `suppression-directives` |

## How to react

Fix the flagged code and write again; a delta-aware check stays silent once the instance is gone. Suppressed
warnings are in the debug ring (`debug_log` with `category="integrity"`). Example:

```
[Post-write integrity check]
[Major Version Bump] github.com/gin-gonic/gin upgraded v1 -> v2 in go.mod. Breaking changes likely under SemVer. Gin v2 changes middleware behavior and context API. Review the migration guide at https://github.com/gin-gonic/gin/releases.
```
