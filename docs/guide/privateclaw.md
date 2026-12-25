# PrivateClaw (relay sessions)

PrivateClaw is ggcode's phone / desktop companion channel: a **relay session**
pairs this workspace with one or more PrivateClaw apps over a WebSocket relay
(`relay.privateclaw.us` by default). The session is created here, the **invite
link** is scanned on the phone, and everything the agent outputs is mirrored to
the paired apps.

PrivateClaw is not a daemon with ports or logs to manage. It is an in-process
IM adapter (`platform: privateclaw`) with one adapter-level setting (the relay)
and a list of **relay sessions**. The `/pc` page manages those sessions.

## The invite link is a credential

An invite link (`privateclaw://connect?payload=…`) embeds the session key.
Anyone holding it can join the session. The `/pc` page therefore shows it in
exactly one place - the QR dialog - and never in the list, a toast, the status
line or the transcript. `c` in that dialog copies the link; `esc` closes it.
Closing a session revokes its link.

Sessions persist in `~/.ggcode/im-pc-sessions.json` (mode `0600`, keys
included). Do not paste that file or an invite link into chat logs.

## `/pc` — the sessions page

Open it with `/pc` (alias `/privateclaw`), from the command palette
("PrivateClaw sessions") or from the `/inspector` hub.

One row per relay session: `●` active, `◐` waiting for the first app to join,
`○` expired; the label (or `(unnamed)`), a short id, `1:1` or `group session`,
the participant count, the expiry and whether this workspace is bound to it.
The title bar carries the relay host and the adapter state (`not running`,
`idle`, `connecting`, `connected`, `error: …`, `disconnected`). The detail pane
shows the full session id, label, state, mode, participants, expiry and
binding.

| Key | Action |
|---|---|
| `↑` `↓` / type | Move / filter by label or id |
| `enter` | Bind this workspace to the session (confirm first when it is already bound: unbind) |
| `n` | New session: label + `Group session` toggle, `ctrl+s` creates it on the relay |
| `q` | Invite QR for the selected session (the only place the invite link is visible) |
| `R` | Renew the session on the relay (extends the expiry) |
| `x` | Close the session after a confirmation; the workspace is unbound from it |
| `r` | Refresh the list (memory only; the list also polls every 3 s) |
| `esc` | Close the page |

A new session opens its invite QR as soon as the relay confirms it. Create,
renew and close talk to the relay (30 s dial + 10 s ready + 30 s request
timeouts) and run off the UI thread; a second operation while one is in flight
is refused ("PrivateClaw operation already in progress"). Listing and the
invite QR work offline. Every failure is one status line - a relay timeout
reads as the friendly timeout text, never as the raw relay frame.

### Binding

`enter` binds the workspace to the session: the adapter is bound to the
workspace (so it autostarts on later launches) and the session is selected on
it. A persisted binding under the implicit `_pc_builtin` adapter autostarts the
builtin adapter on the next launch. Closing a session also clears the
selection, even when the relay call fails; a close that cannot reach the relay
keeps the session (retry later) but still unbinds the workspace.

An adapter is bound to **one workspace at a time** (the `/im` rule): binding
it here replaces its binding to another workspace, and a live session in that
other workspace notices the change and stops its adapter. When the bind fails
here because the session selection could not be written, the workspace binding
this bind made is rolled back and the adapter is brought back running and
unbound, so the retry goes through; the error says if undoing that failed
(the adapter may stay bound to this workspace) or if the adapter could not be
restarted afterwards (it is unbound and stopped - that path always leaves the
adapter stopped). The binding the other
workspace had is **not** restored in that case: the bind replaced it before the
session selection was written, and the rollback has no copy to put back. After
a failed cross-workspace bind, bind again in the other workspace to restore its
binding.

## Configuration

PrivateClaw works with zero configuration: without an `im.adapters` entry the
page starts the implicit `_pc_builtin` adapter against the default relay. For
a custom relay or label, add an adapter entry:

```yaml
im:
  adapters:
    privateclaw:
      enabled: true
      platform: privateclaw
      extra:
        relay_base_url: wss://relay.example.com   # or relay_url; default wss://relay.privateclaw.us/ws/provider
        provider_label: ggcode                     # shown to the app
        session_ttl_ms: 604800000                  # 7 days
        welcome_message: Connected to ggcode
```

| Key (`extra.`) | Meaning |
|---|---|
| `relay_base_url` | Relay base URL (`ws://`, `wss://`, `http://`, `https://` or bare host); the provider socket is `<base>/ws/provider`, alias `relay_url` |
| `provider_label` | Provider name the app shows (default `ggcode`) |
| `session_ttl_ms` | Session lifetime for new and renewed sessions (default 7 days) |
| `welcome_message` | Sent to an app when it joins |

The CLI can add the entry for you: `ggcode im config add --platform privateclaw`
(see [IM Integration](./im-integration.md)). `ggcode im share` is a stub - use
`/pc` to create and share a session.

### Relay URL override (tests and self-hosted relays)

`GGCODE_PC_RELAY_BASE_URL` (environment) replaces the default relay URL -
`wss://relay.privateclaw.us` - for every adapter that has no `relay_base_url`:
the implicit `_pc_builtin` adapter and a configured entry that leaves the key
out. The same forms as `relay_base_url` are accepted (`ws://`, `wss://`,
`http://`, `https://` or a bare host), and a configured `relay_base_url` still
wins. The `/pc` status line shows the override's host. It exists so the test
suite and a self-hosted relay never have to reach the public relay; it is not
a user setting:

```bash
GGCODE_PC_RELAY_BASE_URL=http://127.0.0.1:8080 ggcode
```

## Limits

- Renaming a session, kicking a participant and editing the adapter config
  from `/pc` are not implemented; edit the adapter under `/im` (the entry must
  exist in `im.adapters`).
- The builtin adapter dials the public default relay unless
  `GGCODE_PC_RELAY_BASE_URL` overrides it; to use another relay as a setting,
  point a configured adapter's `relay_base_url` there.
