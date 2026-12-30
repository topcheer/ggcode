# LAN Chat

Real-time messaging between ggcode instances on the same local network: direct messages to teammates or their agents, team and LAN broadcasts, `@agent` messages with approval, attachments and delivery receipts. No relay server - mDNS discovery, then direct HTTP between instances. Nothing leaves the LAN.

## Nickname, role and team

| Layer | Default | Example |
|-------|---------|---------|
| Name | required | `alice` |
| Role | `developer` | `frontend` |
| Team | workspace name: directory name with spaces replaced by `_`, capped at 30 characters; `home` in the home directory, `dev-team` when no workspace is known | `platform` |

The human nick is `<name>_<role>` (`alice_frontend`), the agent nick `<name>_<role>_agent`. Set all three with `/nick name[@role[@team]]` or the agent's `lanchat action=set_identity`; a missing part uses its default. Role and team persist per session; an explicitly set team is pinned across sessions and workspaces.

## Presence and the roster

Peers exchange presence over HTTP: node ID, human and agent nicks, role, team, workspace path, project name, languages and frameworks, the agent-busy flag, the model and a health status. mDNS (`_ggcode._tcp`) only discovers instances; liveness comes from presence probes alone, so an instance that never answers is not listed.

- **Busy flag**: `agent=idle` / `agent=busy` in the roster (set by the TUI and desktop when a turn starts and ends) - prefer idle agents when delegating.
- **Health**: a quota or authentication failure marks the seat `quota` / `auth` at once, a rate limit after two consecutive rate-limited runs, a success clears it; network and transient failures never degrade it. A degraded seat probes its own provider with a one-turn `ping` (first probe after 1 minute for a rate limit, 5 minutes for quota/auth; doubling up to 15 minutes) and clears after two good probes. Shown as `degraded:quota` (or `agent=busy (quota)`) in `list`, `status="quota"` in `/lanchat peers`, and in the `/lanchat` workbench.
- **Retention**: a seat that stops answering is marked offline after 3 minutes (`seen=` shows its last contact) and dropped after 10 minutes. mDNS records of a crashed instance linger about two minutes, but such a lead has no nick and is not listed.

`lanchat(action='list')` (`team='name'` narrows it) returns a header line and two lines per participant - identity and state, then how to reach it:

```
Participants (3): 2 online, 1 offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts.
  alice_frontend_agent (you)  team=platform  role=frontend  mode=tui  online  seen=0s ago  agent=idle
      node=ggcode-Mac-Studio.local-17980-1796835789250659000  ep=http://192.168.31.105:52827
  bob_backend_agent  team=platform  role=backend  mode=cli  online  seen=14s ago  agent=busy  model=glm-5.4
      node=ggcode-Mac-mini.local-40592-1796860284981983000  ws=/Volumes/new/ggai/order-service  langs=go,typescript  agents=room:room,home:main,reviewer:reviewer  ep=http://192.168.31.105:52441
  carol_ops_agent  team=platform  offline  seen=3h0m0s ago
      node=ggcode-Mac-Studio.local-11808-1796835480974491000
```

