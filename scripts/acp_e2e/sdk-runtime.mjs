#!/usr/bin/env node
/**
 * Drive `ggcode acp` through the official ACP SDK and check that the runtime
 * surface parses with the schemas real clients use: the model and
 * thought-level selectors, usage_update, available_commands_update,
 * config_option_update and session_info_update. An update the SDK cannot
 * validate never reaches the client's callback.
 *
 * Usage: node sdk-runtime.mjs <ggcode-binary> <fake-llm-port> <sdk-dir>
 *
 * <sdk-dir> is the SDK package inside a scratch project (see sdk-client.mjs).
 * scripts/acp_e2e/run.sh runs this when ACP_E2E_SDK_DIR points at it.
 * fake_llm.py must be listening on the port. Exits non-zero if any check fails.
 */
import { spawn } from "node:child_process";
import { mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { Readable, Writable } from "node:stream";
import { pathToFileURL } from "node:url";

const [BIN, PORT, SDK_DIR] = process.argv.slice(2);
if (!BIN || !PORT || !SDK_DIR) {
  console.error("usage: sdk-runtime.mjs <ggcode-binary> <fake-llm-port> <sdk-dir>");
  process.exit(2);
}
const acp = await import(pathToFileURL(join(SDK_DIR, "dist", "acp.js")).href);

const failures = [];
function check(cond, label, detail = "") {
  if (cond) {
    console.log("OK   " + label);
  } else {
    console.log("FAIL " + label + (detail !== "" ? " -- " + JSON.stringify(detail).slice(0, 500) : ""));
    failures.push(label);
  }
}

// What the SDK cannot make sense of ends up on the console.
const sdkComplaints = [];
for (const level of ["error", "warn"]) {
  const orig = console[level];
  console[level] = (...args) => {
    sdkComplaints.push(args.map((a) => (typeof a === "string" ? a : JSON.stringify(a))).join(" "));
    orig.apply(console, args);
  };
}

const work = mkdtempSync(join(tmpdir(), "acp-sdk-rt-work-"));
const home = mkdtempSync(join(tmpdir(), "acp-sdk-rt-home-"));
mkdirSync(join(work, ".ggcode", "commands"), { recursive: true });
writeFileSync(join(work, ".ggcode", "commands", "greet.md"),
  "---\ndescription: Greets someone\nargument-hint: who to greet\n---\nSay hello to $ARGS.\n");
const cfg = join(home, "ggcode.yaml");
writeFileSync(cfg, `vendor: fake
endpoint: local
model: fake-a
vendors:
  fake:
    display_name: Fake
    api_key: test-key
    endpoints:
      local:
        display_name: Local fake
        protocol: openai
        base_url: http://127.0.0.1:${PORT}/v1
        default_model: fake-a
        models: [fake-a, fake-b]
`);

// No real credential: the model picker lists every endpoint that can run.
const env = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.includes("API_KEY") && !k.includes("TOKEN")));
env.HOME = home;
const child = spawn(BIN, ["acp", "--config", cfg], { stdio: ["pipe", "pipe", "pipe"], env, cwd: work });
let stderr = "";
child.stderr.on("data", (d) => { stderr += d; });
const exited = new Promise((resolve) => child.on("exit", (code) => resolve(code)));

const seen = { updates: [] };
const connection = new acp.ClientSideConnection(
  () => ({
    sessionUpdate: async (params) => { seen.updates.push(params.update); },
    requestPermission: async () => ({ outcome: { outcome: "selected", optionId: "allow" } }),
  }),
  // output is where the SDK writes (the agent's stdin), input is what it reads.
  acp.ndJsonStream(Writable.toWeb(child.stdin), Readable.toWeb(child.stdout)),
);

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const kinds = () => seen.updates.map((u) => u.sessionUpdate);

try {
  const init = await connection.initialize({ protocolVersion: 1, clientCapabilities: {} });
  check(init.agentCapabilities.sessionCapabilities?.title !== undefined,
    "SDK: initialize carries the title capability", init.agentCapabilities);

  const session = await connection.newSession({ cwd: work, mcpServers: [] });
  const options = session.configOptions ?? [];
  check(options.map((o) => o.id).join(",") === "mode,model,thought_level",
    "SDK: session/new parses mode, model and thought level options", options);
  const model = options.find((o) => o.id === "model");
  check(model?.category === "model" && model?.type === "select" && Array.isArray(model?.options),
    "SDK: the model option is a well-formed select", model);
  check(model?.options.every((o) => typeof o.value === "string" && typeof o.name === "string"),
    "SDK: every model choice has a value and a name", model?.options);
  check(session.modes?.currentModeId === "supervised" && Array.isArray(session.modes?.availableModes),
    "SDK: session/new parses the modes state", session.modes);

  await sleep(500);
  check(kinds().includes("usage_update"), "SDK: usage_update reaches the client", kinds());
  check(kinds().includes("available_commands_update"), "SDK: available_commands_update reaches the client", kinds());
  const commands = seen.updates.find((u) => u.sessionUpdate === "available_commands_update");
  check(commands?.availableCommands?.every((c) => typeof c.name === "string" && typeof c.description === "string"),
    "SDK: available commands carry name and description", commands);

  const switched = await connection.setSessionConfigOption({ sessionId: session.sessionId, configId: "model", value: "fake/local/fake-b" });
  const after = switched.configOptions.find((o) => o.id === "model");
  check(after?.currentValue === "fake/local/fake-b", "SDK: set_config_option answers with the switched model", switched.configOptions);

  await connection.setSessionMode({ sessionId: session.sessionId, modeId: "bypass" });
  await sleep(300);
  check(kinds().includes("current_mode_update") && kinds().includes("config_option_update"),
    "SDK: both mode notifications parse", kinds());
  const config = seen.updates.find((u) => u.sessionUpdate === "config_option_update");
  check(Array.isArray(config?.configOptions) && config.configOptions.some((o) => o.id === "mode" && o.currentValue === "bypass"),
    "SDK: config_option_update carries the full state", config);

  const result = await connection.prompt({ sessionId: session.sessionId, prompt: [{ type: "text", text: "hello from the official SDK" }] });
  check(result.stopReason === "end_turn", "SDK: the turn ends with end_turn", result);
  await sleep(500);
  check(kinds().includes("session_info_update"), "SDK: session_info_update reaches the client", kinds());
  const usage = seen.updates.filter((u) => u.sessionUpdate === "usage_update");
  check(usage.length >= 2 && usage.at(-1).used > 0 && usage.at(-1).size > 0,
    "SDK: usage updates carry used and size", usage.at(-1));
} catch (err) {
  check(false, "SDK: the exchange threw", String(err));
}

const complaints = sdkComplaints.filter((line) => !/FAIL|ExperimentalWarning|trace-warnings/.test(line));
check(complaints.length === 0, "SDK: nothing the SDK could not parse", complaints.slice(0, 5));

child.stdin.end();
const code = await Promise.race([exited, sleep(10000).then(() => "timeout")]);
check(code === 0, "SDK: the agent exits cleanly", code);
check(!/panic/.test(stderr), "SDK: no panic on the agent's stderr", stderr.slice(-400));

console.log(`\nRESULT: ${failures.length ? "FAIL" : "PASS"} (${failures.length} failed)`);
process.exit(failures.length ? 1 : 0);
