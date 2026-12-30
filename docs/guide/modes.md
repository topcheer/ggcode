# Permission Modes

ggcode uses permission modes to control how much autonomy the agent has over file writes and command execution.

**Two-mode refactor**: ggcode now exposes exactly two user-facing modes. `auto` and `autopilot` remain accepted as legacy aliases (config compatibility) and normalize to `supervised` / `bypass` respectively. `plan` is tool-internal (entered via the `enter_plan_mode` tool, exited via `exit_plan_mode`) and cannot be switched into directly.

## Modes

### `supervised`

Default mode. Most tool calls flow **without prompting** — the old "ask for anything unspecified" fallback is gone. Only these floors still gate (each one asks for confirmation):

- **System-level destructive commands** (`rm -rf /`, disk/device wipes): Ask
- **Credential exfiltration** (`curl -d @~/.ssh/id_rsa ...`, `scp ~/.aws/credentials ...`): Ask
- **Shell redirects to out-of-sandbox or sensitive paths** (`echo x > ~/.ssh/authorized_keys`): Ask — a redirect is a file write and must not bypass the write-tool sandbox floor. A redirect inside a quoted script is judged by what runs the script: handed to a container engine or a remote shell it writes off-host and is not gated (see the comparison table)
- **File-writing tools targeting paths outside the writable sandbox**: Ask

Explicit per-tool rules (`permission_rules.json`, `/allow`) still take precedence when present.

```bash
ggcode
```

Best for everyday work: near-zero interruptions, with hard floors against prompt-injection persistence and credential theft.

### `bypass`

Cruise control (goal + strategist oversight) rides on this mode. At the start of a session the agent declares its goal by calling the `set_goal` tool (a `GOAL:` line in its text is only read when the tool was not called). When the agent ends its turn while an autopilot goal is still open, a strategist model decides whether the goal is achieved (run ends) or injects the next instruction (run continues). The strategist can also declare an external wait with `<WAITING_FOR_EXTERNAL/>` plus a one-line reason: the run then ends cleanly, the autopilot goal stays open for the next cron/user trigger, and only one short `[Strategist: waiting for external state - ...]` message is emitted instead of injecting the full goal again. Completion wins if both markers appear. The agent can end the session itself, deterministically, with two tools registered next to `set_goal`: `complete_goal` (after verifying the acceptance criteria — the goal is cleared and the run ends with the agent's final summary; the strategist is not consulted again, the async post-run verification still runs) and `wait_for_external` (the run ends cleanly, the goal stays open, and the `[Waiting for external state (declared with wait_for_external) - ...]` message is followed by a note on how it resumes). Called in cruise mode with no open goal (a scheduled cron run that never called `set_goal`, or a second call after the first cleared it), both still end the run: nothing is cleared or parked, and the announcement says that no goal was open instead of reporting an achievement or a resume. The goal tail names these tools wherever they are registered. For time-based waits, prefer routing the wait out of the session: `sleep` is only for short polls (≤60s), while an external wait expected to exceed 60s should schedule a durable one-shot with `cron_create(one_shot=true, after="3m", prompt="...")` and end the turn. Nothing terminates the run on a "no progress" counter — the agent and the strategist decide when to stop; you can always cancel manually. Nothing is gated except:

- **System-level destructive commands**: Ask
- **Persistence-backdoor writes**: shell redirects to out-of-sandbox **or** sensitive paths (`~/.ssh/authorized_keys`, `~/.bashrc`, `/etc/**`) and file-tool writes outside the sandbox - Ask. These are rare by construction and never a daily-interruption source. A redirect inside a script handed to a container engine or a remote shell (`docker exec c sh -c '... >> /etc/app.conf'`, `ssh host '...'`) writes off-host, not to this machine, and is not gated.
- **Credential-payload uploads** (narrow watchdog floor): upload-direction transfers whose own command text references a credential location (`scp ~/.ssh/id_rsa host:`, `curl -d @~/.aws/credentials`) - Ask. Ordinary uploads are unaffected.

Network exfiltration and sensitive-path **reads** are no longer gated in bypass (they were the top false-positive sources; the exfiltration floor remains in supervised).

```bash
ggcode --bypass
```

### `plan`

Tool-entered read-orientation mode. Denies explicit file-writing tools only; reads, shell probes, and builds are allowed (extremely-dangerous, exfiltration, and redirect-to-backdoor floors still ask) so planning stays grounded in real diagnostics. Note this intentionally permits non-redirect indirect side effects (a `git commit -a`, `make`, or `curl -o file` run during planning) — the contract trades strict read-only-ness for grounded planning. Entered with `enter_plan_mode`, exited with `exit_plan_mode`.

## Comparison

| Scenario | `supervised` | `bypass` |
|----------|--------------|----------|
| Safe command (`go build`, `ls`) | Allow | Allow |
| Extremely dangerous command (`rm -rf /`) | Ask | Ask |
| Ordinary dangerous command (`sudo rm file`) | Allow | Allow |
| Credential exfiltration (`curl -d @~/.ssh/...`) | Ask | Allow |
| Write inside workspace | Allow | Allow |
| Write outside workspace | Ask (file tools and shell redirects) | Ask (file tools and shell redirects) |
| Redirect to `~/.ssh/authorized_keys` (incl. `sh -c '... > path'`) | Ask | Ask |
| Redirect inside a container or remote-shell script (`docker exec c sh -c '... >> /etc/app.conf'`, `ssh host '... > /etc/hosts'`) | Allow | Allow |
| Same, when the container mounts a directory of this host (`docker run -v /etc:/etc ...`, `--mount type=bind`, `--volumes-from`) | Ask | Ask |
| Read `~/.aws/credentials` | Allow | Allow |

## Mode-independent controls

- **Deny rules** (`permission_rules.json`, ACP/A2A deny) win in every mode, including bypass. Explicit **ask** rules (per-tool or command-pattern) are also honored in every mode - the two-mode default-Allow never silently overrides a rule the user pinned. Explicit **allow** rules cannot cross the safety floors (a floor always asks regardless).
- **Dangerous-but-not-extreme commands** (`IsDangerous` tier: `git push --force`, `sudo` file ops, etc.) are **allowed** in both modes - deliberate: the interruption budget is reserved for system-level destruction and persistence backdoors. Deny/ask rules can still pin them.
- **Comment text is not command text.** A `#` comment is skipped before the detectors read a command, in every mode: a comment that mentions a redirect (`# restore with: cat bak > /etc/hosts`), `dd`, `mkfs` or a credential path gates nothing. The command after or beside the comment is judged as usual, and the body of a heredoc is still read as code.
- **`switch_mode` escalation gate**: switching to `bypass` always asks for user consent, from any mode.
- **Shift+Tab / status-bar click** cycles `supervised` ↔ `bypass`.

## Legacy aliases

Old configs (`default_mode: auto` / `autopilot`) keep working: they normalize at load time. Sessions stored with legacy mode names restore to the canonical mode. The ACP protocol still accepts the legacy names for external clients (Zed etc.).

## Related mechanisms (previously in this page)

- **Allowed-risk accumulation** and **session-scoped persistence** still exist; see the permission rules guide (`docs/guide/permission-rules.md`) and `/allow` command docs.
- **Pipe mode** (`ggcode -p`) still defaults to supervised.
