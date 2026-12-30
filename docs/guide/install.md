# Installation

ggcode runs on macOS, Linux and Windows. Every install script defaults to a **non-privileged user install** (no `sudo` or admin).

## Shell installer (recommended)

**macOS / Linux** - installs to `~/.local/bin`:

```bash
curl -fsSL https://ggcode.dev/install.sh | bash
```

**Windows** - PowerShell 5.1+, installs to `%LOCALAPPDATA%\ggcode\bin` and adds it to the user `PATH`:

```powershell
irm https://ggcode.dev/install.ps1 | iex
```

Both detect the OS and architecture (`x86_64` / `arm64`), resolve the latest release through `https://download.ggcode.dev/latest/manifest.json` (a Cloudflare Worker mirror of the GitHub release assets, falling back to GitHub), verify the archive's SHA-256 against the release's `checksums.txt`, install the binary and print the version.

| | macOS / Linux | Windows (save the script to a file) |
|---|---|---|
| Show resolved URLs only | `bash install.sh --dry-run` | `.\install.ps1 -DryRun` |
| Custom install directory | `GGCODE_INSTALL_DIR=~/.bin bash install.sh` or `bash install.sh --install-dir ~/.bin` | `.\install.ps1 -InstallDir C:\Tools` |
| Pin a release | `GGCODE_VERSION=v1.3.292 bash install.sh` | `.\install.ps1 -Version v1.3.292` |
| Custom download mirror | `GGCODE_DOWNLOAD_BASE=<url>` | `$env:GGCODE_DOWNLOAD_BASE` |

Verify with `ggcode --version`.

## Other methods

| Platform | Method |
|----------|--------|
| macOS | `brew install topcheer/homebrew-ggcode/ggcode`, or the `.tar.gz` from [GitHub Releases](https://github.com/topcheer/ggcode/releases) (`ggcode_darwin_arm64.tar.gz`, `ggcode_darwin_x86_64.tar.gz`): `mkdir -p ~/.local/bin && mv ggcode ~/.local/bin/` |
| Linux | `ggcode_linux_x86_64.tar.gz` / `ggcode_linux_arm64.tar.gz` from GitHub Releases, or the native packages (`.deb`, `.rpm`, `.apk`, Arch), AUR `ggcode-bin`, COPR `topcheer/ggcode` and Snap - see the [Linux install guide](./install-linux.md) |
| Windows | `ggcode_windows_x86_64.zip` / `ggcode_windows_arm64.zip` from GitHub Releases: extract `ggcode.exe` into a directory on your `PATH`. The CLI is not on winget; the PowerShell installer is the Windows path |

> **Terminal fonts (zh / ja / ko interface text):** ggcode does not set a terminal font. Windows Terminal renders CJK text through per-glyph fallback; in the legacy conhost pick a font that carries the glyphs (zh: NSimSun / SimSun / SimHei, ja: Meiryo or Yu Gothic) under Properties > Font, otherwise CJK text shows as `?` or boxes. A bare Windows image may lack these fonts - install a CJK font first. This is general console behaviour, not ggcode-specific.

## Build from source

Prerequisite: **Go 1.26.10** (the version pinned in `go.mod`). No system libraries are needed - the build uses the pure-Go `goolm` tag, libolm is not required.

```bash
git clone https://github.com/topcheer/ggcode.git
cd ggcode
make install   # go install -tags goolm -> $GOBIN or $GOPATH/bin
ggcode version
```

Every Go build or test command needs `-tags goolm`; the Makefile sets it (`TAGS := goolm`), add it yourself when running `go` directly. Next: [Getting Started](./getting-started.md).
