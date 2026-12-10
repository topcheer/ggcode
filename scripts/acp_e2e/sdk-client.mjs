#!/usr/bin/env node
/**
 * Drive `ggcode acp` through the official ACP SDK, so that the wire is checked
 * by the schemas the real clients use (the VS Code ACP Client bundles this SDK).
 *
 * Usage: node sdk-client.mjs <ggcode-binary> <fake-llm-port> <out-path-file> <sdk-dir>
 *
 * <sdk-dir> is the SDK package inside a scratch project:
 *   mkdir -p /tmp/acp-sdk && cd /tmp/acp-sdk && npm init -y >/dev/null \
 *     && npm install @agentclientprotocol/sdk@0.21.1
 *   <sdk-dir> = /tmp/acp-sdk/node_modules/@agentclientprotocol/sdk
 *
 * scripts/acp_e2e/run.sh runs this after its own checks when ACP_E2E_SDK_DIR
 * points at that directory. fake_llm.py must be listening on the port.
 * Exits non-zero if any check fails.
 */
import { spawn } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable, Writable } from "node:stream";
import { pathToFileURL } from "node:url";

const [BIN, PORT, OUT_PATH_FILE, SDK_DIR] = process.argv.slice(2);
if (!BIN || !PORT || !OUT_PATH_FILE || !SDK_DIR) {
  console.error("usage: sdk-client.mjs <ggcode-binary> <fake-llm-port> <out-path-file> <sdk-dir>");
  process.exit(2);
}
const acp = await import(pathToFileURL(join(SDK_DIR, "dist", "acp.js")).href);

const failures = [];
function check(cond, label, detail = "") {
  if (cond) {
    console.log("OK   " + label);
  } else {
    console.log("FAIL " + label + (detail !== "" ? " -- " + JSON.stringify(detail) : ""));
    failures.push(label);
  }
}

const work = mkdtempSync(join(tmpdir(), "acp-sdk-work-"));
const home = mkdtempSync(join(tmpdir(), "acp-sdk-home-"));
const outFile = join(work, "out.txt");
writeFileSync(OUT_PATH_FILE, outFile);
const cfg = join(home, "ggcode.yaml");
// write_file is gated, so a supervised turn has an approval to ask for.
writeFileSync(cfg, `vendor: fake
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
        base_url: http://127.0.0.1:${PORT}/v1
        default_model: fake-model
        models: [fake-model]
`);

const child = spawn(BIN, ["acp", "--config", cfg], {
  stdio: ["pipe", "pipe", "pipe"],
  env: { ...process.env, HOME: home },
  cwd: work,
});
let stderr = "";
child.stderr.on("data", (d) => { stderr += d; });

const seen = { updates: [], permissions: [], choice: "allow" };

/** The client callbacks, as the extension implements them. */
class Client {
  async requestPermission(params) {
    seen.permissions.push(params);
    const options = params.options;
    const pick = (seen.choice === "allow_always" && options.some((o) => o.kind === "allow_always"))
      ? options.find((o) => o.kind === "allow_always")
      : options.find((o) => o.kind === "allow_once");
    return { outcome: { outcome: "selected", optionId: pick.optionId } };
  }

  async sessionUpdate(params) {
    seen.updates.push(params.update);
  }
}

const connection = new acp.ClientSideConnection(
  () => new Client(),
  acp.ndJsonStream(Writable.toWeb(child.stdin), Readable.toWeb(child.stdout)),
);

const kinds = () => seen.updates.map((u) => u.sessionUpdate);
const describePermissions = (list) => list.map((p) => ({
  title: p.toolCall?.title, name: p.toolCall?.name, id: p.toolCall?.toolCallId,
  options: p.options?.map((o) => o.optionId),
}));

/** The write confirmation offers allow/reject only; an approval also offers "always allow". */
const isConfirmation = (p) => {
  const offered = (p.options ?? []).map((o) => o.kind).sort().join(",");
  return offered === "allow_once,reject_once";
};

const take = () => {
  const updates = seen.updates;
  const permissions = seen.permissions;
  seen.updates = [];
  seen.permissions = [];
  return { updates, permissions };
};