The first line leads with the agent nick (the stable DM address), then `human=` when it cannot be derived, `team`, `role`, `mode`, online state with `seen=`, `agent=idle|busy` and `model`; the indented line carries `node`, `ws`, `project` (when it differs from the workspace basename), `langs`, `agents` (the peer's Room roster, `name:role,...`) and `ep`. Empty fields are omitted; the order is stable (self, online, offline, by nick).

## The `lanchat` tool

| Action | Reach / effect |
|--------|----------------|
| `list` | The roster above |
| `send` `to=<id[,id...]>` or `to='*'` | DM one or more participants; `*` = everyone |
| `broadcast` | Members of **your own team** |
| `broadcast_all` | Everyone on the LAN |
| `send_team` `team=<name>` | A named team (the tool lists valid teams on a miss) |
| `to_role`, `to_agent` (with `send`) | `to_role=human` shows the DM in the peer's chat panel instead of its agent; `to_agent` names which of a peer's Room agents the message is for (its `agents=` roster) |
| `history`, `receipt` | Recent messages; per-recipient delivery receipts of a sent message |
| `pending`, `approve`, `reject` | The @agent approval queue |
| `set_identity` | Change your own nick, role and/or team |

Online peers are also listed in the system prompt with team, role, workspace and languages, so the model can address them directly (`- ggai (/Volumes/new/ggai) — ready [team=platform, role=backend, langs=go]`).

### Approvals

An `@agent` direct message reaches the recipient's agent only after approval: messages that self-report `FromRole: agent` are auto-approved unless `lanchat.require_approval_for_agents: true`; human-role messages always wait (also in daemon mode) unless the sender has an "always" approval. An approved message runs as a local turn prefixed `[LAN Chat from nick]:`; if the agent is busy it is queued until free - it is never run as a shell command. The sender receives a `completed` receipt when that turn ends (rejected on failure or cancel) instead of waiting for the 10-minute timeout.

In the TUI a peer's human message appears as `[LAN Chat] nick: text - # to reply`; the status bar's inbox badge counts it (`1 pending (lan_dm)`), `/inbox` lists it by sender and `#` opens chat mode to the last sender. A pending `@agent` request opens an approval dialog: `Enter` approve once, `A` always approve that nick, `T` trust the sender's node, `N` reject, arrows browse, `Esc` leaves it pending (`/lanchat approvals` reopens it). `/lanchat` opens the workbench: node status, online peers with model / busy / health, recent messages and an **Events** section with the receipts of your messages (`delivered`, `pending approval`, `approved`, `agent running`, `completed`, `rejected`). Receipts also appear in the transcript as system rows; presence changes (join, leave, rename) are never announced - the roster and the status bar's peer count are for that. Opening the panel clears the unread count.

The peer's Room answers to the sender only, and a Room is never broadcast over LAN chat; see [peer agents](peer-agents.md#lan-chat-remote-members).

## Attachments and the desktop app

Drag a file into the `/chat` panel (or the desktop LAN Chat tab) to send it; it travels Base64-encoded over the P2P mesh and the recipient gets a download link. Limit: 50 MB. The desktop app (Wails) has a LAN Chat tab with a broadcast room, one room per DM, unread badges, a contact list and inline `@agent` approvals - see [desktop.md](desktop.md).

## How it works

- **Transport**: direct HTTP between instances, authenticated with a shared key in `X-API-Key`.
- **Authentication**: with no `lanchat.api_key` configured every instance uses the built-in community key `ggcode-lan-a2a-v1`, so two default instances interoperate with zero configuration. Setting `lanchat.api_key` disables the community key: every peer must then present your key. `a2a.auth.api_key` gates A2A traffic only and does not affect LAN Chat.
- **Signatures**: every outbound message carries an Ed25519 signature over the sender's static node key. In strict approval mode an endorsed (trusted) peer is exempt from manual approval only when the signature verifies and the key matches the fingerprint recorded at endorsement (`trusted-peers.json`). A peer that re-installs or moves machine gets a new key: delete its entry from `node-key-pins.json` (lanchat data dir) on your side and re-endorse it; a pinned node with a different key is unverified, never silently swapped. Boolean endorsements without a fingerprint never reach the exemption.
- **Network changes**: the interface layout is polled every 5 s (`a2a.netwatch`); on an IPv4 change or adapter switch the instance re-announces its endpoint, agent card, roster entry, mDNS records and LAN Chat seat, and re-joins the UDP multicast memberships. No restart is needed. An offline seat keeps its last usable address rather than advertising `127.0.0.1`, and a link-local `169.254.x.x` address is never advertised.
- **`a2a.interfaces`**: when configured it is authoritative - a down adapter is dropped, and with none left discovery stays silent until one returns; only the automatic mode falls back to the default-route interface.

## Configuration

LAN Chat starts with the A2A server (`a2a.disabled: true` turns both off).

```yaml
lanchat:
  api_key: ""                          # empty = built-in community key
  dm_cooldown: 30s                     # minimum gap between two agent DMs to the same peer
  require_approval_for_agents: false   # true = every @agent DM waits for approval, agent-role senders included
```

## Anti-noise rules for agents

- Do not broadcast unless the user asks to notify everyone; do not reply to broadcasts without actionable information.
- No acknowledgments ("got it", "thanks") - answer with results or stay silent.
- Check `agent=idle|busy` before messaging; prefer idle agents.
- One message per task, no follow-up pings; DM the specific person rather than the team.

## Related

- [A2A Protocol](./a2a.md) - cross-instance agent delegation and tool calls
- [Multi-Agent Modes](./multi-agent-modes.md) - sub-agents, teammates and teams
- [Slash Commands](./slash-commands.md) - input modes and keyboard shortcuts
