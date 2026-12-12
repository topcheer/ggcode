#!/usr/bin/env bash
# End-to-end test in a real VS Code.
#
# Packages the extension WITH the bundled runtime, installs the .vsix into an
# isolated VS Code profile, and runs test/integration twice against it:
#
#   fresh        a simulated machine that never ran ggcode (empty HOME): the
#                backend must come up in setup mode, the onboarding wizard's
#                writes must configure it, and a restart must give a working
#                agent that completes a chat turn.
#   configured   the same machine afterwards: full mode at first start.
#
#   bash scripts/e2e-vscode.sh                  build + package + run
#   SKIP_BUILD=1 bash scripts/e2e-vscode.sh     reuse the existing VSIX
#   CODE_BIN=/path/to/code bash scripts/e2e-vscode.sh
#
# The model is a local fake (test/integration/fake-llm.mjs): no key, no network.
#
# The macOS Keychain is not used: on macOS every VS Code launch below passes
# --use-mock-keychain (Chromium's in-memory stand-in), so the test instances
# neither read nor write the developer's login Keychain.
set -euo pipefail

VS_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$VS_DIR"

CODE_BIN="${CODE_BIN:-}"
if [ -z "$CODE_BIN" ]; then
  for candidate in "$(command -v code || true)" "/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code"; do
    if [ -n "$candidate" ] && [ -x "$candidate" ]; then CODE_BIN="$candidate"; break; fi
  done
fi
if [ -z "$CODE_BIN" ]; then
  echo "no VS Code CLI found; set CODE_BIN" >&2
  exit 2
fi

