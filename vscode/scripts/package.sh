#!/usr/bin/env bash
# Builds the ggcode VS Code extension and packages it with the ggcode runtime
# for one platform into a .vsix.
#
#   bash scripts/package.sh                  host platform
#   bash scripts/package.sh darwin-arm64     a specific target
#   SKIP_BINARY=1 bash scripts/package.sh    package without a runtime (extension development only)
#
# Targets: darwin-arm64 darwin-x64 linux-x64 linux-arm64 win32-x64 win32-arm64
set -euo pipefail

VS_DIR="$(cd "$(dirname "$0")/.." && pwd)"
ROOT="$(cd "$VS_DIR/.." && pwd)"
TARGET="${1:-}"

case "$TARGET" in
  "") OS="$(go env GOOS)"; ARCH="$(go env GOARCH)"; VSCE_TARGET="" ;;
  darwin-arm64) OS=darwin; ARCH=arm64; VSCE_TARGET="--target darwin-arm64" ;;
  darwin-x64) OS=darwin; ARCH=amd64; VSCE_TARGET="--target darwin-x64" ;;
  linux-x64) OS=linux; ARCH=amd64; VSCE_TARGET="--target linux-x64" ;;
  linux-arm64) OS=linux; ARCH=arm64; VSCE_TARGET="--target linux-arm64" ;;
  win32-x64) OS=windows; ARCH=amd64; VSCE_TARGET="--target win32-x64" ;;
  win32-arm64) OS=windows; ARCH=arm64; VSCE_TARGET="--target win32-arm64" ;;
  *)
    echo "unsupported target '$TARGET' (use darwin-arm64|darwin-x64|linux-x64|linux-arm64|win32-x64|win32-arm64)" >&2
    exit 2
    ;;
esac

EXE=ggcode
[ "$OS" = windows ] && EXE=ggcode.exe

# The package is named after the VS Code target (linux-x64, win32-x64, ...), not
# after GOOS-GOARCH: that is the name users see in the Extensions view and on
# Open VSX.
case "$OS:$ARCH" in
  darwin:arm64) LABEL=darwin-arm64 ;;
  darwin:amd64) LABEL=darwin-x64 ;;
  linux:amd64) LABEL=linux-x64 ;;
  linux:arm64) LABEL=linux-arm64 ;;
  windows:amd64) LABEL=win32-x64 ;;
  windows:arm64) LABEL=win32-arm64 ;;
  *) LABEL="$OS-$ARCH" ;;
esac
cd "$VS_DIR"
VERSION="$(node -p "require('./package.json').version")"
OUT="$VS_DIR/out/ggcode-vscode-${VERSION}-${LABEL}.vsix"

# The runtime the extension spawns. Built the way the release workflow builds
# the standalone binary, minus the embedded WebUI being rebuilt here: the
# committed internal/webui/dist is what the binary embeds.
mkdir -p "$VS_DIR/bin"
# One runtime per package: a binary left by a build for another target must
# not ride along (CI starts from a clean checkout, a local run in a row does not).
rm -f "$VS_DIR/bin/ggcode" "$VS_DIR/bin/ggcode.exe"

# The runtime identifies itself by the core release it was built from
# (1.3.307-4-g1a2b3c4): the same three variables GoReleaser stamps into the
# standalone binaries, so a bug report from inside VS Code names a version
# instead of "dev".
VERSION_PKG="github.com/topcheer/ggcode/internal/version"
CORE_VERSION="$(git -C "$ROOT" describe --tags --match 'v[0-9]*' --always --dirty 2>/dev/null || true)"
case "$CORE_VERSION" in
  v[0-9]*) CORE_VERSION="${CORE_VERSION#v}" ;;
  *) CORE_VERSION="dev" ;;
esac
CORE_COMMIT="$(git -C "$ROOT" rev-parse --short HEAD 2>/dev/null || true)"
CORE_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
LDFLAGS="-s -w -X $VERSION_PKG.Version=$CORE_VERSION -X $VERSION_PKG.Commit=$CORE_COMMIT -X $VERSION_PKG.Date=$CORE_DATE"

if [ "${SKIP_BINARY:-0}" = 1 ]; then
  echo "==> SKIP_BINARY=1: packaging without a runtime (falls back to a ggcode on the PATH)"
else
  echo "==> building ggcode $CORE_VERSION ($OS/$ARCH) into bin/$EXE"
  (cd "$ROOT" && CGO_ENABLED=0 GOOS="$OS" GOARCH="$ARCH" go build -tags goolm -trimpath -ldflags "$LDFLAGS" -o "$VS_DIR/bin/$EXE" ./cmd/ggcode)
fi

echo "==> building the extension"
pnpm install --frozen-lockfile --prefer-offline
pnpm run typecheck
pnpm run build

echo "==> packaging $(basename "$OUT")"
mkdir -p out
# shellcheck disable=SC2086  # $VSCE_TARGET is either empty or two words
pnpm exec vsce package $VSCE_TARGET --no-dependencies -o "$OUT"

ls -la "$OUT"
echo
echo "Install it with:  code --install-extension $OUT"
