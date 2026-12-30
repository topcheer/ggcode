# Write-time checks

After every successful `write_file` / `edit_file` write (and per written
file of `multi_edit_file`, `multi_file_edit`, `multi_file_write`,
`batch_replace`) the agent runs the registered integrity checks on the new
content (`internal/agent/write_integrity.go`, `check_registry.go`). They are
deterministic, run in parallel with a 2 s timeout each, never block the write
and cost no LLM calls.

## How a warning reaches the model

- The file on disk is compared with what was written; a difference produces
  "post-write mismatch: file on disk differs from what was written ..." and
  the checks run against the on-disk content.
- Go content is gofmt-formatted before analysis (the write tools format it
  too), so formatting-only edits do not count.
- Results are sorted `critical` first, then registration order, and only the
  **first warning** is delivered as `[Post-write integrity check]` followed
  by "... and N more integrity warning(s) suppressed (see debug log:
  integrity)". Every warning is logged under the `integrity` debug category
  (`GGCODE_DEBUG=integrity` to see them all).
- Hints travel through `appendGuidance`, so they also count against the
  per-turn guidance budget described in [agent-quality.md](agent-quality.md#guidance-budget-stats-and-overrides).
- Multi-file tools additionally run the debug-statement check
  (`[DEBUG STATEMENT WARNING]`, leftover `fmt.Print`/`console.log`/`debugger`/
  `print`/`pprint`/`dbg!`/`var_dump`/`debugPrint`, test files and
  `testdata/`/`fixtures/`/`mocks/`/`vendor/`/`node_modules/` excluded) and the
  missing-test-companion check (new Go file with substantive lines but no
  `_test.go`, or new exported functions without a test file). Single-file
  edits do not run these two.

## Registered checks

Language column: `any`, `go`, `py`, `jsts`, `markup`, `config`, `ruby`,
`java` (by extension). `crit` = critical severity (sorted first).

| Check | Language | Severity | Flags |
|---|---|---|---|
| `binary-corruption` | any | crit | new NUL bytes |
| `content-loss` | any | crit | edit emptied a non-empty file |
| `merge-conflict-markers` | any | crit | new `<<<<<<<`/`=======`/`>>>>>>>` markers |
| `content-growth` | any | | non-empty line count grew ≥ 5× (from ≥ 10 lines) |
| `edit-blast-radius` | any | | ≥ 60 % of a ≥ 20-line file changed |
| `go-syntax` | go | crit | file does not parse (1 error shown) |
| Go-only AST checks (default severity) | go | | `nil-map-write`, `append-ignored`, `regex-loop`, `nplus1-loop`, `interface-design`, `param-count`, `return-count`, `concurrent-map-access`, `context-leak`, `resource-leak`, `unchecked-type-assert`, `type-switch-exhaustive`, `lock-without-unlock`, `waitgroup-misuse`, `copylock`, `channel-safety`, `slice-bounds-risk`, `nil-deref-after-error`, `empty-error-body`, `range-nil-ptr`, `panic-safety`, `retry-quality`, `deprecated-api`, `interface-compliance`, `printf-format`, `suspicious-comparison`, `value-recv-mutation`, `unsafe-usage`, `init-sideeffect`, `constant-conditional`, `unreachable-code`, `magic-numbers`, `map-prealloc`, `missing-prealloc`, `test-isolation`, `unkeyed-struct`, `unused-param`, `assertion-presence` |
| `race-verify-hint` | go (not `_test.go`) | crit | new `sync`/`chan`/`atomic` primitives, or fewer of them while goroutine launches remain - "Verify with `go test -race ./...`" |
| `sql-injection` | go | crit | string-built SQL |
| `path-traversal` | go, jsts, py | crit | user input joined into a path without containment |
| `python-indentation` | py | crit | new indentation errors |
| `sensitive-json` | go | crit | sensitive-named struct field serialised without `json:"-"` |
| `hardcoded-secret` | any | crit | literal credentials |
| `insecure-patterns` | go, jsts, py | crit | TLS verification disabled, weak crypto, SQL/command/code injection, XSS |
| `jsts-antipattern` | jsts | | see below |
| `http-plaintext` | any | crit | `http://` URLs |
| `logging-intel` | go, jsts | crit | see below |
| `dep-major-bump` | any | crit | see below |
| `dependency-vuln` | any | crit | see below |
| `typosquat` | any | crit | dependency name close to a popular one |
| `new-dep-verify` | any | | new dependency names - `[Dependency Verification] ... Confirm each name exists in the package registry` (slopsquatting guard) |
| `unicode-check` | go, py, jsts, markup, config, ruby, java | | confusable / invisible characters |
| `hardcoded-output` | any | | large literal tables / `if-elif` / `switch` chains returning literals (input memorisation) |
| `suppression-directives` | any | | new `//nolint`, `# type: ignore`, `eslint-disable` directives |
| `placeholder-code` | any | | `TODO: implement`, `not implemented`, `stub here`, ... (3 warnings) |
| `tag-balance` | markup, jsts | | unbalanced tags (delta-gated) |
| `delimiter-balance` | any | crit | unbalanced brackets (delta-gated) |
| `config-syntax` | any | crit | JSON/YAML/TOML parse error (delta-gated) |
| `hardcoded-path` | any | | `/Users/...`, `/home/...`, `/root/...`, `C:\\Users\\...` literals |

Most checks are delta-aware: an instance that already existed in the old
content is not reported again.

## nil-deref-after-error

`internal/agent/nil_deref_check.go`, Go files except `_test.go`. Tracks every
`v, err := ...` assignment inside a function body and flags `v.Field`,
`v.Method()`, `v[i]` or `*v` that appears before the error is handled:

- `if err != nil { ... }` clears the risk only when the then-branch
  terminates (`return`, `panic`, `log.Fatal*`, `os.Exit`, `runtime.Goexit`,
  `t.Fatal*`); `if err == nil` suppresses it inside its branch; `v != nil`
  conjuncts suppress inside their branch; assigning `v = &x` or `v = new(T)`
  clears it.
- Error variables are named `err`, `e`, `errs`, `retErr`, `callErr`, `*Err`,
  `*Error` or `err<digits>`.
- Delta-aware by function, variable and enclosing statement, so only new
  dereferences are reported.

```
[nil-deref-after-error] Pointers dereferenced before error check - may panic:
  - main.go:15: 'r' is dereferenced before an 'if err != nil' check. ...
```

## logging-intel

`internal/agent/logging_intel_check.go`, `.go .js .jsx .ts .tsx`, skipping
`testdata/`, `fixtures/`, `mocks/`, `__mocks__/`, `vendor/`, `third_party/`;
first 256 KiB scanned, at most 5 warnings, delta by normalised call text.

- **Sensitive variable in a log call** (`[LOGGING WARNING] Sensitive variable
  in log call at line N` / `... in console.<method> at line N`): an argument
  that is a bare identifier matching `password`, `passwd`, `secret`, `token`,
  `apiKey`/`api_key`, `accessKey`, `credential`, `privateKey`, `authHeader`,
  `bearer`, `sessionKey`, `clientSecret`, `refreshToken`, `authToken`,
  `accessToken`, `idToken` or `<x>_token|_secret|_password|_apikey`. Go log
  calls are `log.`/`logger.`/`slog.`/`logr.`/`zap.` methods; JS/TS are
  `console.log|error|warn|info|debug`. Mentions inside string literals are
  ignored (template `${...}` expressions count), and so are arguments wrapped
  in `redact(`/`mask(`/`sanitize(`/`scrub(`/`obfuscate(`.
- **`log.Fatal`/`log.Panic` in a non-main Go package**
  (`[LOGGING WARNING] log.Fatal/log.Panic in non-main package.`); `init()`
  functions are exempt.

## jsts-antipattern

`internal/agent/jsts_antipattern_check.go`, `.js .jsx .mjs .cjs .ts .tsx
.mts .cts`, skipping `node_modules/`, `vendor/`, `dist/`, `build/`,
`*.min.js`, `bundle.js`. Counts each pattern in old and new content after
stripping comments and strings and reports the increase:

| Pattern | TypeScript only |
|---|---|
| loose equality `==` / `!=` | no |
| `var` declaration | no |
| `: any` type | yes |
| `as any` assertion | yes |
| empty `catch {}` | no |
| `@ts-ignore` / `@ts-nocheck` / `@ts-expect-error` (comments scanned) | yes |

```
[JS/TS Anti-Pattern Warning] Detected 2 new anti-pattern(s) introduced by this edit:
1 x loose equality ==/!= - Loose equality (== or !=) performs type coercion ...
```

## dep-major-bump

`internal/agent/breaking_change_dep.go`. Manifests are matched by file name:
`go.mod`, `package.json`, `requirements.txt`, `Pipfile`, `pyproject.toml`,
`Cargo.toml`. Dependencies are parsed from both versions; a dependency whose
major version increased is reported:

```
[Major Version Bump] github.com/gin-gonic/gin upgraded v1 -> v2 in go.mod. Breaking changes likely under SemVer. <guidance>
```

`<guidance>` comes from a fixed table keyed on ecosystem, package and the
exact from/to pair (Go: gin 1→2, golang-jwt/jwt 3→4, viper 0→1; npm: react
17→18 and 18→19, next 12→13 and 13→14, express 3→4, typescript 4→5, vite 4→5,
tailwindcss 2→3, vue 2→3; PyPI: django 3→4 and 4→5, flask 1→2, fastapi 0→1,
pydantic 1→2; Cargo: tokio 0→1, actix-web 3→4). Any other bump gets the
ecosystem's generic advice (Go: import path suffix; npm: changelog; PyPI:
release notes; Cargo: `cargo check`/`cargo test`). A Go module appearing
under a new `/vN` path is reported as "module path changed to ..." with the
old and new import prefixes.

