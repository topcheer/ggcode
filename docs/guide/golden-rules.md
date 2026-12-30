# Golden rules

The agent's system prompt (`BuildSystemPrompt` in
`internal/config/config.go`) carries two rules under `## Golden rules`. They
are instructions, not enforced gates; the gates that do enforce behaviour are
listed in [gates.md](gates.md).

1. **Think before acting** - define the problem before the solution. Surface
   assumptions explicitly; if something has multiple interpretations, ask
   rather than guessing, within the `ask_user` rule in Core behavior: ask only
   when a material clarification is needed, the answer changes what happens
   next, and there is no safe best guess. Prefer the simplest approach that
   solves the real problem.

2. **Verification before completion** - every task must have a verifiable
   success condition defined before implementation ("build passes", "existing
   tests pass", "repro path no longer triggers"). Those are the floor, not
   the finish line: for behaviour changes, verification reaches the
   end-to-end real path - reproduce the original triggering scenario and
   prove the change there. Green existing test suites alone do not verify
   new behaviour; a task whose end-to-end verification cannot be defined is
   not yet well-specified.

The same prompt restates these as working habits: prefer small, reversible
changes over broad rewrites; read before editing and inspect results before
claiming success; do fewer things properly instead of rushing; fix the root
cause, not the symptom; preserve existing behaviour, APIs and UX unless a
change was asked for; run the narrowest validation that proves the change,
then widen it with risk; say plainly when something is uncertain or
incomplete instead of guessing.
