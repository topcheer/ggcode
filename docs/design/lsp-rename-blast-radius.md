# LSP rename blast-radius warning

Code: `applyLSPFileEdits` in `internal/tool/lsp.go`, used by the `lsp_rename` tool.

`lsp_rename` asks the LSP server for workspace edits and applies them with
`applyLSPFileEdits(edits, sandboxCheck)`: every path is checked against the sandbox policy
(`error: path not allowed by sandbox policy: %s`), rewritten atomically file by file, and the
tool result lists one line per file, `path (N edits)`, under `Applied workspace edits:`.

When the number of written files is `>= renameBlastRadiusThreshold` (3) the result is prefixed
with:

```
WARNING: High blast-radius rename -- 5 files changed (12 total edits).
This rename touched many files. Verify all changes are correct before proceeding.
```

The threshold is a constant, not configurable; the warning is advisory, the edits are already
applied when it appears.

Tests: `TestApplyLSPFileEdits_BlastRadiusWarning` (4 files -> warning),
`TestApplyLSPFileEdits_NoWarningForSingleFile` (`internal/tool/lsp_test.go`).
