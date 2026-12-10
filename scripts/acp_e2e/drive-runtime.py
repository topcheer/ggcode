#!/usr/bin/env python3
"""Drive the real `ggcode acp` binary over stdio and check that a session runs
on what the interactive app runs on.

Usage: drive-runtime.py <ggcode-binary> <fake-llm-port> <fake-request-log>
fake_llm.py must be listening on the port and logging to the request log.
Exits non-zero if any check fails. Set ACP_E2E_WIRE_LOG=<file> to keep the
traffic.

What it checks, in order: the title capability, the configuration state of
session/new (mode, model and thought-level selectors), the usage and slash
commands announced once the session exists, that a slash command runs as its
template on the app's system prompt with the app's tools (memory, skills,
sub-agents, compaction, MCP), usage updates during a turn, session/set_title,
the model selector switching the session (by id, by bare name, and refusing
what cannot run), the thought level, set_mode keeping both API generations in
sync, a server from the configuration's mcp_servers reaching the session, a
second session in another directory (its own commands, its own model),
session/list with the client's title, renaming and loading a closed session,
and a clean exit.
"""
import json
import os
import queue
import subprocess
import sys
import tempfile
import threading
import time

BIN, PORT, LLM_LOG = sys.argv[1], int(sys.argv[2]), sys.argv[3]
HERE = os.path.dirname(os.path.abspath(__file__))
failures = []
wire_log = open(os.environ["ACP_E2E_WIRE_LOG"] + ".runtime", "w") if os.environ.get("ACP_E2E_WIRE_LOG") else None


def check(cond, label, detail=""):
    if cond:
        print("OK   " + label)
    else:
        print("FAIL " + label + (" -- " + str(detail)[:600] if detail != "" else ""))
        failures.append(label)


def log(line):
    if wire_log:
        wire_log.write(line[:400] + "\n")
        wire_log.flush()


def log_lines():
    if not os.path.exists(LLM_LOG):
        return 0
    with open(LLM_LOG) as f:
        return sum(1 for line in f if line.strip())


log_start = log_lines()

work = tempfile.mkdtemp(prefix="acp-rt-work-")
other = tempfile.mkdtemp(prefix="acp-rt-other-")
home = tempfile.mkdtemp(prefix="acp-rt-home-")

for directory, filename, body in [
    (work, "greet.md", "---\ndescription: Greets someone\nargument-hint: who to greet\n---\nSay hello to $ARGS, working in $DIR."),
    (other, "deploy.md", "---\ndescription: Ships it\n---\nDeploy $ARGS."),
]:
    os.makedirs(os.path.join(directory, ".ggcode", "commands"))
    with open(os.path.join(directory, ".ggcode", "commands", filename), "w") as f:
        f.write(body)

cfg = os.path.join(home, "ggcode.yaml")
with open(cfg, "w") as f:
    f.write(f"""vendor: fake
endpoint: local
model: fake-a
mcp_servers:
  - name: fake-mcp
    command: {sys.executable}
    args:
      - {os.path.join(HERE, "fake_mcp.py")}
vendors:
  fake:
    display_name: Fake
    api_key: test-key
    endpoints:
      local:
        display_name: Local fake
        protocol: openai
        base_url: http://127.0.0.1:{PORT}/v1
        default_model: fake-a
        models: [fake-a, fake-b]
      alt:
        display_name: Alt fake
        protocol: openai
        base_url: http://127.0.0.1:{PORT}/v1
        default_model: fake-c
        models: [fake-c]
""")

# The child gets no real credential: the built-in configuration names
# endpoints whose keys come from the environment or a shell profile, and the
# model picker lists every endpoint that can run. The checks are about the
# configured ones.
child_env = {k: v for k, v in os.environ.items() if "API_KEY" not in k and "TOKEN" not in k}
child_env["HOME"] = home
stderr_path = os.path.join(home, "stderr.log")
proc = subprocess.Popen([BIN, "acp", "--config", cfg], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                        stderr=open(stderr_path, "w"), env=child_env, cwd=work)

lines = queue.Queue()


def reader():
    for raw in proc.stdout:
        lines.put(raw.decode("utf-8", "replace"))
    lines.put(None)


threading.Thread(target=reader, daemon=True).start()

counter = {"n": 0}


