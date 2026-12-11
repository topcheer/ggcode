// ggcode for VS Code. This extension is a host, not a second implementation:
// it runs the bundled `ggcode serve` runtime and embeds its WebUI, so chat,
// tools, sessions and settings are the same code the daemon serves in a
// browser, and configuration is the same ggcode config the CLI uses.
import * as vscode from "vscode";
import { nodeBackendDeps } from "./backend";
import { ChatViewProvider, openSettings } from "./frame";
import { Log } from "./log";
import { BackendManager, type BackendSnapshot } from "./manager";
import { OnboardCancelled, runOnboarding, type OnboardResult, type OnboardUI } from "./onboarding";
import { parseProbeSummary, probeFailureDetail, runToCompletion } from "./probe";
import type { ServeReady } from "./ready";
import { VscodeOnboardUI } from "./ui";

/** Redacted view of the backend for other extensions and the integration tests (never the token). */
export interface BackendInfo {
  state: BackendSnapshot["state"];
  error?: string;
  configured?: boolean;
  firstRun?: boolean;
  addr?: string;
  workspaceDir: string;
  binaryPath?: string;
  binarySource?: string;
}

export interface GgcodeExtensionApi {
  backend(): BackendInfo;
  /** Runs the first-run wizard with the given UI. The stock UI is QuickPick/InputBox; tests supply a scripted one. */
  runOnboarding(ui: OnboardUI): Promise<OnboardResult>;
  /** True once the embedded WebUI answered the host inside this window's chat view. */
  chatBridgeReady(): boolean;
}

const runDeps = nodeBackendDeps;

/** The window's backend manager, so deactivate() can stop the process it started. */
let currentManager: BackendManager | undefined;

