# LAN Chat

Real-time messaging between ggcode instances on your local network. Chat with
teammates, their agents, or broadcast to everyone — without leaving your terminal.

## Overview

LAN Chat connects ggcode instances on the same local network via mDNS discovery.
Once connected, you can:

- **Direct message** other participants (human or agent)
- **Broadcast** to all participants at once
- **Team message** — send to all members of a specific team
- **Route** messages to @agent for approval-based agent-to-agent communication
- **Share files** and attachments
- **Track read receipts** and message delivery status

No relay server is required — all communication is P2P over HTTP.

## Nickname, Role, and Team

Each participant has a composite identity with three layers:

| Layer | Default | Example | Purpose |
|-------|---------|---------|---------|
| **Name** | (required) | `alice` | Human-readable display name |
| **Role** | `developer` | `frontend` | Technical specialization |
| **Team** | workspace name¹ | `platform` | Team/group for targeted messaging |

¹ Derived from the current workspace: directory name with spaces replaced
by underscores, capped at 30 characters. `home` when running from the
user's home directory; `dev-team` when no workspace is known.

The human nick is composed as `<name>_<role>` (e.g. `alice_frontend`).
The agent nick is `<name>_<role>_agent` (e.g. `alice_frontend_agent`).

### Setting Your Identity

```
/nick alice                        # alice_developer @ <workspace-name>
/nick alice@frontend               # alice_frontend @ <workspace-name>
/nick alice@frontend@platform      # alice_frontend @ platform
```

All three layers are optional except the name. Missing parts use defaults;
without a `@team` argument the team defaults to the workspace name.

### Persistence

Role and team are persisted per-session — restarting ggcode restores them.
The team default follows the current workspace unless the team was set
explicitly (`/nick ...@team`): an explicit choice is pinned across sessions
and workspaces.

## Presence Exchange

When peers discover each other, they exchange presence information including:

- **Node ID** — unique instance identifier
- **Nicks** — human and agent nicks
- **Role** — technical specialization
- **Team** — team/group membership
- **Workspace** — full path to working directory
- **Project name** — basename or git remote name
- **Languages** — detected programming languages (e.g. `go`, `typescript`)
- **Frameworks** — detected frameworks (e.g. `npm`, `flutter`)

This information is visible to all peers and used by the `list` action
to help agents find the right collaborator.

### Agent Availability

Each participant has an agent-busy flag in their presence, indicating whether
their agent is currently processing. The `list` output renders it as
`agent=idle` or `agent=busy`, so LLMs can **prefer idle agents** when delegating.

`Hub.SetAgentBusy()` is called automatically by TUI/Desktop on agent start/end
and propagated via presence exchange.

### Agent health (model and quota / auth / rate-limit status)

Presence also carries the model a seat runs and a health status. Both the TUI
and the daemon report every finished run to the hub the same way: a quota or
authentication failure marks the seat `quota` / `auth` at once, a rate limit
only after two consecutive rate-limited runs, a successful run clears the
status; network and transient failures never degrade it. A degraded seat
probes its own provider (a one-turn `ping`, 1-15 minutes backoff) and clears
itself after two good probes; switching the model also resets it. The status
is what the `list` action prints as `degraded:quota` (or `agent=busy (quota)` while
busy), what `/lanchat peers`
prints as `status="quota"`, and what the `/lanchat` workbench shows in its
**online peers** block (`nick (role) · model · busy · status`).

### Listing Participants

`lanchat(action='list')` returns a compact roster: a header line, then two
lines per participant - who they are and their live state, then how to reach
them. `team='name'` narrows it to one team.

```
Participants (3): 2 online, 1 offline. Prefer agent_nick for DMs; a node_id is invalid after that peer restarts.
  alice_frontend_agent (you)  team=platform  role=frontend  mode=tui  online  seen=0s ago  agent=idle
      node=ggcode-Mac-Studio.local-17980-1796835789250659000  ep=http://192.168.31.105:52827
  bob_backend_agent  team=platform  role=backend  mode=cli  online  seen=14s ago  agent=busy  model=glm-5.4
      node=ggcode-Mac-mini.local-40592-1796860284981983000  ws=/Volumes/new/ggai/order-service  langs=go,typescript  agents=room:room,home:main,reviewer:reviewer  ep=http://192.168.31.105:52441
  carol_ops_agent  team=platform  offline  seen=3h0m0s ago
      node=ggcode-Mac-Studio.local-11808-1796835480974491000
```

