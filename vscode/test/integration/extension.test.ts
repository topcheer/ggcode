// Runs inside a real VS Code (see scripts/e2e-vscode.sh) against the ggcode
// extension installed from a packaged VSIX with the bundled runtime.
//
//   GGCODE_E2E_SCENARIO=fresh       a machine that never ran ggcode: the backend
//                                   must come up in setup mode, the wizard's
//                                   writes must configure it, a restart must
//                                   yield a working agent.
//   GGCODE_E2E_SCENARIO=configured  the same machine afterwards: full mode at
//                                   first start.
//   GGCODE_E2E_RESULT=<file>        observations are written here.
//   GGCODE_E2E_LLM_PORT=<port>      the fake OpenAI-compatible model server.
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as http from "node:http";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";
import { CUSTOM_VENDOR_VALUE, type OnboardUI } from "../../src/onboarding";
import { connectWs } from "../helpers/ws";

const EXT_ID = "topcheer.ggcode";
const FAKE_KEY = "test-key";

interface BackendInfo {
  state: string;
  error?: string;
  configured?: boolean;
  firstRun?: boolean;
  addr?: string;
  workspaceDir: string;
  binaryPath?: string;
  binarySource?: string;
}

interface GgcodeApi {
  backend(): BackendInfo;
  runOnboarding(ui: OnboardUI): Promise<{ vendor: string; endpoint: string; model: string }>;
  chatBridgeReady(): boolean;
}

function note(out: Record<string, unknown>): (key: string, value: unknown) => void {
  return (key, value) => {
    out[key] = value;
    const file = process.env.GGCODE_E2E_RESULT;
    if (file) fs.writeFileSync(file, JSON.stringify(out, null, 2));
  };
}

async function waitFor<T>(what: string, probe: () => Promise<T | undefined> | T | undefined, timeoutMs: number): Promise<T> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const value = await probe();
    if (value !== undefined) return value;
    if (Date.now() > deadline) throw new Error(`timed out waiting for ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 250));
  }
}

async function httpJson(
  method: string,
  baseUrl: string,
  route: string,
  token: string,
  body?: unknown,
): Promise<{ status: number; json: unknown }> {
  return new Promise((resolve, reject) => {
    const url = new URL(route, baseUrl);
    const payload = body === undefined ? undefined : JSON.stringify(body);
    const req = http.request(
      {
        hostname: url.hostname,
        port: url.port,
        path: `${url.pathname}${url.search}`,
        method,
        headers: {
          Authorization: `Bearer ${token}`,
          ...(payload ? { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(payload) } : {}),
        },
      },
      (res) => {
        let text = "";
        res.setEncoding("utf8");
        res.on("data", (chunk: string) => (text += chunk));
        res.on("end", () => {
          let json: unknown;
          try {
            json = text ? JSON.parse(text) : undefined;
          } catch {
            json = text;
          }
          resolve({ status: res.statusCode ?? 0, json });
        });
      },
    );
    req.on("error", reject);
    if (payload) req.write(payload);
    req.end();
  });
}

/** The wizard's questions, answered from a script. */
function scriptedUi(script: Array<{ step: "pick" | "pickOrType" | "input"; value: string }>): OnboardUI {
  let index = 0;
  const next = (step: "pick" | "pickOrType" | "input"): string => {
    const reply = script[index++];
    if (!reply || reply.step !== step) throw new Error(`onboarding asked for a ${step}, the script expected ${reply?.step ?? "nothing"}`);
    return reply.value;
  };
  return {
    pick: async (): Promise<string> => next("pick"),
    pickOrType: async (): Promise<string> => next("pickOrType"),
    input: async (): Promise<string> => next("input"),
    withProgress: <T>(_title: string, fn: () => Promise<T>) => fn(),
  };
}

// The handshake file lives in the product extension's global storage, which
// another extension cannot resolve; the e2e script passes the user-data dir.
/** Closes whatever QuickPick/InputBox is open (the extension's own interactive wizard). */
async function dismissPrompts(rounds = 8): Promise<void> {
  for (let i = 0; i < rounds; i++) {
    await vscode.commands.executeCommand("workbench.action.closeQuickOpen");
    await new Promise((resolve) => setTimeout(resolve, 150));
  }
}

function readHandshake(api: GgcodeApi): { addr: string; token: string } {
  const userDataDir = process.env.GGCODE_E2E_USER_DATA_DIR;
  if (!userDataDir) throw new Error("GGCODE_E2E_USER_DATA_DIR must point at the isolated user-data dir");
  const readyFile = path.join(userDataDir, "User", "globalStorage", EXT_ID, "serve", "ready.json");
  const raw = fs.readFileSync(readyFile, "utf8");
  const ready = JSON.parse(raw) as { addr: string; token: string; configured: boolean };
  assert.equal(ready.addr, api.backend().addr, "the ready file and the extension agree on the backend address");
  return { addr: ready.addr, token: ready.token };
}

/** One real chat turn over the WebSocket the embedded WebUI uses. */
async function chatRoundTrip(addr: string, token: string): Promise<{ seen: string[]; text: string; done: boolean }> {
  const url = new URL(`ws://${addr}/api/chat/ws?token=${encodeURIComponent(token)}`);
  const ws = await connectWs(url);
  try {
    ws.send({ type: "user_message", text: "Say hello." });
    await ws.wait((m) => m.type === "done", 60_000);
    const text = ws.messages.filter((m) => m.type === "text_delta").map((m) => String(m.text ?? "")).join("");
    return { seen: ws.messages.map((m) => String(m.type)), text, done: true };
  } finally {
    ws.close();
  }
}

