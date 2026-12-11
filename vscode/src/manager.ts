// Owns the `ggcode serve` process behind the extension: one backend per
// window, started on first use, restarted when the WebUI asks for it (exit
// code 75) or when the user does.
import * as fs from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";
import * as vscode from "vscode";
import { BackendProcess, BackendStartupError, type BackendDeps, nodeBackendDeps } from "./backend";
import { resolveBinary, type BinaryChoice } from "./binary";
import { ApiClient } from "./api";
import type { Log } from "./log";
import { EXIT_RESTART_REQUESTED, redactReady, type ServeReady } from "./ready";

export type BackendState = "idle" | "starting" | "ready" | "error";

export interface BackendSnapshot {
  state: BackendState;
  ready?: ServeReady;
  error?: string;
  binary?: BinaryChoice;
  workspaceDir: string;
}

export const NO_RUNTIME_MESSAGE =
  "The ggcode runtime is missing. Reinstall the extension, or set `ggcode.binaryPath` to a ggcode executable.";

const RESTART_WINDOW_MS = 60_000;
const MAX_AUTO_RESTARTS = 3;

function messageOf(err: unknown): string {
  if (err instanceof BackendStartupError) {
    const tail = err.output.trim().split("\n").slice(-6).join("\n");
    return tail ? `${err.message}\n\n${tail}` : err.message;
  }
  return err instanceof Error ? err.message : String(err);
}

export class BackendManager implements vscode.Disposable {
  private proc?: BackendProcess;
  private cachedReady?: ServeReady;
  private cachedBinary?: BinaryChoice;
  private currentState: BackendState = "idle";
  private currentError?: string;
  private pending?: Promise<ServeReady>;
  private stopping = false;
  private autoRestarts: number[] = [];
  private readonly emitter = new vscode.EventEmitter<BackendSnapshot>();
  /** Fires on every state change; the payload never contains the token outside this process. */
  readonly onDidChange: vscode.Event<BackendSnapshot> = this.emitter.event;

  constructor(
    private readonly context: vscode.ExtensionContext,
    private readonly log: Log,
    private readonly deps: BackendDeps = nodeBackendDeps,
  ) {}

  snapshot(): BackendSnapshot {
    return {
      state: this.currentState,
      ready: this.cachedReady,
      error: this.currentError,
      binary: this.cachedBinary,
      workspaceDir: this.workspaceDir(),
    };
  }

  get ready(): ServeReady | undefined {
    return this.cachedReady;
  }

  /** A client for the running backend's configuration API. */
  api(): ApiClient | undefined {
    const ready = this.cachedReady;
    return ready ? new ApiClient(ready.url, ready.token) : undefined;
  }

  binaryPath(): string | undefined {
    return this.cachedBinary?.path;
  }

  /** The folder the agent works in: the first workspace folder, else the home directory. */
  workspaceDir(): string {
    const folders = vscode.workspace.workspaceFolders;
    if (folders && folders.length > 0) return folders[0].uri.fsPath;
    if (vscode.workspace.workspaceFile) return path.dirname(vscode.workspace.workspaceFile.fsPath);
    return os.homedir();
  }

  private readyFile(): string {
    return path.join(this.context.globalStorageUri.fsPath, "serve", "ready.json");
  }

  /** Starts the backend if needed; concurrent callers share one start. */
  ensureStarted(): Promise<ServeReady> {
    if (this.cachedReady) return Promise.resolve(this.cachedReady);
    if (this.pending) return this.pending;
    this.pending = this.start().finally(() => {
      this.pending = undefined;
    });
    return this.pending;
  }

  async restart(): Promise<ServeReady> {
    await this.stop();
    return this.ensureStarted();
  }

  async stop(): Promise<void> {
    this.stopping = true;
    const proc = this.proc;
    this.proc = undefined;
    if (proc) await proc.stop();
    this.update("idle", undefined, undefined);
  }

  dispose(): void {
    void this.stop();
    this.emitter.dispose();
  }

