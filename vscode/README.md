# ggcode for VS Code

The [ggcode](https://github.com/topcheer/ggcode) coding agent inside VS Code: a chat panel that
reads and edits your workspace, runs commands and searches the web, plus the full ggcode
settings UI - model providers, MCP servers, IM adapters, A2A and cron.

The extension ships the ggcode runtime and embeds its WebUI. Chat, tools, sessions and settings
are the same code the `ggcode daemon` serves in a browser, and configuration is the same ggcode
config the CLI uses. Nothing is stored in a second format: the CLI, the TUI and the extension
read and write the same files.

## Quick start

1. Install the extension: search for **ggcode** on [Open VSX](https://open-vsx.org/extension/topcheer/ggcode)
   (VSCodium, Cursor and other editors that read Open VSX), or install a `.vsix` from a
   [release](https://github.com/topcheer/ggcode/releases): `code --install-extension ggcode-vscode-<version>-<target>.vsix`.
2. Click the **ggcode** icon in the Activity Bar.
3. On a machine that never ran ggcode, a short wizard asks for your model provider, API key
   and model, then checks the connection.

That is all. ggcode config files live in `~/.ggcode/` as they always do, so an existing setup is
picked up as is.

## What you get

| Area | In the extension |
|------|------------------|
| Chat | The full WebUI chat: streaming, thinking, tool calls with review, sub-agents, attachments, session history |
| Settings | Model, providers and API keys, general options, MCP servers, IM adapters, A2A, cron - the same settings pages as the WebUI |
| Workspace | The agent works in the first workspace folder of the window |
| Links | File paths in the chat open in the editor at the referenced line; web links open in the browser |
| Theme | Follows the VS Code color theme |

## First run on a new machine

The first time the chat panel opens, the bundled `ggcode` runtime starts. If it finds no usable
model provider, the panel stays in setup mode and the wizard appears:

1. **Provider** - one of the built-in providers, or *Custom provider* for any OpenAI-compatible
   or Anthropic endpoint (a company gateway, a local server).
2. **API key** - stored in `~/.ggcode/keys.env`, never in VS Code settings.
3. **Model** - picked from the endpoint's list, or typed.

The wizard then runs `ggcode llm-probe` to check the key and model, and restarts the runtime with
a working agent. Cancel it and ggcode stays unconfigured; run it again with
**ggcode: Configure Provider (API Key, Model)** from the Command Palette.

If a config exists but its provider is not usable, ggcode does not open the wizard unasked. It
shows a warning with a *Configure Provider* action instead.

## Commands

| Command | What it does |
|---------|--------------|
| `ggcode: Open Chat` | Focus the chat panel |
| `ggcode: Settings` | Open the full settings UI in an editor tab |
| `ggcode: Configure Provider (API Key, Model)` | Run the provider wizard |
| `ggcode: Restart Backend` | Restart the ggcode runtime |
| `ggcode: Show Backend Output` | Startup log, backend stderr, link handling |

## Settings

| Setting | Default | Meaning |
|---------|---------|---------|
| `ggcode.binaryPath` | `""` | Use a different `ggcode` executable instead of the bundled one. |
| `ggcode.theme` | `auto` | Panel theme: `auto` (follow VS Code), `dark` or `light`. |
| `ggcode.startupTimeoutSeconds` | `60` | How long to wait for the runtime to come up. |

## How it works

```
VS Code window
└── extension host
    ├── ggcode extension  ── spawn ─▶ ggcode serve ── HTTP + WebSocket on 127.0.0.1:<random>
    │   (this package)                    │          protected by a random bearer token
    │                                     └── same backend as `ggcode daemon`
    └── webview ── iframe ──▶ the ggcode WebUI served by that process
```

- `ggcode serve` prints one JSON handshake (address, token, `configured`, `first_run`) once its
  API is listening. The extension reads it and points the panel at that address.
- The token travels in the iframe URL's fragment, which is never sent to the server, and in the
  `Authorization` header of API requests.
- The runtime is bound to loopback only and stops when the window closes.
- The agent only starts in a workspace you trust.

## Releases

`.github/workflows/vscode-extension.yml` builds the extension for the six targets (`darwin-arm64`,
`darwin-x64`, `linux-x64`, `linux-arm64`, `win32-x64`, `win32-arm64`) on every pull request that touches it. On a
`vscode-v<version>` tag it also attaches the packages to a GitHub release and publishes them to
[Open VSX](https://open-vsx.org/extension/topcheer/ggcode) as `topcheer.ggcode`. Each package
carries the runtime for its own platform only, so every user is served the matching one.

The extension is versioned independently of the core `ggcode` releases: the tag must be
`vscode-v<version>`, and `<version>` must equal `version` in `package.json`.

```bash
# after bumping "version" in package.json on main
git tag vscode-v0.2.0
git push origin vscode-v0.2.0
```

Publishing needs one of:

- a [trusted publisher](https://open-vsx.org/user-settings/trusted-publishers) for this repository
  and workflow, registered by an owner of the `topcheer` namespace: the workflow exchanges its OIDC
  ID token for a short-lived token and no secret is stored;
- a repository secret `OVSX_PAT` holding an Open VSX [access token](https://open-vsx.org/user-settings/tokens).
  It takes precedence when it is set.

`workflow_dispatch` with **publish** builds the selected ref and publishes it; a version that is
already on the registry is skipped. Microsoft's VS Code does not read Open VSX: there, install the
`.vsix` from the GitHub release.

## Development

```bash
cd vscode
pnpm install
pnpm run typecheck      # tsc --noEmit
pnpm test               # unit tests (node:test), no VS Code needed
pnpm run build          # dist/extension.js

bash scripts/package.sh             # ggcode runtime + extension -> out/*.vsix
bash scripts/e2e-vscode.sh          # install that VSIX in a real VS Code and run the e2e suite
```

`pnpm run e2e` installs the packaged extension into a throwaway VS Code profile with an empty
`HOME` and checks the fresh-machine path end to end: setup mode, onboarding through the real
configuration API, restart, and a chat turn answered by a local fake model server. It then starts
the same profile a second time to check the configured path (full mode at first start). No API key
and no network access are needed; on macOS the test instances use a mock keychain, so the login
Keychain is neither read nor written.

To run the unpackaged extension, build it (`pnpm run build`, or `pnpm run watch`) and open an
Extension Development Host: `code --extensionDevelopmentPath="$PWD"`. In VS Code the same launch is
an `extensionHost` debug configuration (F5). The runtime is the `ggcode` on your `PATH` unless
`vscode/bin/ggcode` exists.

### Layout

| Path | Contents |
|------|----------|
| `src/` | Extension source: backend process manager, webview hosts, onboarding wizard, API client |
| `test/unit/` | Unit tests for everything that does not need VS Code |
| `test/integration/` | The suite `scripts/e2e-vscode.sh` runs inside VS Code, and the fake model server |
| `test-runner/` | Minimal extension that hosts the integration tests |
| `scripts/` | Packaging, e2e, unit test runner |

## Privacy and security

- API keys are written by ggcode itself into `~/.ggcode/keys.env`; the extension never stores them.
- The output channel redacts tokens and keys.
- Everything runs on your machine: the panel talks to the bundled runtime on loopback, and the
  runtime talks to the model provider you configured.

## License

MIT - see [LICENSE](LICENSE).
