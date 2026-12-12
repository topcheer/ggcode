// `ggcode llm-probe` is the CLI's credential/model check. After onboarding the
// wizard runs it once so a mistyped key is caught while the user is still in
// the flow, instead of as a failed first chat turn.
import { type SpawnOptions } from "node:child_process";
import { type ChildLike } from "./backend";

export interface RunDeps {
  spawn(file: string, args: string[], options: SpawnOptions): ChildLike;
  sleep(ms: number): Promise<void>;
  now(): number;
}

export interface RunResult {
  code: number | null;
  signal: NodeJS.Signals | null;
  stdout: string;
  stderr: string;
  timedOut: boolean;
}

/** Runs a command to completion with a hard timeout. Never throws for non-zero exit codes. */
export async function runToCompletion(
  deps: RunDeps,
  file: string,
  args: string[],
  options: SpawnOptions,
  timeoutMs: number,
): Promise<RunResult> {
  return new Promise<RunResult>((resolve) => {
    const child = deps.spawn(file, args, { ...options, stdio: ["ignore", "pipe", "pipe"] });
    let stdout = "";
    let stderr = "";
    let done = false;
    child.on("stdout", (chunk: string) => (stdout += chunk));
    child.on("stderr", (chunk: string) => (stderr += chunk));
    child.on("exit", (code, signal) => {
      if (done) return;
      done = true;
      resolve({ code, signal, stdout, stderr, timedOut: false });
    });
    void deps.sleep(timeoutMs).then(() => {
      if (done) return;
      done = true;
      child.kill("SIGKILL");
      resolve({ code: null, signal: "SIGKILL", stdout, stderr, timedOut: true });
    });
  });
}

export interface ProbeSummary {
  tested: number;
  ok: number;
  failed: number;
  timeout: number;
  other: number;
}

const SUMMARY =
  /Summary:\s*(\d+)\s+endpoints?\s+tested,\s*(\d+)\s+OK,\s*(\d+)\s+failed,\s*(\d+)\s+timeout,\s*(\d+)\s+other/i;

/**
 * Parses the summary line `ggcode llm-probe` prints:
 *   Summary: 1 endpoints tested, 1 OK, 0 failed, 0 timeout, 0 other
 * The exit code is 0 for every outcome, so the text is the only reliable signal.
 */
export function parseProbeSummary(stdout: string): ProbeSummary | undefined {
  const m = SUMMARY.exec(stdout);
  if (!m) return undefined;
  const [tested, ok, failed, timeout, other] = m.slice(1).map(Number);
  return { tested, ok, failed, timeout, other };
}

/** The most specific line of a failed probe, for the warning notification. */
export function probeFailureDetail(stdout: string, stderr: string): string | undefined {
  const lines = stdout.split(/\r?\n/).map((l) => l.trim()).filter(Boolean);
  // Rows read `fake/default  openai  m  AUTH_FAIL  ...`; the reason follows as `cause: ...`.
  const cause =
    lines.find((l) => /^cause\s*[:=]/i.test(l)) ??
    lines.find((l) => /\b(unauthorized|forbidden|invalid|timed? out|connection refused|no such host)\b/i.test(l)) ??
    lines.find((l) => /FAIL/.test(l) && !/^VENDOR\/ENDPOINT/.test(l));
  if (cause) return cause;
  return /(error|failed|unauthorized|invalid|timeout)[^\n]*/i.exec(stderr)?.[0]?.trim();
}
