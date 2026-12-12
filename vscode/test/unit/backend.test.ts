import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";
import { BackendProcess, BackendStartupError, type BackendOptions } from "../../src/backend";
import { EXIT_RESTART_REQUESTED, SERVE_READY_TYPE } from "../../src/ready";

// The bundled test lives in dist/test/unit/, the helper in test/helpers/.
// It is spawned directly (shebang), exactly like the bundled ggcode binary.
const FAKE_BACKEND = path.resolve(__dirname, "..", "..", "..", "test", "helpers", "fake-backend.mjs");
// A shebang does not execute on Windows.
const skip = process.platform === "win32" ? "the fake backend is a shebang script" : false;

interface Exit {
  code: number | null;
  signal: NodeJS.Signals | null;
}

function fixture(mode = "", startupTimeoutMs = 5000): { opts: BackendOptions; dir: string } {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "ggcode-backend-test-"));
  fs.chmodSync(FAKE_BACKEND, 0o755);
  return {
    dir,
    opts: {
      binaryPath: FAKE_BACKEND,
      cwd: dir,
      env: { ...process.env, FAKE_MODE: mode },
      readyFile: path.join(dir, "state", "ready.json"),
      startupTimeoutMs,
    },
  };
}

function cleanup(dir: string): void {
  fs.rmSync(dir, { recursive: true, force: true });
}

async function waitForExit(exits: Exit[]): Promise<void> {
  const deadline = Date.now() + 5000;
  while (exits.length === 0 && Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
}

test("start() resolves with the handshake written to the ready file", { skip }, async () => {
  const { opts, dir } = fixture();
  try {
    const stderrLines: string[] = [];
    const proc = new BackendProcess({ ...opts, onStderrLine: (line) => stderrLines.push(line) });
    const ready = await proc.start();
    assert.equal(ready.type, SERVE_READY_TYPE);
    assert.equal(ready.pid, proc.pid);
    assert.equal(ready.configured, true);
    assert.equal(JSON.parse(fs.readFileSync(opts.readyFile, "utf8")).token, ready.token);
    assert.deepEqual(stderrLines, ["fake backend starting"]);
    assert.equal(proc.exit, undefined, "still running before stop()");

    await proc.stop();
    assert.deepEqual(proc.exit, { code: null, signal: "SIGTERM" });
  } finally {
    cleanup(dir);
  }
});

test("a handshake that only reaches stdout (no ready file) still starts the backend", { skip }, async () => {
  const { opts, dir } = fixture("stdout-only");
  try {
    const proc = new BackendProcess(opts);
    const ready = await proc.start();
    assert.equal(ready.token, `fake-token-${proc.pid}`);
    assert.ok(!fs.existsSync(opts.readyFile));
    await proc.stop();
    assert.ok(proc.exit);
  } finally {
    cleanup(dir);
  }
});

test("a stale ready file from an earlier run is never trusted", { skip }, async () => {
  const { opts, dir } = fixture("never-ready", 400);
  try {
    fs.mkdirSync(path.dirname(opts.readyFile), { recursive: true });
    fs.writeFileSync(opts.readyFile, JSON.stringify({ type: SERVE_READY_TYPE, addr: "127.0.0.1:1", token: "stale", configured: true }));
    const proc = new BackendProcess(opts);
    await assert.rejects(
      proc.start(),
      (err: unknown) => err instanceof BackendStartupError && /did not become ready/.test(err.message),
    );
  } finally {
    cleanup(dir);
  }
});

test("a backend that dies before it is ready fails with its stderr tail", { skip }, async () => {
  const { opts, dir } = fixture("exit-before-ready");
  try {
    const proc = new BackendProcess(opts);
    await assert.rejects(
      proc.start(),
      (err: unknown) =>
        err instanceof BackendStartupError && /exited with code 3/.test(err.message) && err.output.includes("config is invalid"),
    );
  } finally {
    cleanup(dir);
  }
});

test("a backend that never becomes ready times out and is killed", { skip }, async () => {
  const { opts, dir } = fixture("never-ready", 400);
  try {
    const proc = new BackendProcess(opts);
    await assert.rejects(
      proc.start(),
      (err: unknown) => err instanceof BackendStartupError && /did not become ready within 400 ms/.test(err.message),
    );
    assert.ok(proc.exit, "the stalled process must not be left running");
  } finally {
    cleanup(dir);
  }
});

test("an exit after startup is reported once, carrying the code (75 = restart requested)", { skip }, async () => {
  const { opts, dir } = fixture("exit75");
  try {
    const exits: Exit[] = [];
    const proc = new BackendProcess({ ...opts, onExit: (exit) => exits.push(exit) });
    await proc.start();
    await waitForExit(exits);
    assert.equal(exits.length, 1);
    assert.equal(exits[0].code, EXIT_RESTART_REQUESTED);
    await proc.stop();
    assert.equal(exits.length, 1, "stop() after an exit must not report it twice");
  } finally {
    cleanup(dir);
  }
});
