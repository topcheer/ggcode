#!/usr/bin/env python3
"""Drive the real `ggcode acp` binary over stdio and check the ACP wire.

Usage: drive.py <ggcode-binary> <fake-llm-port> <out-path-file>
Exits non-zero if any check fails. Set ACP_E2E_WIRE_LOG=<file> to keep the
traffic.

What it checks, in order: the handshake, the mode state of session/new, the
spec's error codes, set_mode announcing itself, a turn in bypass (no
permission request), a turn in supervised (approval with "always allow", then
the write confirmation with its diff), that "always allow" reached the shared
rules file, session/list titles, session/load, an idempotent session/close,
and that SIGTERM ends the process.
"""
import json
import os
import queue
import signal
import subprocess
import sys
import tempfile
import threading
import time

BIN, PORT, OUT_PATH_FILE = sys.argv[1], int(sys.argv[2]), sys.argv[3]
failures = []
wire_log = open(os.environ["ACP_E2E_WIRE_LOG"], "w") if os.environ.get("ACP_E2E_WIRE_LOG") else None


def check(cond, label, detail=""):
    if cond:
        print("OK   " + label)
    else:
        print("FAIL " + label + (" -- " + str(detail) if detail != "" else ""))
        failures.append(label)


def log(line):
    if wire_log:
        wire_log.write(line[:400] + "\n")
        wire_log.flush()


work = tempfile.mkdtemp(prefix="acp-e2e-work-")
home = tempfile.mkdtemp(prefix="acp-e2e-home-")
out_file = os.path.join(work, "out.txt")
# Tell the fake model which file the tool call should write.
with open(OUT_PATH_FILE, "w") as f:
    f.write(out_file)
cfg = os.path.join(home, "ggcode.yaml")
with open(cfg, "w") as f:
    # write_file is gated, so a supervised turn has an approval to ask for.
    f.write(f"""vendor: fake
endpoint: local
model: fake-model
tool_permissions:
  write_file: ask
vendors:
  fake:
    display_name: Fake
    api_key: test-key
    endpoints:
      local:
        display_name: Local fake
        protocol: openai
        base_url: http://127.0.0.1:{PORT}/v1
        default_model: fake-model
        models: [fake-model]
""")

env = dict(os.environ, HOME=home)
stderr_path = os.path.join(home, "stderr.log")
proc = subprocess.Popen([BIN, "acp", "--config", cfg], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                        stderr=open(stderr_path, "w"), env=env, cwd=work)

lines = queue.Queue()


def reader():
    for raw in proc.stdout:
        lines.put(raw.decode("utf-8", "replace"))
    lines.put(None)


threading.Thread(target=reader, daemon=True).start()

counter = {"n": 0}


def send(method, params, notify=False):
    msg = {"jsonrpc": "2.0", "method": method, "params": params}
    if not notify:
        counter["n"] += 1
        msg["id"] = "c%d" % counter["n"]
    proc.stdin.write((json.dumps(msg) + "\n").encode())
    proc.stdin.flush()
    log(">> " + json.dumps(msg))
    return msg.get("id")


def next_msg(timeout=60):
    try:
        line = lines.get(timeout=timeout)
    except queue.Empty:
        return None
    if line is None:
        return None
    line = line.strip()
    if not line:
        return next_msg(timeout)
    log(line)
    msg = json.loads(line)
    if "method" in msg and isinstance(msg.get("id"), int):
        # The agent asks the client something: answer it like a user would.
        answer(msg)
        return next_msg(timeout)
    return msg


answers = {"allow": [], "allow_always": [], "reject": []}
# What the "user" picks where the request offers it (the write confirmation
# offers allow/reject only, as in the app).
choice = {"v": "allow"}


def on_permission(req, picked):
    answers[picked].append(req)
    reply = {"jsonrpc": "2.0", "id": req["id"], "result": {"outcome": {"outcome": "selected", "optionId": picked}}}
    proc.stdin.write((json.dumps(reply) + "\n").encode())
    proc.stdin.flush()
    log(">> " + json.dumps(reply))


def answer(msg):
    if msg["method"] == "session/request_permission":
        kinds = {o.get("kind") for o in msg["params"]["options"]}
        on_permission(msg, choice["v"] if "allow_always" in kinds else "allow")


