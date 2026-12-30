# ggcode for VS Code

VS Code extension that runs the [ggcode](https://github.com/topcheer/ggcode) coding agent inside the editor.

## Overview

The extension ships the ggcode runtime and embeds its WebUI. The chat panel, the tools, the sessions and the settings pages are the same code the WebUI serves in a browser, and the configuration is the same ggcode config the CLI uses: the CLI, the TUI and the extension read and write the same files in `~/.ggcode/`.

## Installation

Each release is published to [Open VSX](https://open-vsx.org/extension/topcheer/ggcode) as `topcheer.ggcode`, the registry that VSCodium, Cursor and other such editors read; the same packages are attached to the GitHub release of its tag. Every package contains the `ggcode` binary for one platform, so the right one is picked for you. Microsoft's VS Code does not read Open VSX: there, install the `.vsix` for your platform from the [release](https://github.com/topcheer/ggcode/releases).

The extension is packaged as a platform-specific `.vsix` that contains the `ggcode` binary. To build it from a checkout:

```bash
cd vscode
pnpm install
bash scripts/package.sh        # out/ggcode-vscode-<version>-<target>.vsix
code --install-extension out/ggcode-vscode-<version>-<target>.vsix
```

Then open a folder and click the **ggcode** icon in the Activity Bar.

## First run

- **Existing setup**: a `~/.ggcode/ggcode.yaml` with a usable provider is picked up as is; the chat is ready at once.
- **New machine**: with no usable provider the panel starts in setup mode and a short wizard asks for the provider, the API key and the model, then checks the connection. The key is written by ggcode to `~/.ggcode/keys.env`, never to VS Code settings.

To change the provider later, run **ggcode: Configure Provider (API Key, Model)** from the Command Palette.

## What you get

| Area | In the extension |
|------|------------------|
| Chat | Streaming, thinking, tool calls with review, sub-agents, attachments, session history |
| Settings | Model, providers and API keys, general options, MCP servers, IM adapters, A2A, cron |
| Workspace | The agent works in the first workspace folder of the window |
| Editor links | File paths in the chat open in the editor at the referenced line |
| Theme | Follows the VS Code color theme |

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

The extension is a host, not a second implementation. It starts the bundled runtime with [`ggcode serve`](cli-reference.md#serve), which runs the daemon's HTTP+WebSocket API on a random loopback port behind a random bearer token, and loads the WebUI from that process in a webview. The runtime is bound to `127.0.0.1` only and stops when the window closes.

## Development

See [`vscode/README.md`](../../vscode/README.md) for the layout and the test commands: unit tests run without VS Code, and `pnpm run e2e` installs the packaged extension into a real VS Code with an empty `HOME` and checks the first-run path end to end against a local fake model server.