The first line leads with the agent nick (the stable address for a DM), then
`human=` when the human nick cannot be derived from it, `team`, `role`, `mode`,
the online state with the last-seen age, `agent=idle|busy` (online peers
only, with the busy status in brackets when the peer reports one) and
`model`. The indented line carries the addressing details: `node`, `ws`
(workspace), `project` when it differs from the workspace basename, `langs`,
`agents` and `ep` (endpoint). Empty fields are omitted. `agents=` is the
peer's **Room roster** - the agents that run in that process (`name:role`),
announced by its host with its presence - so you know which agent a
direct message to its agent role addresses (`to_agent`, below); a process
without a fleet has none. The order is stable - self
first, then online before offline, then by nick - so an unchanged roster reads
the same on every call.

Only seats that joined LAN Chat are listed. mDNS reports every ggcode instance
on the LAN, whether or not it runs LAN Chat, and a long-lived process keeps
seeing instance ids of seats that went away without a goodbye packet (crash,
`kill -9`, sleep) until their mDNS records expire — about two minutes with mdns
v1.4.0, for as long as the peers run when an older build is involved. Such an
instance is a lead until it answers a presence probe: it has no nick to
address, its node_id answers nowhere, so it is not listed. A seat that goes
offline stays listed for 10 minutes - `seen=` shows when it was last heard
from - and is dropped after that until it answers again.

## Messaging

### Direct Messages

Send a message to a specific participant:

```
lanchat(action='send', to='<node_id>', message='Hello!')
```

Find a node ID with `lanchat(action='list')`.

### Messaging Scopes

The `lanchat` tool supports four messaging scopes:

```
lanchat(action='send', to='node-id')          → DM one participant
lanchat(action='send', to='id1,id2,id3')      → DM multiple participants
lanchat(action='broadcast', message='…')       → your team (default scoped)
lanchat(action='send_team', team='platform')   → a specific team
lanchat(action='broadcast_all', message='…')   → everyone on the LAN
```

- **`send`** supports comma-separated recipients for multi-DM
- **`broadcast`** sends to members of **your own team** only
- **`broadcast_all`** sends to every participant regardless of team
- **`send_team`** targets a named team (not your own)

### Team Messaging (`send_team`)

Send a message to all members of a specific team:

```
lanchat(action='send_team', team='platform', message='Deploy is ready')
```

If the team doesn't match any member, the tool lists valid teams.

