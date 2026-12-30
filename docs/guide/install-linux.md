# Linux install guide - package channels

ggcode ships prebuilt binaries on every GitHub release (GoReleaser: `.deb`, `.rpm`, `.apk`, `.ipk` and Arch packages plus the raw `tar.gz` archives). Pick the channel that fits your distribution.

## Shell installer (all distros)

```sh
curl -fsSL https://ggcode.dev/install.sh | bash
```

Installs to `~/.local/bin` after verifying the archive's SHA-256 against the release's `checksums.txt`; `--install-dir <dir>` chooses another directory (see [install.md](./install.md)).

## Manual download (all distros)

```sh
curl -fL https://github.com/topcheer/ggcode/releases/latest/download/ggcode_linux_x86_64.tar.gz | tar -xz
sudo install ggcode /usr/local/bin/
```

(arm64 machines: `ggcode_linux_arm64.tar.gz`.)

## deb / rpm / apk / archlinux

Every release carries native packages - download from [releases](https://github.com/topcheer/ggcode/releases) and install with `dpkg -i`, `rpm -i`, `apk add` or `pacman -U`. Asset names follow nfpm's conventional form: `ggcode_<version>_amd64.deb` / `_arm64.deb`, `ggcode-<version>-1.x86_64.rpm` / `-1.aarch64.rpm`, `ggcode_<version>_x86_64.apk`, `ggcode-<version>-1-x86_64.pkg.tar.zst`.

## Arch Linux (AUR) - `ggcode-bin`

```sh
yay -S ggcode-bin   # or: paru -S ggcode-bin
```

Packaging source: [`packaging/aur/`](../../packaging/aur/).

## Fedora / RHEL (COPR)

```sh
dnf copr enable topcheer/ggcode
dnf install ggcode
```

Packaging source: [`packaging/copr/`](../../packaging/copr/).

## Snap

```sh
snap install ggcode --classic
```

Classic confinement is required (arbitrary shell and file access is the product); the store request template is [`packaging/snap/CLASSIC_REQUEST.md`](../../packaging/snap/CLASSIC_REQUEST.md).

## Nix / NixOS

Skeleton derivation: [`packaging/nix/package.nix`](../../packaging/nix/package.nix). `vendorHash` must be computed per release - see the file header for the `go mod vendor` + `nix hash` steps. Until an official nixpkgs PR lands, consume it via your flake inputs or overlays.

## Maintainer checklist (per release)

1. AUR: `packaging/aur/update.sh <ver>` -> regenerate `.SRCINFO` -> push to AUR.
2. COPR: bump `Version` and the sha256 comments in `packaging/copr/ggcode.spec` -> `copr-cli build`.
3. Snap: bump `version:` in `packaging/snap/snapcraft.yaml` -> `snapcraft && snapcraft upload`.
4. Nix: bump `version` and recompute `vendorHash` (steps in `package.nix`).
