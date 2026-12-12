import { test } from "node:test";
import * as assert from "node:assert/strict";
import { nodeBackendDeps } from "../../src/backend";
import { parseProbeSummary, probeFailureDetail, runToCompletion } from "../../src/probe";

const SUMMARY = "Summary: 2 endpoints tested, 1 OK, 1 failed, 0 timeout, 0 other";

test("parses the summary line ggcode llm-probe prints", () => {
  assert.deepEqual(parseProbeSummary(`VENDOR/ENDPOINT ...\n${SUMMARY}\n\nUsage accuracy...`), {
    tested: 2,
    ok: 1,
    failed: 1,
    timeout: 0,
    other: 0,
  });
  assert.deepEqual(parseProbeSummary("Summary: 1 endpoints tested, 1 OK, 0 failed, 0 timeout, 0 other"), {
    tested: 1,
    ok: 1,
    failed: 0,
    timeout: 0,
    other: 0,
  });
});

test("no summary line means the probe did not run to completion", () => {
  assert.equal(parseProbeSummary(""), undefined);
  assert.equal(parseProbeSummary("Error: vendor \"x\" is not configured"), undefined);
  assert.equal(parseProbeSummary("Usage accuracy (estimate vs real input tokens):"), undefined);
});

test("the failing row is reported for the warning", () => {
  const stdout = "fake/default  openai  m  AUTH_FAIL  -  -\n    cause: 401 Unauthorized (invalid api key)\n" + SUMMARY;
  assert.match(probeFailureDetail(stdout, "") ?? "", /401 Unauthorized/);
  assert.match(probeFailureDetail("", "Error: config is invalid") ?? "", /config is invalid/);
  assert.equal(probeFailureDetail("Summary: 1 endpoints tested, 0 OK, 1 failed, 0 timeout, 0 other", ""), undefined);
});

const skip = process.platform === "win32" ? "uses a POSIX shell-less node -e invocation" : false;

test("runToCompletion captures stdout, stderr and the exit code", { skip }, async () => {
  const run = await runToCompletion(
    nodeBackendDeps,
    process.execPath,
    ["-e", 'process.stdout.write("out"); process.stderr.write("err"); process.exit(7)'],
    {},
    10_000,
  );
  assert.deepEqual({ code: run.code, stdout: run.stdout, stderr: run.stderr, timedOut: run.timedOut }, {
    code: 7,
    stdout: "out",
    stderr: "err",
    timedOut: false,
  });
});

test("runToCompletion kills a command that exceeds the timeout", { skip }, async () => {
  const started = Date.now();
  const run = await runToCompletion(nodeBackendDeps, process.execPath, ["-e", "setTimeout(() => {}, 30000)"], {}, 300);
  assert.equal(run.timedOut, true);
  assert.equal(run.signal, "SIGKILL");
  assert.ok(Date.now() - started < 10_000);
});
