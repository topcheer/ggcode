// Spawning `ggcode serve` and waiting for its handshake. Pure Node: the
// process handle and the file system are injectable so the lifecycle is
// unit-tested without VS Code.
import { type SpawnOptions } from "node:child_process";
import * as fs from "node:fs";
import * as nodeSpawn from "node:child_process";
import * as path from "node:path";
import { parseServeReady, parseServeReadyLine, type ServeReady } from "./ready";

/** The subset of child_process.ChildProcess this module needs. */
export interface ChildLike {
  pid: number | undefined;
  on(event: "exit", listener: (code: number | null, signal: NodeJS.Signals | null) => void): unknown;
  on(event: "stdout", listener: (chunk: string) => void): unknown;
  on(event: "stderr", listener: (chunk: string) => void): unknown;
  kill(signal?: NodeJS.Signals | number): void;
}

export interface BackendDeps {
  spawn(file: string, args: string[], options: SpawnOptions): ChildLike;
  readFile(p: string): Promise<string>;
  remove(p: string): Promise<void>;
  mkdirp(p: string): Promise<void>;
  sleep(ms: number): Promise<void>;
  now(): number;
}

/** A real child_process.ChildProcess seen through ChildLike. */
class RealChild implements ChildLike {
  constructor(private readonly child: nodeSpawn.ChildProcess) {}

  get pid(): number | undefined {
    return this.child.pid;
  }

  on(event: "exit" | "stdout" | "stderr", listener: (...args: never[]) => void): unknown {
    if (event === "exit") {
      return this.child.on("exit", (code, signal) => listener(code as never, signal as never));
    }
    const stream = event === "stdout" ? this.child.stdout : this.child.stderr;
    if (!stream) throw new Error(`child ${event} pipe is missing`);
    stream.setEncoding("utf8");
    return stream.on("data", (chunk: string) => listener(chunk as never));
  }

  kill(signal?: NodeJS.Signals | number): void {
    this.child.kill(signal);
  }
}

export const nodeBackendDeps: BackendDeps = {
  spawn: (file, args, options) => new RealChild(nodeSpawn.spawn(file, args, options)),
  readFile: (p) => fs.promises.readFile(p, "utf8"),
  remove: async (p) => {
    await fs.promises.rm(p, { force: true });
  },
  mkdirp: async (p) => {
    await fs.promises.mkdir(p, { recursive: true });
  },
  sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
  now: () => Date.now(),
};

export interface BackendOptions {
  binaryPath: string;
  cwd: string;
  env: NodeJS.ProcessEnv;
  /** Path the backend writes its handshake to (private to the extension's storage). */
  readyFile: string;
  startupTimeoutMs: number;
  deps?: BackendDeps;
  onStdoutLine?(line: string): void;
  onStderrLine?(line: string): void;
  /** Reported once when the process ends, including after a stop(). */
  onExit?(exit: { code: number | null; signal: NodeJS.Signals | null }): void;
}

export class BackendStartupError extends Error {
  constructor(
    message: string,
    /** Last stderr lines, for the output channel and the error notification. */
    readonly output: string,
  ) {
    super(message);
    this.name = "BackendStartupError";
  }
}

const STDERR_TAIL = 40;

/** One `ggcode serve` process. `start()` resolves with the handshake; `stop()` ends it. */
export class BackendProcess {
  private child?: ChildLike;
  private exitSeen?: { code: number | null; signal: NodeJS.Signals | null };
  private readonly stderrTail: string[] = [];
  private readonly deps: BackendDeps;

  constructor(private readonly opts: BackendOptions) {
    this.deps = opts.deps ?? nodeBackendDeps;
  }

  get pid(): number | undefined {
    return this.child?.pid;
  }

  /** Exit status once the process has ended, undefined while it is running or was never started. */
  get exit(): { code: number | null; signal: NodeJS.Signals | null } | undefined {
    return this.exitSeen;
  }

  stderr(): string {
    return this.stderrTail.join("\n");
  }

  async start(): Promise<ServeReady> {
    if (this.child) throw new Error("backend process already started");
    const { deps } = this;
    await deps.mkdirp(path.dirname(this.opts.readyFile));
    await deps.remove(this.opts.readyFile);

    this.child = deps.spawn(
      this.opts.binaryPath,
      ["serve", "--ready-file", this.opts.readyFile],
      {
        cwd: this.opts.cwd,
        env: this.opts.env,
        stdio: ["pipe", "pipe", "pipe"],
        windowsHide: true,
      },
    );

    let fromStdout: ServeReady | undefined;
    this.wire((chunk) => {
      for (const line of chunk.split(/\r?\n/)) {
        if (!line.trim()) continue;
        const ready = parseServeReadyLine(line);
        if (ready) fromStdout = ready;
        this.opts.onStdoutLine?.(line);
      }
    });

    const deadline = deps.now() + this.opts.startupTimeoutMs;
    for (;;) {
      if (fromStdout) return fromStdout;
      const fromFile = await this.readReadyFile();
      if (fromFile) return fromFile;
      if (this.exitSeen) {
        throw new BackendStartupError(
          `ggcode exited with code ${this.exitSeen.code ?? "signal " + this.exitSeen.signal} before it was ready`,
          this.stderr(),
        );
      }
      if (deps.now() > deadline) {
        await this.kill();
        throw new BackendStartupError(
          `ggcode did not become ready within ${this.opts.startupTimeoutMs} ms`,
          this.stderr(),
        );
      }
      await deps.sleep(100);
    }
  }

  /** Terminate and wait for the exit event (bounded), escalating to SIGKILL. */
  async stop(): Promise<void> {
    if (!this.child) return;
    await this.kill();
    const deadline = this.deps.now() + 5000;
    while (!this.exitSeen && this.deps.now() < deadline) {
      await this.deps.sleep(50);
    }
  }

  private async kill(): Promise<void> {
    if (!this.child || this.exitSeen) return;
    try {
      // stdin is a pipe the backend never reads; closing it is not what stops
      // it, SIGTERM is (ggcode cleans up its session and runfile on SIGTERM).
      this.child.kill("SIGTERM");
    } catch {
      // Already gone.
    }
    const grace = this.deps.now() + 3000;
    while (!this.exitSeen && this.deps.now() < grace) {
      await this.deps.sleep(50);
    }
    if (!this.exitSeen) {
      try {
        this.child.kill("SIGKILL");
      } catch {
        // Already gone.
      }
    }
  }

  private async readReadyFile(): Promise<ServeReady | undefined> {
    try {
      const raw = await this.deps.readFile(this.opts.readyFile);
      return raw.trim() ? parseServeReady(raw) : undefined;
    } catch (err) {
      if (err instanceof Error && err.name === "ReadyParseError") throw err;
      return undefined; // not written yet
    }
  }

  private wire(onStdout: (chunk: string) => void): void {
    const child = this.child;
    if (!child) return;
    child.on("stdout", onStdout);
    child.on("stderr", (chunk: string) => {
      for (const line of chunk.split(/\r?\n/)) {
        if (!line.trim()) continue;
        this.stderrTail.push(line);
        if (this.stderrTail.length > STDERR_TAIL) this.stderrTail.shift();
        this.opts.onStderrLine?.(line);
      }
    });
    child.on("exit", (code, signal) => {
      if (!this.exitSeen) this.exitSeen = { code, signal };
      this.opts.onExit?.(this.exitSeen);
    });
  }
}