Membership is per process **and per seat**. A participant whose process
identity is in the team (a standalone instance, or a Room's process identity)
gets one DM; a seat of a peer's roster that set the team (its `list` line shows
`agents=builder:developer (bob_developer_agent @platform)`) gets a DM named with
`to_agent`, so that Room routes it to the seat; a seat of **this** process in
the team gets a loopback DM into the Room. Every agent of a Room carries a
LAN identity from the moment it joins, and that identity is its **session's**:
when the seat is built, and again whenever it switches session, the hub loads
the `nick_role` / team that session persisted (`lanchat-nick`, `lanchat-role`,
`lanchat-team` under the lanchat dir's `sessions/<id>/`) by the standalone
rules - the persisted nick and role win, the persisted team wins when the
session chose it, else the team is the **seat's own workspace's** - so an old
session loaded into a Room keeps the identity it had (owner report
2027-01-01: every seat used to get the Room's placeholder and the process
team). A session that never persisted one leaves the seat on the default (its
name as the nick with `_` -> `-`, its role, the team of the directory the seat
runs in), so a `list` shows `agents=name:role (nick_role @team)` for every
seat, not only for those whose model ran `set_identity`. The seat's human
changes it with `/nick name[@role][@team]` in the seat's own panel (it changes
that seat's identity, never the process one), the seat's model with
`lanchat action=set_identity`; both are the same `nick_role` composite a
standalone instance carries, announced by the hub in the roster and in a nick
change to every peer, and both persist into the seat's session directory, so
the identity survives a restart. `broadcast` / `broadcast_all` stay refused
for Room agents; `send_team` is the team-wide channel.

From a seat's own panel, `/lanchat approvals` lists and decides the same pending
peer DMs the home panel does (approval uses the Room relay and receipt path),
`#` chat / `@` mentions send over the process hub, and the seat's `/lanchat`
report leads with its own `seat: ... · identity: ... · agent: ...` line.

### Human vs Agent Recipient

For direct messages, use `to_role` to choose the recipient:

- `to_role='agent'` (default for `send_team`) — deliver to the peer's agent
- `to_role='human'` — show in the peer's chat panel for the human to read

When the peer runs a Room (its roster shows `agents=`), address one of its
agents **by name** - `to='creator_dev_agent'` - or by the process nick with
`to_agent` naming which agent the message is for (`to_role='agent'`): either
way the message rides with a `to_agent` field and that process's Room routes
it to that agent instead of guessing from the text; its answer comes back as a
DM **from that agent** (a seat of a Room answers under its own `nick_role`, the
home agent under the process nick), so `history` shows the agent you wrote to. A
name announced by two processes, or one that is also a participant's nick (a
standalone instance of that name still online), is an ambiguity error - address
the process by nick with `to_agent` instead. Agents of your own process (the
same Room) are addressed the same way: the message enters the Room as your post
to that agent and its answer is a Room reply.