## dependency-vuln

`internal/agent/dependency_vuln_check.go`. Same manifest set; only added or
version-changed dependencies are checked. A fixed table of 28 entries
(8 Go, 11 npm, 8 PyPI, 1 Cargo: `golang.org/x/crypto`, `x/net`, `x/text`,
gin, golang-jwt/jwt, dgrijalva/jwt-go, lodash, minimist, handlebars, marked,
node-forge, qs, ws, event-stream, moment, axios, jsonwebtoken, urllib3,
requests, pyyaml, cryptography, jinja2, django, pillow, aiohttp, openssl)
maps a package to its first patched version:

```
[Dependency Vulnerability] added golang.org/x/crypto@v0.30.0 has Critical severity issue (CVE-2024-45337): SSH server authorization bypass via crafted public key. Upgrade to 0.31.0+.
```

Versions are compared numerically; Go pseudo-versions (`v0.0.0-20200302...`)
are never flagged. When none of the changed packages is in the table, the
check reminds instead: `[Dependency Change] N dependency(ies) added in
go.mod - consider running `govulncheck ./...` to check for known
vulnerabilities.` (`npm audit`, `pip-audit`, `cargo audit` for the other
ecosystems). `Pipfile` and `pyproject.toml` are recognised by name but parsed
with the `requirements.txt` line grammar, so TOML entries are not detected.