def call(method, params):
    rid = send(method, params)
    before = []
    while True:
        msg = next_msg()
        if msg is None:
            raise SystemExit("agent stopped answering; stderr:\n" + open(stderr_path).read()[-3000:])
        if msg.get("id") == rid and "method" not in msg:
            return msg, before
        before.append(msg)


def updates(msgs):
    return [m["params"].get("update", {}) for m in msgs if m.get("method") == "session/update"]


def is_confirmation(req):
    """The write confirmation offers allow/reject only, as in the app; an
    approval of a gated tool also offers "always allow"."""
    return {o.get("kind") for o in req["params"]["options"]} == {"allow_once", "reject_once"}


try:
    # 1. Handshake.
    resp, _ = call("initialize", {"protocolVersion": 1, "clientCapabilities": {}})
    caps = resp["result"].get("agentCapabilities", {})
    check(resp["result"].get("protocolVersion") == 1, "initialize answers protocolVersion 1", resp)
    check(isinstance(caps.get("promptCapabilities", {}).get("image"), bool), "promptCapabilities.image is a boolean",
          caps)

    # 2. session/new speaks the schema's mode state.
    resp, _ = call("session/new", {"cwd": work, "mcpServers": []})
    result = resp["result"]
    sid = result["sessionId"]
    modes = result.get("modes", {})
    check(modes.get("currentModeId") == "supervised", "session/new modes.currentModeId is the real current mode", modes)
    ids = [m.get("id") for m in modes.get("availableModes", [])]
    check(ids == ["supervised", "bypass"], "session/new offers exactly the switchable modes", ids)
    check("modes" not in modes and "current" not in modes, "no pre-conformance keys in the mode state", modes)
    opts = result.get("configOptions", [])
    mode_opt = next((o for o in opts if o.get("id") == "mode"), None)
    check(mode_opt is not None and mode_opt.get("currentValue") == "supervised"
          and mode_opt.get("category") == "mode", "config option 'mode' has category mode and the real current value",
          mode_opt)
    values = [o.get("value") for o in (mode_opt or {}).get("options", [])]
    check(values == ["supervised", "bypass"], "select options use {value, name}", (mode_opt or {}).get("options"))

    # 3. Error codes.
    resp, _ = call("session/set_mode", {"sessionId": sid, "modeId": "banana"})
    check(resp.get("error", {}).get("code") == -32602, "unknown mode -> -32602", resp)
    resp, _ = call("session/set_mode", {"sessionId": "does-not-exist", "modeId": "bypass"})
    check(resp.get("error", {}).get("code") == -32002
          and resp["error"].get("data", {}).get("sessionId") == "does-not-exist",
          "unknown session -> -32002 with data.sessionId", resp)
    resp, _ = call("session/set_config_option", {"sessionId": sid, "configId": "model", "value": "x"})
    check(resp.get("error", {}).get("code") == -32602, "undeclared config option -> -32602", resp)

    # 4. Switching announces itself.
    resp, before = call("session/set_mode", {"sessionId": sid, "modeId": "bypass"})
    mode_updates = [u for u in updates(before) if u.get("sessionUpdate") == "current_mode_update"]
    check("error" not in resp and resp["result"] == {}, "set_mode answers an empty result", resp)
    check(len(mode_updates) == 1 and mode_updates[0].get("currentModeId") == "bypass",
          "set_mode announces current_mode_update", mode_updates)

    # 5. A turn in bypass. write_file is gated by an explicit rule in this
    #    config, and an explicit rule asks in every mode, as in the app; what
    #    bypass skips is the write confirmation with its diff.
    answers["allow"].clear()
    answers["allow_always"].clear()
    answers["reject"].clear()
    resp, before = call("session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": "write it"}]})
    check(resp["result"].get("stopReason") == "end_turn", "bypass turn ends with end_turn", resp)
    bypass_reqs = answers["allow"] + answers["allow_always"]
    check(not any(is_confirmation(r) for r in bypass_reqs), "bypass turn skips the write confirmation",
          [r["params"]["toolCall"].get("title") for r in bypass_reqs])
    check(os.path.exists(out_file), "bypass turn wrote the file")
    kinds = [u.get("sessionUpdate") for u in updates(before)]
    check("tool_call" in kinds and "tool_call_update" in kinds, "tool call and its result are announced", kinds)
    # The title goes out as soon as the first message arrives, as in the app,
    # and so before the turn ends; usage follows each model response.
    check(bool(kinds) and kinds[0] == "session_info_update", "the title is announced as soon as the first message arrives", kinds)
    check(any(u.get("sessionUpdate") == "tool_call" and u.get("name") == "write_file" for u in updates(before)),
          "tool_call carries the tool's name")

    # 6. Back to supervised: the gated write is approved ("always allow", which
    #    must land in the shared rules file), then confirmed with its diff.
    call("session/set_mode", {"sessionId": sid, "modeId": "supervised"})
    answers["allow"].clear()
    answers["allow_always"].clear()
    choice["v"] = "allow_always"
    resp, before = call("session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": "write again"}]})
    choice["v"] = "allow"
    announced = {u.get("toolCallId") for u in updates(before) if u.get("sessionUpdate") == "tool_call"}
    reqs = answers["allow_always"] + answers["allow"]
    approvals = [r for r in reqs if not is_confirmation(r)]
    confirmations = [r for r in reqs if is_confirmation(r)]
    check(not any(m.get("method") == "session/prompt_complete" for m in before),
          "no notification outside the schema announces the end of a turn")
    check(len(approvals) >= 1, "supervised turn asks to approve the gated write", len(approvals))
    check(len(confirmations) >= 1, "the approved write is then confirmed with its diff", len(confirmations))
    check(all(r["params"]["toolCall"].get("toolCallId") in announced for r in approvals + confirmations),
          "every permission request names an announced tool call",
          [(r["params"]["toolCall"].get("toolCallId"), sorted(x for x in announced if x))
           for r in approvals + confirmations])
    if approvals:
        tc = approvals[0]["params"]["toolCall"]
        check(tc.get("name") == "write_file" and tc.get("status") == "pending",
              "approval request names the tool call and is pending", tc)
        opt_kinds = {o.get("kind") for o in approvals[0]["params"]["options"]}
        check({"allow_once", "allow_always", "reject_once"} <= opt_kinds,
              "approval request offers allow / always allow / reject", opt_kinds)
    if confirmations:
        tc = confirmations[0]["params"]["toolCall"]
        opt_ids = [o["optionId"] for o in confirmations[0]["params"]["options"]]
        check(tc.get("kind") == "edit" and tc.get("status") == "pending", "write confirmation is a pending edit", tc)
        check(tc.get("locations", [{}])[0].get("path") == out_file, "write confirmation names the file",
              tc.get("locations"))
        check(opt_ids == ["allow", "reject"], "write confirmation offers allow/reject", opt_ids)
    rules_path = os.path.join(home, ".ggcode", "permission_rules.json")
    rules = json.load(open(rules_path)) if os.path.exists(rules_path) else {}
    check(rules.get("tool_overrides", {}).get("write_file") == "allow",
          "'always allow' is written to the rules file every front-end shares", rules)

    # 7. session/list carries a title; session/load returns the session's mode.
    resp, _ = call("session/list", {"cwd": work})
    entry = next((s for s in resp["result"].get("sessions", []) if s.get("sessionId") == sid), None)
    check(entry is not None and entry.get("title") == "write it", "session/list returns the derived title", entry)
    call("session/close", {"sessionId": sid})
    resp, _ = call("session/load", {"sessionId": sid, "cwd": work, "mcpServers": []})
    check(resp.get("result", {}).get("modes", {}).get("currentModeId") == "supervised",
          "session/load returns the session's mode", resp)
    resp, _ = call("session/close", {"sessionId": "never-existed"})
    check("error" not in resp, "closing an unknown session succeeds", resp)

    # 8. SIGTERM ends the process promptly.
    t0 = time.time()
    proc.send_signal(signal.SIGTERM)
    try:
        code = proc.wait(timeout=5)
        check(True, "SIGTERM: process exited in %.2fs with code %s" % (time.time() - t0, code))
        check(code == 0, "SIGTERM: exit code is 0", code)
    except subprocess.TimeoutExpired:
        proc.kill()
        check(False, "SIGTERM: process still alive after 5s")
finally:
    if proc.poll() is None:
        proc.kill()

print("stderr tail:", open(stderr_path).read()[-600:].replace("\n", " | ") if failures else "(omitted)")
print("RESULT:", "PASS" if not failures else "FAIL (%d)" % len(failures))
sys.exit(1 if failures else 0)