def send(method, params):
    counter["n"] += 1
    msg = {"jsonrpc": "2.0", "id": "c%d" % counter["n"], "method": method, "params": params}
    proc.stdin.write((json.dumps(msg) + "\n").encode())
    proc.stdin.flush()
    log(">> " + json.dumps(msg)[:300])
    return msg["id"]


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
    msg = json.loads(line)
    log(line)
    if "method" in msg and isinstance(msg.get("id"), int):
        # The agent asks the client something: answer it like a user who allows.
        if msg["method"] == "session/request_permission":
            proc.stdin.write((json.dumps({"jsonrpc": "2.0", "id": msg["id"],
                                          "result": {"outcome": {"outcome": "selected", "optionId": "allow"}}}) + "\n").encode())
            proc.stdin.flush()
        return next_msg(timeout)
    return msg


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


def drain(seconds=1.0):
    """Everything that reaches the wire until it is quiet for `seconds`."""
    out = []
    while True:
        msg = next_msg(timeout=seconds)
        if msg is None:
            return out
        out.append(msg)


def updates(msgs):
    out = []
    for m in msgs:
        if m.get("method") == "session/update":
            out.append(m["params"].get("update", {}))
    return out


def llm_entries():
    """What the fake model was asked since this driver started."""
    if not os.path.exists(LLM_LOG):
        return []
    with open(LLM_LOG) as f:
        return [json.loads(line) for line in f if line.strip()][log_start:]


def options_of(msg):
    result = msg.get("result") or {}
    return {o["id"]: o for o in (result.get("configOptions") or [])}


def prompt(sid, text):
    return call("session/prompt", {"sessionId": sid, "prompt": [{"type": "text", "text": text}]})


# 1. The handshake advertises session/set_title.
resp, _ = call("initialize", {"protocolVersion": 1, "clientCapabilities": {}})
caps = resp["result"]["agentCapabilities"]
check(caps.get("sessionCapabilities", {}).get("title") == {}, "initialize advertises sessionCapabilities.title")

# 2. session/new: the configuration state a session starts with.
resp, _ = call("session/new", {"cwd": work, "mcpServers": []})
sid = resp["result"]["sessionId"]
options = options_of(resp)
check(list(options) == ["mode", "model", "thought_level"], "config options are mode, model, thought level", list(options))
model = options["model"]
check(model["category"] == "model" and model["type"] == "select", "the model selector is a select of category model", model)
check(model["currentValue"] == "fake/local/fake-a", "the model selector starts at the configured selection", model["currentValue"])
values = [o["value"] for o in model["options"]]
check(values[:2] == ["fake/local/fake-a", "fake/local/fake-b"] and "fake/alt/fake-c" in values,
      "every configured model is a choice, the session's endpoint first", values[:4])
names = {o["value"]: o["name"] for o in model["options"]}
check(names["fake/local/fake-a"] == "fake-a" and names["fake/alt/fake-c"] == "fake-c (fake/alt)",
      "another endpoint's model carries its endpoint in its name", names)
check(options["thought_level"]["category"] == "thought_level", "the thought level is offered for a model that takes one",
      options["thought_level"])

# 3. What follows the response.
after = drain(1.0)
kinds = [u.get("sessionUpdate") for u in updates(after)]
check("usage_update" in kinds, "a new session is announced with usage_update after the response", kinds)
check("available_commands_update" in kinds, "a session with slash commands announces them after the response", kinds)
usage = [u for u in updates(after) if u.get("sessionUpdate") == "usage_update"]
check(len(usage) == 1 and usage[0].get("used") == 0 and usage[0].get("size", 0) > 0,
      "the usage update reports an empty context in a known window", usage)
commands = [u for u in updates(after) if u.get("sessionUpdate") == "available_commands_update"]
announced = (commands[0].get("availableCommands") if commands else None) or []
check([c["name"] for c in announced] == ["greet"], "the session's own slash command is announced", announced)
check(bool(announced) and announced[0]["description"] == "Greets someone"
      and announced[0].get("input", {}).get("hint") == "who to greet",
      "the command carries its description and argument hint", announced)

