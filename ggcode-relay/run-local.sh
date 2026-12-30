#!/bin/bash
# Run relay server locally for testing (the real relay, on your machine).
#
#   ./run-local.sh              # listens on :8080
#   PORT=18080 ./run-local.sh
#
# Shares issued here (the /share command, the start_share tool) need the
# share-v2 secret, otherwise /share/session answers "share v2 unavailable"
# and the TUI reports "Share failed". A throwaway dev secret is defaulted so
# a local share just works; point the TUI at it with
# GGCODE_SHARE_RELAY_URL=ws://127.0.0.1:${PORT}.
set -e
cd "$(dirname "$0")"
PORT="${PORT:-8080}"
export GGCODE_SHARE_V2_SECRET="${GGCODE_SHARE_V2_SECRET:-local-dev-share-v2-secret}"
echo "Starting ggcode-relay on :${PORT} (shares: ws://127.0.0.1:${PORT})..."
PORT="$PORT" go run .