  private update(state: BackendState, ready: ServeReady | undefined, error: string | undefined): void {
    this.currentState = state;
    this.cachedReady = ready;
    this.currentError = error;
    this.emitter.fire(this.snapshot());
  }

  private async start(): Promise<ServeReady> {
    this.stopping = false;
    this.update("starting", undefined, undefined);
    try {
      await this.resolveRuntime();
      const binary = this.cachedBinary;
      if (!binary) throw new Error(NO_RUNTIME_MESSAGE);

      const stale = this.proc;
      this.proc = undefined;
      if (stale) await stale.stop();

      const timeoutSeconds = vscode.workspace.getConfiguration("ggcode").get<number>("startupTimeoutSeconds") ?? 60;
      const proc = new BackendProcess({
        binaryPath: binary.path,
        cwd: this.workspaceDir(),
        env: { ...process.env },
        readyFile: this.readyFile(),
        startupTimeoutMs: Math.max(10, timeoutSeconds) * 1000,
        deps: this.deps,
        onStdoutLine: (line) => this.log.info("backend:", line),
        onStderrLine: (line) => this.log.stderr(line),
        onExit: (exit) => void this.onExit(proc, exit),
      });
      this.proc = proc;
      this.log.info(`starting backend ${binary.path} (source: ${binary.source}, cwd: ${this.workspaceDir()})`);
      const ready = await proc.start();
      this.log.info("backend ready", redactReady(ready));
      this.update("ready", ready, undefined);
      return ready;
    } catch (err) {
      this.proc = undefined;
      this.log.error("backend failed to start", err);
      this.update("error", undefined, messageOf(err));
      throw err;
    }
  }

  private async resolveRuntime(): Promise<void> {
    if (this.cachedBinary) return;
    const setting = vscode.workspace.getConfiguration("ggcode").get<string>("binaryPath");
    this.cachedBinary = await resolveBinary({ setting, extensionRoot: this.context.extensionPath });
    if (!this.cachedBinary) this.log.error("no ggcode runtime found", { setting, extensionRoot: this.context.extensionPath });
  }

  /** Forget the resolved runtime (after `ggcode.binaryPath` changed). */
  invalidateRuntime(): void {
    this.cachedBinary = undefined;
  }

  /**
   * A backend that exits on its own: 75 means the WebUI asked for a restart
   * (onboarding just configured a provider); anything else is a crash and is
   * surfaced as an error.
   */
  private async onExit(proc: BackendProcess, exit: { code: number | null; signal: NodeJS.Signals | null }): Promise<void> {
    if (this.proc !== proc) return; // superseded by stop()/restart()
    this.proc = undefined;
    if (this.stopping) return;
    this.log.warn(`backend exited (code ${exit.code ?? "none"}, signal ${exit.signal ?? "none"})`);
    this.update("error", undefined, `The ggcode backend exited unexpectedly (code ${exit.code ?? exit.signal}).`);

    if (exit.code !== EXIT_RESTART_REQUESTED) return;
    const now = Date.now();
    this.autoRestarts = this.autoRestarts.filter((t) => now - t < RESTART_WINDOW_MS);
    if (this.autoRestarts.length >= MAX_AUTO_RESTARTS) {
      this.update("error", undefined, "The ggcode backend kept asking for a restart; giving up. Restart it from the command palette.");
      return;
    }
    this.autoRestarts.push(now);
    this.log.info("backend requested a restart; starting it again");
    try {
      await this.ensureStarted();
    } catch (err) {
      this.log.error("restart failed", err);
    }
  }

  /** Removes stale handshake files from previous sessions (they hold a bearer token). */
  static async cleanStaleReadyFiles(storageDir: string): Promise<void> {
    const dir = path.join(storageDir, "serve");
    try {
      const names = await fs.readdir(dir);
      for (const name of names) {
        if (name.startsWith(".ggcode-ready-") || name === "ready.json") {
          await fs.rm(path.join(dir, name), { force: true });
        }
      }
    } catch {
      // No storage dir yet: nothing to clean.
    }
  }
}