# 4. A slash command runs as its template, on the app's prompt and tools.
resp, before = prompt(sid, "/greet world")
check(resp.get("result", {}).get("stopReason") == "end_turn", "a slash-command prompt ends the turn", resp)
entries = llm_entries()
check(bool(entries) and entries[0]["last"]["content"] == "Say hello to world, working in %s." % work,
      "the command reached the model as its template", entries[0]["last"] if entries else None)
system = "\n".join(entries[0]["system"]) if entries else ""
check("Available tools:" in system and "Available tools: none" not in system, "the system prompt lists the session's tools")
for needle, label in [("## Skills", "the skills section"), ("## Memory", "the memory pointer"),
                      ("## Phase loop", "the phase-loop section"), ("greet", "the session's command among the custom commands")]:
    check(needle in system, "the system prompt carries %s" % label)
offered = entries[0]["tools"] if entries else []
for want in ("save_memory", "memory_recall", "delete_memory", "recall_experience", "recall_toolflow", "symbols", "skill",
             "create_skill", "spawn_agent", "use_namedagent", "wait_agent", "compact_context", "recall_compacted",
             "list_mcp_capabilities", "get_mcp_prompt", "read_mcp_resource", "config"):
    check(want in offered, "the model is offered %s" % want, offered)
turn_usage = [u for u in updates(before) if u.get("sessionUpdate") == "usage_update"]
check(len(turn_usage) >= 1 and turn_usage[-1].get("used", 0) > 0, "a turn reports the context it has in use", turn_usage)
titles = [u for u in updates(before) if u.get("sessionUpdate") == "session_info_update"]
check(len(titles) == 1 and titles[0].get("title", "").startswith("Say hello to world"),
      "the first message titles the session at once", titles)

# 5. A tool call turn.
resp, before = prompt(sid, '[[call:list_directory:{"path":"."}]] look around')
calls = [u for u in updates(before) if u.get("sessionUpdate") == "tool_call"]
results = [u for u in updates(before) if u.get("sessionUpdate") == "tool_call_update"]
check(len(calls) == 1 and calls[0].get("name") == "list_directory" and results
      and results[-1].get("status") == "completed",
      "a tool call is announced and its result reported", updates(before))
check(all("cost" not in u for u in turn_usage), "no cost is claimed for a model nobody priced")

# 6. The client names the session.
resp, before = call("session/set_title", {"sessionId": sid, "title": "  The\n  greeting   check "})
check(resp.get("result", {}).get("title") == "The greeting check", "session/set_title stores the normalized title", resp)
info = [u for u in updates(before + drain(0.5)) if u.get("sessionUpdate") == "session_info_update"]
check(any(u.get("title") == "The greeting check" and "updatedAt" in u for u in info),
      "the new title is announced with a timestamp", info)

# 7. The model selector switches the session.
resp, _ = call("session/set_config_option", {"sessionId": sid, "configId": "model", "value": "fake/alt/fake-c"})
options = options_of(resp)
check(resp.get("result") is not None and options["model"]["currentValue"] == "fake/alt/fake-c",
      "the model selector switches to another endpoint's model", resp)
prompt(sid, "which model now")
check(llm_entries()[-1]["model"] == "fake-c", "the next turn runs on the switched model", llm_entries()[-1]["model"])
resp, _ = call("session/set_config_option", {"sessionId": sid, "configId": "model", "value": "fake-b"})
check(resp.get("result") is not None and options_of(resp)["model"]["currentValue"] == "fake/local/fake-b",
      "a model name alone switches when it is unambiguous", resp)
prompt(sid, "and now")
check(llm_entries()[-1]["model"] == "fake-b", "the next turn runs on the model named alone", llm_entries()[-1]["model"])
resp, _ = call("session/set_config_option", {"sessionId": sid, "configId": "model", "value": "no-such-model"})
check((resp.get("error") or {}).get("code") == -32602, "an unknown model is invalid params", resp)
prompt(sid, "still here")
check(llm_entries()[-1]["model"] == "fake-b", "a refused switch leaves the session on its model", llm_entries()[-1]["model"])

# 8. The thought level.
resp, _ = call("session/set_config_option", {"sessionId": sid, "configId": "thought_level", "value": "high"})
check(resp.get("result") is not None and options_of(resp)["thought_level"]["currentValue"] == "high",
      "the thought level is set", resp)
