#!/usr/bin/env bash
# End-to-end check of `ggcode acp` on the real binary, over stdio, against a
# fake model: the ACP wire, the mode switch, permission requests, and SIGTERM
# (drive.py); that a session runs on what the interactive app runs on
# (drive-runtime.py).
#
# Usage: scripts/acp_e2e/run.sh [path-to-ggcode]
# Without a path the binary is built from this checkout.
set -euo pipefail

cd "$(dirname "$0")/../.."

BIN="${1:-}"
if [ -z "$BIN" ]; then
  BUILD_DIR="$(mktemp -d)"
  go build -tags goolm -o "$BUILD_DIR/ggcode" ./cmd/ggcode
  BIN="$BUILD_DIR/ggcode"
fi

WORK="$(mktemp -d)"
PORT="${ACP_E2E_PORT:-$((20000 + RANDOM % 20000))}"

python3 scripts/acp_e2e/fake_llm.py "$PORT" "$WORK/out_path.txt" "$WORK/llm.jsonl" &
FAKE_PID=$!
trap 'kill "$FAKE_PID" 2>/dev/null || true' EXIT

# The file exists before the fake model reads it (the driver fills it in).
: > "$WORK/out_path.txt"
sleep 1

python3 scripts/acp_e2e/drive.py "$BIN" "$PORT" "$WORK/out_path.txt"
python3 scripts/acp_e2e/drive-runtime.py "$BIN" "$PORT" "$WORK/llm.jsonl"

# The same checks through the official ACP SDK (the client implementation the
# VS Code ACP Client bundles) when ACP_E2E_SDK_DIR points at the SDK package:
#   mkdir -p /tmp/acp-sdk && cd /tmp/acp-sdk && npm init -y >/dev/null \
#     && npm install @agentclientprotocol/sdk@0.21.1
#   ACP_E2E_SDK_DIR=/tmp/acp-sdk/node_modules/@agentclientprotocol/sdk scripts/acp_e2e/run.sh
if [ -n "${ACP_E2E_SDK_DIR:-}" ]; then
  : > "$WORK/out_path.txt"
  node scripts/acp_e2e/sdk-client.mjs "$BIN" "$PORT" "$WORK/out_path.txt" "$ACP_E2E_SDK_DIR"
  node scripts/acp_e2e/sdk-runtime.mjs "$BIN" "$PORT" "$ACP_E2E_SDK_DIR"
fi