function describe(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** Runs the first-run wizard exactly once at a time and decides when to offer it. */
class OnboardingController {
  private running?: Promise<void>;
  private prompted = false;

  constructor(
    private readonly manager: BackendManager,
    private readonly ui: OnboardUI,
    private readonly log: Log,
  ) {}

  /** Called whenever the backend comes up without a usable provider. */
  backendNeedsSetup(ready: ServeReady): void {
    if (this.prompted || this.running) return;
    this.prompted = true;
    if (ready.first_run) {
      // Brand-new machine: opening the wizard is what the user expects.
      void this.run();
      return;
    }
    // A config exists but is not usable. Do not nag: offer, once.
    void vscode.window
      .showWarningMessage("ggcode has no usable model provider configured.", "Configure Provider", "Skip")
      .then((choice) => {
        if (choice === "Configure Provider") void this.run();
      });
  }

  run(): Promise<void> {
    if (!this.running) {
      this.running = this.runInner().finally(() => {
        this.running = undefined;
      });
    }
    return this.running;
  }

  private async runInner(): Promise<void> {
    const api = this.manager.api();
    if (!api) {
      void vscode.window.showWarningMessage("ggcode is not running yet. Open the ggcode view and try again.");
      return;
    }
    try {
      const result = await runOnboarding(api, this.ui);
      this.log.info("onboarding saved", result);
      const verified = await this.verify(result);
      // A setup-mode backend has no agent; start it again with the new config.
      await this.manager.restart();
      const label = `${result.displayName} / ${result.model}`;
      if (verified) {
        void vscode.window.showInformationMessage(`ggcode is ready: ${label}`);
      } else {
        void vscode.window
          .showWarningMessage(`ggcode saved ${label}, but could not reach the model. Check the API key and model, or reconfigure.`, "Reconfigure", "Show Output")
          .then((choice) => {
            if (choice === "Reconfigure") void this.run();
            if (choice === "Show Output") this.log.show();
          });
      }
    } catch (err) {
      if (err instanceof OnboardCancelled) {
        this.log.info(`onboarding dismissed (${err.step})`);
        return;
      }
      this.log.error("onboarding failed", err);
      void vscode.window.showErrorMessage(`ggcode: ${describe(err)}`, "Show Output").then((choice) => {
        if (choice === "Show Output") this.log.show();
      });
    }
  }

  /** `ggcode llm-probe` against the saved config: a real request with the new credentials. */
  private async verify(result: OnboardResult): Promise<boolean> {
    return this.ui.withProgress("ggcode: verifying the model connection...", async () => {
      const binary = this.manager.binaryPath();
      if (!binary) return false;
      const run = await runToCompletion(
        runDeps,
        binary,
        ["llm-probe", "--vendor", result.vendor, "--endpoint", result.endpoint, "--timeout", "20"],
        { cwd: this.manager.workspaceDir(), env: { ...process.env } },
        90_000,
      );
      const summary = parseProbeSummary(run.stdout);
      if (!summary) {
        this.log.warn("could not read llm-probe output", { stdout: run.stdout, stderr: run.stderr, code: run.code });
        return false;
      }
      if (summary.ok === summary.tested && summary.ok > 0) return true;
      this.log.warn("llm-probe failed", summary, probeFailureDetail(run.stdout, run.stderr));
      return false;
    });
  }
}

function updateStatusBar(item: vscode.StatusBarItem, snap: BackendSnapshot): void {
  switch (snap.state) {
    case "starting":
      item.text = "$(sync~spin) ggcode";
      item.tooltip = "ggcode is starting...";
      break;
    case "error":
      item.text = "$(error) ggcode";
      item.tooltip = "ggcode failed to start. Click for the output, or restart from the command palette.";
      break;
    case "ready":
      if (snap.ready?.configured === false) {
        item.text = "$(warning) ggcode: set up a provider";
        item.tooltip = "ggcode has no usable model provider. Click to configure one.";
      } else {
        item.text = "$(comment-discussion) ggcode";
        item.tooltip = "Open ggcode chat";
      }
      break;
    default:
      item.text = "$(comment-discussion) ggcode";
      item.tooltip = "Open ggcode chat";
  }
  item.show();
}

export function activate(context: vscode.ExtensionContext): GgcodeExtensionApi {
  const log = new Log();
  const manager = new BackendManager(context, log);
  const chat = new ChatViewProvider(manager, log);
  const onboarding = new OnboardingController(manager, new VscodeOnboardUI(), log);

  const status = vscode.window.createStatusBarItem(vscode.StatusBarAlignment.Left, 100);
  status.command = "ggcode.openChat";
  updateStatusBar(status, manager.snapshot());
  currentManager = manager;

  /** The agent runs tools in this folder: only in a workspace the user trusts. */
  const requireTrusted = async (): Promise<boolean> => {
    if (vscode.workspace.isTrusted) return true;
    const choice = await vscode.window.showWarningMessage(
      "ggcode runs a coding agent with tool access to this folder. Trust the workspace to start it.",
      "Manage Workspace Trust",
    );
    if (choice) void vscode.commands.executeCommand("workbench.trust.manage");
    return false;
  };

  const command =
    (fn: () => Promise<unknown>, needsTrust = true) =>
    async (): Promise<void> => {
      if (needsTrust && !(await requireTrusted())) return;
      try {
        await fn();
      } catch (err) {
        log.error("command failed", err);
        void vscode.window.showErrorMessage(`ggcode: ${describe(err)}`, "Show Output").then((choice) => {
          if (choice === "Show Output") log.show();
        });
      }
    };

  context.subscriptions.push(
    log,
    manager,
    chat,
    status,
    vscode.window.registerWebviewViewProvider(ChatViewProvider.viewType, chat, {
      webviewOptions: { retainContextWhenHidden: true },
    }),
    manager.onDidChange((snap) => {
      updateStatusBar(status, snap);
      if (snap.state === "ready" && snap.ready && !snap.ready.configured) onboarding.backendNeedsSetup(snap.ready);
    }),
    vscode.workspace.onDidChangeConfiguration((e) => {
      if (e.affectsConfiguration("ggcode.binaryPath")) manager.invalidateRuntime();
    }),
    vscode.commands.registerCommand("ggcode.openChat", command(async () => {
      await vscode.commands.executeCommand(`${ChatViewProvider.viewType}.focus`);
      await manager.ensureStarted();
    })),
    vscode.commands.registerCommand("ggcode.openSettings", command(async () => {
      await manager.ensureStarted();
      openSettings(manager, log);
    })),
    vscode.commands.registerCommand("ggcode.configureProvider", command(async () => {
      await manager.ensureStarted();
      await onboarding.run();
    })),
    vscode.commands.registerCommand(
      "ggcode.restartBackend",
      command(async () => {
        await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification, title: "Restarting ggcode..." }, () =>
          manager.restart(),
        );
      }),
    ),
    vscode.commands.registerCommand("ggcode.showOutput", command(async () => log.show(), false)),
  );

  return {
    backend(): BackendInfo {
      const snap = manager.snapshot();
      return {
        state: snap.state,
        error: snap.error,
        configured: snap.ready?.configured,
        firstRun: snap.ready?.first_run,
        addr: snap.ready?.addr,
        workspaceDir: snap.workspaceDir,
        binaryPath: snap.binary?.path,
        binarySource: snap.binary?.source,
      };
    },
    runOnboarding: async (ui: OnboardUI) => {
      if (!manager.api()) await manager.ensureStarted();
      const client = manager.api();
      if (!client) throw new Error("The ggcode backend is not running.");
      return runOnboarding(client, ui);
    },
    chatBridgeReady: () => chat.bridgeReady,
  };
}

export async function deactivate(): Promise<void> {
  // VS Code awaits this (bounded) on window close and reload: it is what keeps
  // a backend from outliving the window that started it.
  await currentManager?.stop();
  currentManager = undefined;
}