resp, _ = call("session/set_config_option", {"sessionId": sid, "configId": "thought_level", "value": "max"})
check((resp.get("error") or {}).get("code") == -32602, "an unknown thought level is invalid params", resp)

# 9. The mode keeps both API generations in sync.
resp, before = call("session/set_mode", {"sessionId": sid, "modeId": "bypass"})
msgs = before + drain(0.5)
mode_updates = updates(msgs)
kinds = sorted(u.get("sessionUpdate") for u in mode_updates
                if u.get("sessionUpdate") in ("current_mode_update", "config_option_update"))
check(kinds == ["config_option_update", "current_mode_update"], "set_mode is followed by both mode notifications",
      [u.get("sessionUpdate") for u in mode_updates])
current = [u for u in mode_updates if u.get("sessionUpdate") == "current_mode_update"]
check(bool(current) and current[0].get("currentModeId") == "bypass", "current_mode_update names the new mode", current)
config_update = [u for u in mode_updates if u.get("sessionUpdate") == "config_option_update"]
mode_option = {o["id"]: o for o in (config_update[0].get("configOptions") or [])}.get("mode") if config_update else None
check(mode_option is not None and mode_option["currentValue"] == "bypass",
      "config_option_update carries the new mode", config_update)

# 10. A server from the configuration's mcp_servers reaches the session.
mcp_tool = "mcp__fake-mcp__echo"
seen = False
for i in range(12):
    prompt(sid, "ping %d" % i)
    if mcp_tool in llm_entries()[-1]["tools"]:
        seen = True
        break
    time.sleep(1.5)
check(seen, "a configured MCP server's tool is offered to the model",
      llm_entries()[-1]["tools"] if llm_entries() else None)
resp, before = prompt(sid, '[[call:%s:{"text":"hi"}]] use the server' % mcp_tool)
results = [u for u in updates(before) if u.get("sessionUpdate") == "tool_call_update"]
check(bool(results) and results[-1].get("status") == "completed" and "echo: hi" in json.dumps(results[-1]),
      "the MCP tool runs and its result is reported", results)

# 11. Another session, another directory: its own commands, its own model.
resp, _ = call("session/new", {"cwd": other, "mcpServers": []})
sid2 = resp["result"]["sessionId"]
check(options_of(resp)["model"]["currentValue"] == "fake/local/fake-a",
      "a new session starts at the configured model, not another session's choice", options_of(resp)["model"])
after2 = drain(1.0)
announced2 = [c for u in updates(after2) if u.get("sessionUpdate") == "available_commands_update"
              for c in u.get("availableCommands", [])]
check([c["name"] for c in announced2] == ["deploy"], "a session of another directory is told that directory's commands", announced2)

# 12. The list shows the client's title; a loaded session reports its usage.
resp, _ = call("session/list", {"cwd": work})
sessions = resp["result"]["sessions"]
check(any(s["sessionId"] == sid and s.get("title") == "The greeting check" for s in sessions),
      "session/list carries the title the client set", sessions)
resp, _ = call("session/close", {"sessionId": sid})
check(resp.get("result") == {}, "session/close succeeds")
resp, _ = call("session/set_title", {"sessionId": sid, "title": "Renamed while closed"})
check(resp.get("result", {}).get("title") == "Renamed while closed", "a session that is not active can be renamed", resp)
resp, _ = call("session/load", {"sessionId": sid, "cwd": work, "mcpServers": []})
check(resp.get("result") is not None, "the renamed session loads", resp)
after3 = drain(1.0)
loaded_usage = [u for u in updates(after3) if u.get("sessionUpdate") == "usage_update"]
check(len(loaded_usage) == 1 and loaded_usage[0].get("used", 0) > 0,
      "a loaded session reports the context its last turn left", loaded_usage)

# 13. A clean exit.
proc.stdin.close()
try:
    code = proc.wait(timeout=15)
except subprocess.TimeoutExpired:
    proc.kill()
    code = "timeout"
stderr = open(stderr_path).read()
check(code == 0, "the agent exits cleanly when the client disconnects", code)
check("panic" not in stderr, "no panic on the agent's stderr", stderr[-600:])

print("\nRESULT: %s (%d failed)" % ("FAIL" if failures else "PASS", len(failures)))
sys.exit(1 if failures else 0)