export async function run(): Promise<void> {
  const out: Record<string, unknown> = { scenario: process.env.GGCODE_E2E_SCENARIO, ok: false };
  const record = note(out);
  try {
    const scenario = process.env.GGCODE_E2E_SCENARIO ?? "fresh";
    const ext = vscode.extensions.getExtension<GgcodeApi>(EXT_ID);
    if (!ext) throw new Error(`${EXT_ID} is not installed`);
    await ext.activate();
    const api = ext.exports;
    record("extensionVersion", ext.packageJSON.version);

    // Opening the chat view is the user's first action; it must start the backend.
    await vscode.commands.executeCommand("ggcode.openChat");
    const first = await waitFor(
      "the backend to come up",
      () => (api.backend().state === "ready" ? api.backend() : undefined),
      120_000,
    );
    record("firstStart", first);
    assert.equal(first.binarySource, "bundled", "the packaged extension must use the runtime shipped inside it");
    assert.ok(first.binaryPath && fs.existsSync(first.binaryPath), "the bundled runtime exists on disk");
    assert.equal(path.basename(path.dirname(first.binaryPath)), "bin");

    let current = readHandshake(api);

    if (scenario === "fresh") {
      assert.equal(
        first.configured,
        false,
        "a machine that never ran ggcode has no usable provider (provider-looking variables in this environment: " +
          Object.keys(process.env).filter((k) => /API_KEY|AUTH_TOKEN|BASE_URL/.test(k)).join(", ") +
          ")",
      );
      assert.equal(first.firstRun, true, "and is announced as a first run");

      const status = await httpJson("GET", `http://${current.addr}`, "/api/status", current.token);
      assert.equal(status.status, 200);
      record("setupStatus", status.json);
      assert.equal((status.json as { permission_mode?: string }).permission_mode, "setup");
      // On a first run the extension opens its own interactive wizard. This test
      // exercises the same wizard code through a scripted UI, so dismiss it.
      await dismissPrompts();

      const llmPort = process.env.GGCODE_E2E_LLM_PORT;
      assert.ok(llmPort, "GGCODE_E2E_LLM_PORT must point at the fake model server");
      const result = await api.runOnboarding(
        scriptedUi([
          { step: "pick", value: CUSTOM_VENDOR_VALUE },
          { step: "input", value: "E2E Fake" },
          { step: "pick", value: "openai" },
          { step: "input", value: `http://127.0.0.1:${llmPort}/v1` },
          { step: "input", value: FAKE_KEY },
          { step: "pickOrType", value: "fake-model" },
        ]),
      );
      record("onboarding", result);
      assert.deepEqual(result, { vendor: "e2e-fake", endpoint: "default", model: "fake-model", displayName: "E2E Fake", custom: true });

      // A setup-mode backend has no agent: the extension restarts it (here on request).
      await vscode.commands.executeCommand("ggcode.restartBackend");
      const after = await waitFor(
        "the backend to restart with the new config",
        () => (api.backend().state === "ready" && api.backend().configured === true ? api.backend() : undefined),
        120_000,
      );
      record("afterOnboarding", after);
      // The setup-mode process is gone; the new backend has a new address and token.
      Object.assign(current, readHandshake(api));
    } else {
      assert.equal(first.configured, true, "a configured machine starts in full mode");
      assert.equal(first.firstRun, false);
    }

    // What the wizard wrote is a standard ggcode config, on disk.
    const home = os.homedir();
    const configDir = path.join(home, ".ggcode");
    const yamlNames = fs.readdirSync(configDir).filter((name) => name.endsWith(".yaml"));
    const yaml = yamlNames.map((name) => fs.readFileSync(path.join(configDir, name), "utf8")).join("\n");
    assert.match(yaml, /vendor:\s*e2e-fake/);
    assert.ok(!yaml.includes(FAKE_KEY), "the API key never lands in a YAML file");
    const keysEnv = fs.readFileSync(path.join(configDir, "keys.env"), "utf8");
    assert.ok(keysEnv.includes(FAKE_KEY), "the API key is stored in keys.env");
    record("configFiles", fs.readdirSync(configDir));

    const active = await httpJson("GET", `http://${current.addr}`, "/api/config/active", current.token);
    assert.deepEqual(active.json, { vendor: "e2e-fake", endpoint: "default", model: "fake-model" });
    const chat = await chatRoundTrip(current.addr, current.token);
    record("chat", chat);
    assert.match(chat.text, /fake model/);

    // The embedded WebUI is really running inside the webview of this window.
    await waitFor("the WebUI inside the webview to answer the host", () => (api.chatBridgeReady() ? true : undefined), 60_000);
    record("chatBridgeReady", true);

    out.ok = true;
  } catch (err) {
    out.error = err instanceof Error ? err.stack ?? err.message : String(err);
    throw err;
  } finally {
    record("finishedAt", new Date().toISOString());
  }
}
