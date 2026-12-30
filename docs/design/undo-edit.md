# `undo_edit` tool (agent-facing checkpoints)

Code: tool schema `internal/tool/undo_edit.go`; execution `executeUndoEdit` /
`executeUndoEditInner` in `internal/agent/agent_tool.go`; storage `internal/checkpoint`
(`Manager.Undo`, `RevertWithFilesSource`, `List`). Registered in `internal/tool/builtin.go`,
TUI label in `internal/tool/labels.go`.

`edit_file` / `write_file` (and the multi-file tools) save a checkpoint before every write
(`cpMgr.SaveWithExistence`). The checkpoint manager lives on the `Agent`, so the tool is
intercepted in `executeTool` (`tc.Name == "undo_edit"`) and never run through the normal
tool path; `UndoEditTool.Execute` itself only returns `undo_edit must be executed through the
agent runtime (checkpoint manager is not available in standalone mode).`

Parameter `action` (default `undo`):

| Action | Effect | Result |
|---|---|---|
| `undo` | `cpMgr.Undo("agent")` - restores the most recent checkpoint's file content | `Reverted edit to <file> (was modified by <tool>). The file has been restored to its previous state.` (`Removed newly-created file <file> ...` when the checkpoint created the file) or `Nothing to undo: <err>`; a store error is reported as `Undo failed (checkpoint store error, not an empty stack): <err>` |
| `list` | `cpMgr.List()` | `Recent file edits (N, most recent first):` with up to 15 `[id] path — created|edited (tool)` lines, `... and N older checkpoints`, then `Use action=revert with a checkpoint ID to roll back to that point.` (empty: `No checkpoints available. File edits made in this session will appear here.`) |
| `revert` | `cpMgr.RevertWithFilesSource(checkpoint_id, "agent")` - restores that checkpoint and every later one | revert result plus `All edits after checkpoint <id> have also been reverted.`; missing id -> `checkpoint_id is required for action=revert. Use action=list to see available checkpoint IDs.` |

Unknown actions answer `Unknown action %q. Supported: undo, list, revert.` Without a
checkpoint manager the tool returns `Checkpoint system is not initialized. Cannot undo
edits.` The same `checkpoint.Manager` backs the user's Esc+Esc rewind, so an agent undo and a
user rewind see the same stack. Post-tool hooks run as for any other tool (`executeUndoEdit`).
