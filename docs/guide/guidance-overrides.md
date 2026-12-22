# Guidance Stats and Manual Overrides

ggcode ships ~100 built-in detectors that encode assumptions about model behavior (error rushing, attention fragmentation, edit oscillation, ...). Each run records, per model, which detector guidance was delivered or budget-suppressed, so you can see what the harness is doing and switch a misfiring detector off by hand.

## What it records

Every run, detector guidance firings are recorded per model to `.ggcode/memory/guidance-stats.jsonl`:

```json
{"ts":"2026-10-05T12:00:00Z","model":"glm-5.2","tag":"Attention Fragmentation","delivered":1,"suppressed":0}
```

The last delivered text per tag goes to `.ggcode/memory/guidance-hints.jsonl`.

## What it no longer does

Two automatic mechanisms that sat on top of these stats were removed (v1.3.316):

- the **cross-model "stale heuristic" detector** (a tag never delivered to the current model while another model still delivered it was flagged stale, and the flag was written back into the same file as `stale_heuristic` records); switching models in a project was enough to flag a hint stale, and
- the **harness auto-tuner** (a flagged tag, confirmed over two runs and passing a proxy test - whether later runs delivered any hint whose text contained "error" or "fail" - was suppressed for the model across every workspace and persisted to `~/.ggcode/harness-overrides.json`, silently).

Neither had a config key or a user-visible event, and the signal was the hint text, not the run outcome. Older workspaces may still contain `stale_heuristic` lines in `guidance-stats.jsonl`; `/guidance` lists them as history and nothing acts on them.

## Manual overrides

- `/guidance` — per-tag fire/suppress aggregates, per-model split, gated-detector state.
- `/guidance <tag>` — drill down to the exact hint text last delivered for that tag.
- `/guidance suppress <tag>` — block that detector's guidance (writes `~/.ggcode/harness-overrides.json`, pinned `model:"manual"`). Undo with `/guidance reset <tag>`.

The override file is global (your home directory): a suppressed tag stays suppressed in every workspace until you reset it.

## Related

- `internal/agent/guidance_stats.go` — per-run firing stats and the hints file
- `internal/agent/harness_tuning.go` — the manual override store consulted by the guidance budget
- `internal/tui/commands_stats.go` — the `/guidance` command