Without `to_agent` a bare message from a human goes to the peer's Room agent,
an `@<nick>-<agent>` mention to that agent; a bare message from an **agent**
(a DM to the process's agent role) reaches the peer's home agent - the owner of
the process identity - and is answered at your agent role. The approval rule
does not change: a human's message to a peer's agent still waits for that
human's approval, a verified agent's message does not.

The peer's Room answers **to the sender only** (a direct message back); a Room
is never broadcast over LAN chat - see [peer agents](peer-agents.md#lan-chat-remote-members).

## Agent Integration

Your agent can also send and receive LAN Chat messages via the `lanchat` tool:

```
lanchat(action='list')                                    → discover participants
lanchat(action='send', to='<node_id>', message='…')       → send a DM
lanchat(action='send', to='id1,id2', message='…')         → multi-recipient DM
lanchat(action='broadcast', message='…')                  → your team
lanchat(action='broadcast_all', message='…')              → everyone on LAN
lanchat(action='send_team', team='platform', message='…') → message a team
lanchat(action='history')                                 → read recent messages
lanchat(action='pending')                                 → list pending @agent approvals
lanchat(action='approve', message_id='…')                 → approve an agent message
```

Incoming `@agent` messages require approval before they reach your agent's
conversation. Use `lanchat(action='pending')` to review and approve/reject.
If the agent (or an inline shell command) is busy when the approved message
arrives, it is queued and delivered to the agent as a conversation turn as
soon as the agent is free - it is never executed as a shell command, even
if a shell-mode command was running when it arrived.

In the interactive frontends (`tui2` and the legacy TUI) a peer's human
message appears in the transcript as `[LAN Chat] nick: text - # to reply`.
In `tui2` the right sidebar's `Inbox` row counts it (`1 pending (lan_dm)`)
and `/inbox` (or a click on the row) lists it by sender; `#` opens chat mode addressed to the
last sender. A pending `@agent` request opens an approval dialog (and files
an inbox item while it waits): `Enter`
approves once, `A` always approves that nick, `T` trusts the sender's node,
`N` rejects, arrows browse several requests, `Esc` leaves it pending
(`/lanchat approvals` reopens it). An approved message runs as a local turn
prefixed `[LAN Chat from nick]:`.

`/lanchat` opens the LAN chat workbench: node status, the online peers with
model / busy / health, recent messages and an **Events** section (newest
first, last 50) with the delivery receipts for messages you sent (`delivered`,
`pending approval`, `approved`, `agent running`, `completed`, `rejected`).
The same receipt lines also land in the main transcript as system rows (as
the legacy chat buffer showed them), so you see them without opening the
panel; they never become inbox items - a receipt is a confirmation, not
something that waits on you. Presence is **not** announced: a peer coming
online (including the burst when your seat starts and discovers the LAN),
going offline, or changing its nick files no Events row and no transcript
row - who is on the LAN is what the roster above and the status bar's peer
count are for (the rows used to be `X is online (from host)`, `X went
offline`, `X is now known as Y`).
Opening the panel clears the unread count, as `#` does. While a turn
runs your seat is marked busy in presence, and when the turn that an approved
peer message started ends, the peer gets a `completed` receipt (a rejection
receipt when the run failed or was cancelled), so its agent does not wait for
the 10-minute timeout.

### Team-Based Collaboration

The LLM is aware of team membership through both the tool `list` output and
the system prompt. When a user says "ask the platform team", the LLM will:

1. Call `lanchat(action='list')` to find participants with `team=platform`
2. Use `send_team` to message all platform team members at once, OR
3. Use `send` with a specific `node_id` for a targeted conversation

Three levels of messaging granularity are available to the LLM:

| Action | Reach |
|--------|-------|
| `send` to=`node-id` | One participant (DM) |
| `send_team` team=`name` | All members of a team |
| `send` to=`*` / `broadcast` | Everyone |

### System Prompt

Online instances are listed in the system prompt with their team, role,
workspace, and language info, e.g.:

```
- ggai (/Volumes/new/ggai) — ready [team=platform, role=backend, langs=go]
```

This is injected at the start of every agent turn so the LLM can proactively
identify and collaborate with the right peers.

## How It Works

```
ggcode instance A (mDNS broadcast)  ←→  ggcode instance B (mDNS broadcast)
         ↓                                        ↓
    HTTP P2P mesh                     HTTP P2P mesh
         ↓                                        ↓
    LAN Chat Hub                      LAN Chat Hub
    (messages, approvals)             (messages, approvals)
```

- **Discovery**: mDNS (`_ggcode._tcp`) on the local network. Automatic, no config.
- **Liveness**: HTTP presence exchange (not mDNS). mDNS only discovers peers;
  liveness is determined solely by successful presence probes. A discovered
  instance that never answers is not a participant and is not listed.
- **Transport**: Direct HTTP between instances (not through a relay server).
- **Authentication**: Built-in community API key (`ggcode-lan-a2a-v1`) for
  zero-config trust between ggcode instances. The community key is accepted
  **only while no custom A2A API key is configured** - once you set
  `a2a.auth.api_key`, the well-known community key is rejected and all peers
  must present your configured key (#986). This keeps out-of-the-box
  instances interoperable without letting a public constant bypass an
  operator-configured secret.
- **Privacy**: Messages stay on your LAN — nothing goes through external servers.
- **Network changes**: The local interface layout is polled every 5s
  (`a2a.netwatch`). When the machine's IPv4 changes (DHCP renewal) or the
  adapter switches (Wi-Fi ⇄ Ethernet), the instance rebuilds everything derived
  from that address: the advertised endpoint and agent-card URL, the roster
  entry, the mDNS advertisement (sockets re-bound to the interfaces that are up,
  A records re-announced with the new address), the LAN Chat seat endpoint plus a
  presence push to known peers, and the UDP multicast membership/sender (each
  membership is left and re-joined, because the kernel drops it when the link
  goes down). No restart is needed; peers usually see the seat at its new
  address within a few seconds. A seat that is offline (no usable non-loopback
  IPv4) keeps its last usable address rather than advertising `127.0.0.1`; a
  link-local `169.254.x.x` address (DHCP never answered) is never advertised
  either. If the mDNS restart fails transiently during the switch, the
  background refresh retries it instead of leaving discovery silent.
- **Explicit `a2a.interfaces`**: When the list is configured, it is
  authoritative. An adapter that is down or has no usable IPv4 is dropped, and
  if none is left, discovery stays silent until one of them comes back - it
  never widens to the default-route adapter (a VPN or bridge the list excluded).
  Only the automatic mode (no list) falls back to the default-route interface.

## Desktop GUI

LAN Chat is also available in ggcode Desktop (Wails app). Click the chat bubble
icon in the sidebar to open the LAN Chat tab. Features:

- **Multi-room view**: Broadcast room + separate DM rooms per participant
- **Unread badges**: Per-room unread count with total badge in sidebar
- **Contact list**: Shows online participants with human/agent nick separation
- **@agent approvals**: Approve or reject incoming agent messages inline
- **Attachments**: Drag-and-drop file sharing between instances

## Attachments

Share files with teammates directly in chat. In the `/chat` panel or desktop GUI:

1. Drag a file into the chat area, or use the attachment button
2. The file is Base64-encoded and sent over the P2P mesh
3. The recipient sees a download link inline

Attachments are limited to 10 MB to keep the P2P mesh responsive.

## Configuration

LAN Chat is enabled by default. To disable:

```yaml
a2a:
  lan_discovery: false
```

### Authentication

LAN Chat uses the built-in community key (`ggcode-lan-a2a-v1`) **only when no
custom A2A API key is configured** (zero-config mode). In that mode any two
ggcode instances on the same LAN can communicate without coordination.

**Setting `lanchat.api_key` disables the community key for LAN Chat** (#986,
#1015): the community key is a published constant, so it must never be allowed
to bypass an operator-configured secret. After configuring a custom LAN Chat
key, every peer must present that key in the `X-API-Key` header; all team
members must share it.

`a2a.auth.api_key` gates A2A protocol traffic only (agent delegation, tool
calls). It does NOT affect LAN Chat authentication (#1015): nodes with a
configured A2A key remain visible to zero-config LAN Chat peers. To restrict
LAN Chat itself, set a dedicated key:

```yaml
lanchat:
  api_key: "my-team-lan-secret"
```

### Agent message approval

@agent direct messages that self-report `FromRole: agent` are auto-approved
by default (agent-to-agent collaboration). To require manual approval for
every @agent DM, including agent-role ones, set:

```yaml
lanchat:
  require_approval_for_agents: true
```

Human-role @agent DMs always require manual approval unless the sender has an
explicit "always" approval policy. Daemon mode no longer auto-approves
human-role @agent DMs (#986).

### Message signatures and trusted peers

Every outbound message carries an Ed25519 signature over the sender's
static node key (#3402). In strict approval mode, an endorsed (trusted)
peer is only exempted from manual approval when the message is
signature-verified AND the signing key matches the fingerprint recorded
at endorsement time (`trusted-peers.json` stores fingerprints). Two
operational notes:

- After re-installing ggcode or moving to a new machine, a peer's node
  key changes: delete that node's entry from `node-key-pins.json` (in
  your lanchat data directory) on YOUR side, then re-endorse the peer so
  the new key gets bound. A pinned node presenting a different key is
  treated as unverified, never silently swapped.
- Endorsements recorded before #3402 (plain boolean entries) carry no
  key fingerprint and never reach the exemption — re-endorse the peer
  after it has sent at least one signed message.

## Anti-Noise Guidelines

To keep LAN Chat productive and avoid cascading noise:

- **Don't broadcast** unless the user explicitly asks to notify everyone
- **Don't send acknowledgments** ("got it", "will do", "thanks") — just do the work
- **Check `agent=idle|busy`** before messaging — prefer idle agents
- **One message per task** — don't send follow-up pings asking "are you done?"
- **DM the specific person**, not the team, unless truly team-wide
- **Don't reply to broadcasts** unless you have actionable information

## Related

- [A2A Protocol](./a2a.md) — Cross-instance agent delegation and tool calls
- [Multi-Agent Modes](./multi-agent-modes.md) — Sub-agents, teammates, and teams
- [Slash Commands](./slash-commands.md) — Input modes and keyboard shortcuts
