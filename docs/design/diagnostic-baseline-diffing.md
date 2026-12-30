# Post-edit LSP diagnostics and baseline diffing

Code: `internal/tool/diagnostic_baseline.go`, `internal/tool/post_edit_diagnostics.go`.
Callers: `edit_file.go`, `write_file.go`, `multi_edit.go`, `multi_file_write.go`,
`multi_file_tools.go`, `batch_replace.go`.

Every file-writing tool runs the same two-step sequence when an LSP server is configured for
the workspace (`lsp.ResolveServerForWorkspace`):

1. **Before writing**: `CaptureDiagnosticBaseline(workingDir, path)` fetches the file's current
   diagnostics (`lsp.Diagnostics`, `baselineDiagTimeout = 150 ms`) and stores a per-path
   snapshot in memory (`diagBaselines`, keyed by path, consumed on first use). Skipped when the
   feature is off, the path is not a source file, or no server resolves.
2. **After writing**: `postEditDiagnostics(workingDir, path)` fetches diagnostics again
   (`postEditDiagTimeout = 800 ms`) and calls `diffAgainstBaseline`.

## Diff rule

Diagnostics are matched on `(severity, trimmed message)`, not on line numbers, so an insert at
the top of the file does not turn pre-existing issues into "new" ones. Counts are kept per
key: a file with two `unused variable` warnings before and three after reports one new
diagnostic. Whatever is left in the baseline counts as resolved.

- No baseline (first edit, server was down, capture timed out): the full current list is
  shown via `formatDiagnostics` - the pre-feature behaviour.
- Baseline present: `formatNewDiagnostics` emits
  `[New Diagnostics — introduced by this edit]` with `New errors (N):` (max 10 shown),
  `New warnings (N):` (max 5), `New info/hints (N):` (max 5), each as `  L<line>: <message>`,
  followed by `Fix these new issues to ensure the code compiles correctly.` when errors or
  warnings exist. Resolved issues are reported as
  `[Diagnostic Baseline — no new issues. This edit resolved %d pre-existing diagnostic(s).]`
  or `(Also resolved %d pre-existing diagnostic(s).)`.
- If `lsp.Diagnostics` fails (other than "not ready"), the baseline for that path is cleared
  so the next edit does not diff against a stale snapshot.

## Cross-file follow-ups

Regardless of the baseline, `postEditDiagnostics` appends:

- `[Cross-file Diagnostics — sibling files in same package]` - errors/warnings in other files
  of the same directory (max 5 errors, 3 warnings, 5 infos), ending with
  `Sibling files in this package report errors. These may pre-date your edit — check whether
  they reference symbols you changed before fixing.`
- `[Cross-package Diagnostics — files in other packages that import this package]` - same
  shape for the files returned by `lsp.CrossPackageDiagnostics`, ending with the matching
  "may pre-date your edit" note.

## Toggle

`postEditDiagEnabled` is a package variable defaulting to `true`; there is no config key or
env var bound to it (tests flip it directly). Debug categories: `diag-baseline`, `post-edit-diag`.