# Follow a symlinked CLI (e.g. /usr/local/bin/code) into its app bundle.
resolve_symlink() {
  local link="$1" dir target
  while [ -h "$link" ]; do
    dir="$(cd "$(dirname "$link")" && pwd -P)"
    target="$(readlink "$link")"
    case "$target" in
      /*) link="$target" ;;
      *) link="$dir/$target" ;;
    esac
  done
  printf '%s\n' "$link"
}

# On macOS the `code` CLI hands the launch over to LaunchServices: it returns
# before the window exists and the app is not a child of this shell, so there
# is no reliable process to wait for (an instance launched that way has been
# seen to exit right after start without writing a single log line). When
# CODE_BIN is the CLI inside an app bundle, the test launches therefore run
# the app's own binary: it inherits exactly the environment given here, its
# output lands in the scenario log, and it is stopped by its own PID.
APP_BIN=""
CLI_REAL="$(resolve_symlink "$CODE_BIN")"
case "$CLI_REAL" in
  */Contents/Resources/app/bin/*)
    bundle="${CLI_REAL%%/Contents/Resources/app/bin/*}"
    exe="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$bundle/Contents/Info.plist" 2> /dev/null || true)"
    if [ -n "$exe" ] && [ -x "$bundle/Contents/MacOS/$exe" ]; then
      APP_BIN="$bundle/Contents/MacOS/$exe"
    fi
    ;;
esac

if [ "${SKIP_BUILD:-0}" != 1 ]; then
  bash scripts/package.sh
fi
VSIX="$(ls -t out/*.vsix | head -1)"
[ -n "$VSIX" ] || { echo "no .vsix in out/" >&2; exit 2; }
echo "==> extension under test: $VSIX"

# VS Code claims its instance with a Unix socket inside the user-data dir
# (<version>-main.sock) and exits at once when that path exceeds 103 bytes, so
# the directory is created with a short name and moves to /tmp when $TMPDIR is
# itself long (macOS: /private/var/folders/<28 chars>/T).
WORK="$(mktemp -d "${TMPDIR:-/tmp}/ggvscode.XXXXXX")"
if [ "${#WORK}" -gt 80 ]; then
  WORK="$(mktemp -d /tmp/ggvscode.XXXXXX)"
fi
WORK="$(cd "$WORK" && pwd -P)"
USER_DATA="$WORK/user-data"
EXTENSIONS="$WORK/extensions"
mkdir -p "$USER_DATA" "$EXTENSIONS" "$WORK/home" "$WORK/ws"

# Electron keeps its "Safe Storage" key in the login Keychain and reads it on
# every start. A test instance must not depend on (or add to) the developer's
# Keychain, so it gets Chromium's in-memory stand-in instead.
CHROMIUM_FLAGS=""
if [ "$(uname -s)" = Darwin ]; then
  CHROMIUM_FLAGS="--use-mock-keychain"
fi

# Everything below runs with an empty HOME *and* without the developer's
# credentials in the environment: a machine that never ran ggcode has neither.
# ggcode treats an exported <VENDOR>_API_KEY as a usable provider, so leaving
# them in would make the "fresh" machine start out configured.
export HOME="$WORK/home"
export GGCODE_E2E_USER_DATA_DIR="$USER_DATA"

scrubbed_env() {
  env -i HOME="$WORK/home" USER="$(id -un)" LOGNAME="$(id -un)" SHELL="${SHELL:-/bin/zsh}" \
    PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" LANG="${LANG:-en_US.UTF-8}" \
    GGCODE_E2E_SCENARIO="$GGCODE_E2E_SCENARIO" GGCODE_E2E_RESULT="$GGCODE_E2E_RESULT" \
    GGCODE_E2E_USER_DATA_DIR="$GGCODE_E2E_USER_DATA_DIR" GGCODE_E2E_LLM_PORT="$GGCODE_E2E_LLM_PORT" "$@"
}

# VS Code exits 0 even when the test suite throws. So: launch in the
# background, wait for the suite's own result file, then make sure the
# instance is gone.
test_error_from_logs() {
  grep -h -E 'Test runner finished with error' "$USER_DATA"/logs/*/window1/exthost/exthost.log 2> /dev/null | tail -1 || true
  grep -h -A3 -E '^\S+ \[error\] (Error|AssertionError)' "$USER_DATA"/logs/*/window1/renderer.log 2> /dev/null | tail -12 || true
}

# PID of the main process of the instance under test (empty when the launch
# went through the `code` CLI).
LAUNCH_PID=""

vscode_running() {
  if [ -n "$LAUNCH_PID" ] && kill -0 "$LAUNCH_PID" 2> /dev/null; then
    return 0
  fi
  pgrep -f -- "--user-data-dir[= ]$USER_DATA" > /dev/null 2>&1
}

wait_for_result() {
  local result="$1" deadline=$((SECONDS + 300))
  while [ "$SECONDS" -lt "$deadline" ]; do
    [ -s "$result" ] && return 0
    vscode_running || return 1
    sleep 0.5
  done
  return 1
}

stop_vscode() {
  # The suite closes VS Code when it finishes; allow a graceful shutdown first.
  local waited=0
  while vscode_running && [ "$waited" -lt 30 ]; do
    sleep 1
    waited=$((waited + 1))
  done
  if vscode_running; then
    echo "    VS Code is still running after the suite; stopping it"
    if [ -n "$LAUNCH_PID" ]; then
      kill "$LAUNCH_PID" 2> /dev/null || true
    fi
    pkill -f -- "--user-data-dir[= ]$USER_DATA" 2> /dev/null || true
    sleep 5
    pkill -9 -f -- "--user-data-dir[= ]$USER_DATA" 2> /dev/null || true
  fi
}

echo "==> installing the extension into the isolated profile"
# shellcheck disable=SC2086  # $CHROMIUM_FLAGS is either empty or one flag
"$CODE_BIN" $CHROMIUM_FLAGS --user-data-dir "$USER_DATA" --extensions-dir "$EXTENSIONS" --install-extension "$VSIX"

echo "==> starting the fake model server"
node test/integration/fake-llm.mjs > "$WORK/fake-llm.json" 2> "$WORK/fake-llm.err" &
FAKE_PID=$!
trap 'kill "$FAKE_PID" 2>/dev/null || true' EXIT
for _ in $(seq 1 50); do [ -s "$WORK/fake-llm.json" ] && break; sleep 0.1; done
GGCODE_E2E_LLM_PORT="$(node -p "JSON.parse(require('node:fs').readFileSync('$WORK/fake-llm.json','utf8')).port")"
export GGCODE_E2E_LLM_PORT
echo "    fake model on 127.0.0.1:$GGCODE_E2E_LLM_PORT"

echo "==> building the integration tests"
node esbuild.mjs --test

TEST_ENTRY="$VS_DIR/dist/test/integration/extension.test.js"
status=0
for scenario in fresh configured; do
  result="$WORK/result-$scenario.json"
  rm -f "$result"
  echo "==> scenario: $scenario"
  export GGCODE_E2E_SCENARIO="$scenario" GGCODE_E2E_RESULT="$result"
  # shellcheck disable=SC2086  # $CHROMIUM_FLAGS is either empty or one flag
  scrubbed_env "${APP_BIN:-$CODE_BIN}" $CHROMIUM_FLAGS --user-data-dir "$USER_DATA" --extensions-dir "$EXTENSIONS" \
    --disable-workspace-trust --skip-release-notes --new-window \
    --extensionDevelopmentPath="$VS_DIR/test-runner" --extensionTestsPath="$TEST_ENTRY" \
    --crash-reporter-directory="$WORK/crash-$scenario" \
    "$WORK/ws" > "$WORK/vscode-$scenario.log" 2>&1 &
  LAUNCH_PID=$!
  echo "    launched: ${APP_BIN:-$CODE_BIN} (pid $LAUNCH_PID)"
  if wait_for_result "$result"; then
    echo "    suite finished"
  elif [ -s "$result" ]; then
    echo "    suite finished"
  else
    echo "    the suite produced no result in time"
  fi
  stop_vscode
  echo "    log: $WORK/vscode-$scenario.log"
  if [ -s "$result" ]; then
    cat "$result"
  else
    echo "    no result file was written"
    test_error_from_logs
    tail -20 "$WORK/vscode-$scenario.log" || true
    status=1
    continue
  fi
  node -e "const r=require('$result'); if(!r.ok){process.exit(1)}" || status=1
  echo
done

echo "artifacts: $WORK"
if [ "$status" = 0 ]; then
  echo "E2E PASSED"
else
  echo "E2E FAILED"
fi
exit "$status"