let exitInfo = null;
child.on("exit", (code, signal) => { exitInfo = { code, signal }; });

try {
  // 1. Handshake, through the SDK's own request and response schemas.
  const init = await connection.initialize({
    protocolVersion: acp.PROTOCOL_VERSION,
    clientCapabilities: { fs: { readTextFile: false, writeTextFile: false } },
  });
  check(init.protocolVersion === 1, "SDK: initialize negotiates protocol 1", init);
  check(init.agentCapabilities?.loadSession === true, "SDK: loadSession capability advertised", init.agentCapabilities);
  check(init.agentCapabilities?.sessionCapabilities?.list != null, "SDK: session list capability advertised",
    init.agentCapabilities);

  // 2. A session: the mode state and the config options, as the SDK types them.
  const session = await connection.newSession({ cwd: work, mcpServers: [] });
  const sid = session.sessionId;
  check(session.modes?.currentModeId === "supervised", "SDK: session/new reports the real current mode", session.modes);
  check(JSON.stringify(session.modes?.availableModes?.map((m) => m.id)) === '["supervised","bypass"]',
    "SDK: session/new offers exactly the switchable modes", session.modes);
  const modeOption = session.configOptions?.find((o) => o.id === "mode" && o.category === "mode");
  check(modeOption?.currentValue === "supervised"
    && JSON.stringify(modeOption.options?.map((o) => o.value)) === '["supervised","bypass"]',
    "SDK: the mode selector is a category-mode select with {value, name} options", session.configOptions);

  // 3. The spec's error codes, as the SDK's RequestError.
  const expectError = async (label, code, run) => {
    try {
      await run();
      check(false, label, "no error");
    } catch (e) {
      check(e instanceof acp.RequestError && e.code === code, label, { code: e?.code, message: e?.message, data: e?.data });
      return e;
    }
    return null;
  };
  await expectError("SDK: unknown mode -> -32602", -32602,
    () => connection.setSessionMode({ sessionId: sid, modeId: "banana" }));
  const unknown = await expectError("SDK: unknown session -> -32002 with data.sessionId", -32002,
    () => connection.setSessionMode({ sessionId: "does-not-exist", modeId: "bypass" }));
  check(unknown?.data?.sessionId === "does-not-exist", "SDK: data.sessionId names the session", unknown?.data);
  await expectError("SDK: undeclared config option -> -32602", -32602,
    () => connection.setSessionConfigOption({ sessionId: sid, configId: "model", value: "x" }));

  // 4. Switching: through set_mode and through the config option.
  take();
  await connection.setSessionMode({ sessionId: sid, modeId: "bypass" });
  let taken = take();
  check(taken.updates.some((u) => u.sessionUpdate === "current_mode_update" && u.currentModeId === "bypass"),
    "SDK: set_mode announces current_mode_update", kinds());

  // 5. A turn in bypass writes without asking.
  let result = await connection.prompt({
    sessionId: sid,
    prompt: [{ type: "text", text: "write it" }],
  });
  taken = take();
  check(result.stopReason === "end_turn", "SDK: bypass turn ends with end_turn", result);
  // write_file is gated by an explicit rule in this config, and an explicit
  // rule asks in every mode (as in the app); what bypass skips is the write
  // confirmation. The SDK strips `name` (older schema), so requests are told
  // apart by what they offer: a confirmation has allow/reject only.
  check(taken.permissions.filter(isConfirmation).length === 0,
    "SDK: bypass turn skips the write confirmation", describePermissions(taken.permissions));
  check(readFileSync(outFile, "utf8").length > 0, "SDK: bypass turn wrote the file");
  // (The tool call's `name` is checked by drive.py: SDK 0.21.1 predates that
  // schema field and strips it.)
  check(taken.updates.some((u) => u.sessionUpdate === "session_info_update" && u.title === "write it"),
    "SDK: the session is titled by its first user message", kinds());
  // The title goes out as soon as the first message arrives, as in the app,
  // and so before the turn ends.
  check(taken.updates[0]?.sessionUpdate === "session_info_update",
    "SDK: everything the turn produced arrives before the response", kinds());

  // 6. Back to supervised through the config option: approval, then the write
  //    confirmation; "always allow" lands in the shared rules file.
  const config = await connection.setSessionConfigOption({ sessionId: sid, configId: "mode", value: "supervised" });
  check(config.configOptions?.find((o) => o.id === "mode")?.currentValue === "supervised",
    "SDK: set_config_option answers the applied mode", config);
  take();
  seen.choice = "allow_always";
  result = await connection.prompt({
    sessionId: sid,
    prompt: [{ type: "text", text: "write again" }],
  });
  seen.choice = "allow";
  taken = take();
  check(result.stopReason === "end_turn", "SDK: supervised turn ends with end_turn", result);
  const announced = new Set(taken.updates.filter((u) => u.sessionUpdate === "tool_call").map((u) => u.toolCallId));
  const approvals = taken.permissions.filter((p) => !isConfirmation(p));
  const confirmations = taken.permissions.filter(isConfirmation);
  check(approvals.length >= 1, "SDK: supervised turn asks to approve the gated write", describePermissions(taken.permissions));
  check(confirmations.length >= 1, "SDK: the approved write is then confirmed with its diff", confirmations.length);
  check(taken.permissions.every((p) => announced.has(p.toolCall?.toolCallId)),
    "SDK: every permission request names an announced tool call",
    taken.permissions.map((p) => [p.toolCall?.toolCallId, [...announced]]));
  check(approvals.every((p) => p.toolCall?.status === "pending" && p.toolCall?.rawInput != null),
    "SDK: approval requests are pending and carry the arguments", approvals.map((p) => p.toolCall));
  check(approvals.every((p) => ["allow_once", "allow_always", "reject_once"].every((k) => p.options.some((o) => o.kind === k))),
    "SDK: approval requests offer allow / always allow / reject", approvals.map((p) => p.options));
  check(confirmations.every((p) => p.toolCall?.kind === "edit" && p.toolCall?.locations?.some((l) => l.path === outFile)),
    "SDK: write confirmations are edits naming the file", confirmations.map((p) => p.toolCall));
  const rulesPath = join(home, ".ggcode", "permission_rules.json");
  const rules = readFileSync(rulesPath, "utf8");
  check(JSON.parse(rules).tool_overrides?.write_file === "allow",
    "SDK: 'always allow' is written to the rules file every front-end shares", rules);

  // 7. Sessions: titles in the list, the mode after a load, an idempotent close.
  const list = await connection.listSessions({ cwd: work });
  check(list.sessions?.some((s) => s.sessionId === sid && s.title === "write it"),
    "SDK: session/list returns the derived title", list);
  await connection.closeSession({ sessionId: sid });
  const loaded = await connection.loadSession({ sessionId: sid, cwd: work, mcpServers: [] });
  check(loaded.modes?.currentModeId === "supervised", "SDK: session/load returns the session's mode", loaded);
  await connection.closeSession({ sessionId: "never-existed" });
  check(true, "SDK: closing an unknown session succeeds");

  // 8. SIGTERM ends the process promptly.
  const t0 = Date.now();
  child.kill("SIGTERM");
  await new Promise((resolve) => {
    const timer = setInterval(() => {
      if (exitInfo) { clearInterval(timer); resolve(); }
    }, 20);
    setTimeout(() => { clearInterval(timer); resolve(); }, 5000);
  });
  check(exitInfo !== null, "SDK: SIGTERM ends the process", { exitInfo, seconds: (Date.now() - t0) / 1000 });
  check(exitInfo?.code === 0, "SDK: SIGTERM exit code is 0", exitInfo);
} catch (e) {
  check(false, "SDK: unexpected failure", { message: e?.message, stack: e?.stack?.split("\n").slice(0, 4), stderr: stderr.slice(-800) });
} finally {
  if (exitInfo === null) child.kill("SIGKILL");
}

console.log("stderr tail:", failures ? stderr.slice(-600).replace(/\n/g, " | ") : "(omitted)");
console.log("RESULT (official SDK):", failures.length ? `FAIL (${failures.length})` : "PASS");
process.exit(failures.length ? 1 : 0);
