import { test } from "node:test";
import * as assert from "node:assert/strict";
import { parseServeReady, parseServeReadyLine, ReadyParseError, redactReady, SERVE_READY_TYPE, validateServeReady } from "../../src/ready";

const READY = {
  type: SERVE_READY_TYPE,
  addr: "127.0.0.1:52341",
  url: "http://127.0.0.1:52341",
  token: "secret-token",
  pid: 4242,
  version: "dev",
  workspace: "/work",
  config_path: "/work/.ggcode/ggcode.yaml",
  session_id: "s1",
  mode: "supervised",
  configured: true,
  first_run: false,
};

test("parses the handshake `ggcode serve` writes", () => {
  const ready = parseServeReady(JSON.stringify(READY));
  assert.equal(ready.addr, "127.0.0.1:52341");
  assert.equal(ready.url, "http://127.0.0.1:52341");
  assert.equal(ready.token, "secret-token");
  assert.equal(ready.pid, 4242);
  assert.equal(ready.configured, true);
  assert.equal(ready.first_run, false);
  assert.equal(ready.session_id, "s1");
});

test("a setup-mode handshake on a fresh machine is unconfigured and first-run", () => {
  const ready = validateServeReady({ ...READY, configured: false, first_run: true, session_id: undefined, mode: "setup" });
  assert.equal(ready.configured, false);
  assert.equal(ready.first_run, true);
  assert.equal(ready.mode, "setup");
});

test("url falls back to http://<addr>; missing booleans read as false", () => {
  const ready = validateServeReady({ type: SERVE_READY_TYPE, addr: "127.0.0.1:9", token: "t" });
  assert.equal(ready.url, "http://127.0.0.1:9");
  assert.equal(ready.configured, false);
  assert.equal(ready.first_run, false);
});

test("rejects anything that is not a complete handshake", () => {
  assert.throws(() => parseServeReady("not json"), ReadyParseError);
  assert.throws(() => parseServeReady("[1,2]"), ReadyParseError);
  assert.throws(() => validateServeReady({ type: "something.else", addr: "a", token: "t" }), /unexpected handshake type/);
  assert.throws(() => validateServeReady({ type: SERVE_READY_TYPE, token: "t" }), /"addr" is missing/);
  assert.throws(() => validateServeReady({ type: SERVE_READY_TYPE, addr: "a", token: "" }), /"token" is missing/);
});

test("stdout lines: noise is ignored, the handshake is found, a broken handshake is an error", () => {
  assert.equal(parseServeReadyLine("daemon listening"), undefined);
  assert.equal(parseServeReadyLine("{not json"), undefined);
  assert.equal(parseServeReadyLine('{"type":"other","addr":"a"}'), undefined);
  assert.equal(parseServeReadyLine("  " + JSON.stringify(READY) + "  ")?.pid, 4242);
  assert.throws(() => parseServeReadyLine(JSON.stringify({ ...READY, addr: "" })), ReadyParseError);
});

test("the redacted copy never carries the token", () => {
  const redacted = redactReady(parseServeReady(JSON.stringify(READY)));
  assert.notEqual(redacted.token, "secret-token");
  assert.ok(!JSON.stringify(redacted).includes("secret-token"));
});
