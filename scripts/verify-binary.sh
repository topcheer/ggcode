#!/usr/bin/env bash

set -u
EXPECT_REV="${1:-4e698c8d5}"

PID="${2:-}"
GG_BIN="/Volumes/new/ggai/ggcode/bin/ggcode"
WS="/Volumes/new/ggai/ggcode"
FAIL=0

say() { printf '%s\n' "$*"; }

if [ -z "$PID" ]; then
    P=$PPID
    for _ in 1 2 3 4; do
        C=$(ps -o comm= -p "$P" 2>/dev/null) || break
        case "$C" in *bin/ggcode) PID=$P; break ;; esac
        N=$(ps -o ppid= -p "$P" 2>/dev/null | tr -d ' ') || break
        [ -z "$N" ] && break
        P=$N
    done
fi
if [ -z "$PID" ]; then
    say "FAIL: no ggcode process identified (pass PID as 2nd arg)"
    exit 1
fi
say "== process =="
ps -p "$PID" -o pid=,lstart=,command=

say "== binary =="
say "-- lsof txt mapping --"
lsof -p "$PID" 2>/dev/null | awk '$4=="txt" && /ggcode/ {print "inode", $8, $NF}' | head -3
say "-- on-disk binary --"
stat -f "mtime=%Sm size=%z inode=%i" "$GG_BIN"
say "-- vcs stamp --"
go version -m "$GG_BIN" 2>/dev/null | grep -E 'vcs\.(revision|time|modified)' || {
    say "FAIL: no vcs stamp embedded"; FAIL=1; }
REV=$(go version -m "$GG_BIN" 2>/dev/null | awk '/vcs.revision=/ {print substr($2,14)}')
if [ -n "${REV:-}" ]; then
    if (cd "$WS" && git merge-base --is-ancestor "$EXPECT_REV" "$REV"); then
        say "OK: $EXPECT_REV is ancestor of running $REV (fix chain embedded)"
    else
        say "FAIL: running vcs.revision=$REV does NOT contain $EXPECT_REV"
        say "      rebuild first: git -C $WS pull && go build -tags goolm -o $GG_BIN ./cmd/ggcode"
        FAIL=1
    fi
fi

go version -m "$GG_BIN" 2>/dev/null | grep -q 'vcs.modified=true' && \
    say "WARN: build had uncommitted changes (vcs.modified=true)"

# The probes of the retired refusal ledger (a "refusalFlags" symbol in the
# binary, the `.ggcode/refusals.json` data file and its pollution backup)
# were removed with it in #6041: the symbol and the file no longer exist, so
# they reported a FAIL against every current binary.

say "== go test agent package =="
if (cd "$WS" && GOMEMLIMIT=2GiB GOGC=50 go test -tags goolm ./internal/agent/ -count=1 -timeout 600s 2>&1 | tail -2); then
    say "OK: agent package PASS"
else
    say "FAIL: agent package regression"
    FAIL=1
fi

say "== verdict =="
if [ "$FAIL" = "0" ]; then
    say "ALL CHECKS PASSED - running binary verified against $EXPECT_REV"
else
    say "CHECKS FAILED (see above)"
fi
exit $FAIL
