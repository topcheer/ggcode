import * as vscode from "vscode";

const SECRET_KEYS = new Set(["token", "api_key", "apiKey", "authorization", "secret", "password"]);

// Never let a bearer token or API key reach the output channel.
function redact(value: unknown, depth = 0): unknown {
  if (value === null || value === undefined) return value;
  if (depth > 4) return "...";
  if (typeof value === "string") {
    return value.length > 2000 ? value.slice(0, 2000) + "...(truncated)" : value;
  }
  if (Array.isArray(value)) return value.map((v) => redact(v, depth + 1));
  if (typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      out[k] = SECRET_KEYS.has(k) && typeof v === "string" && v ? "<redacted>" : redact(v, depth + 1);
    }
    return out;
  }
  return value;
}

function fmt(value: unknown): string {
  if (typeof value === "string") return value;
  if (value instanceof Error) return value.stack || value.message;
  try {
    return JSON.stringify(redact(value));
  } catch {
    return String(value);
  }
}

/** The "ggcode" output channel: backend startup, handshake (token redacted), link handling. */
export class Log implements vscode.Disposable {
  private readonly channel = vscode.window.createOutputChannel("ggcode");

  info(message: string, ...args: unknown[]): void {
    this.write("INFO", message, args);
  }

  warn(message: string, ...args: unknown[]): void {
    this.write("WARN", message, args);
  }

  error(message: string, ...args: unknown[]): void {
    this.write("ERROR", message, args);
  }

  /** Backend stderr lines are copied verbatim, minus known secret assignments. */
  stderr(line: string): void {
    this.channel.appendLine(`${stamp()} [backend] ${line.replace(/((?:token|api[_-]?key|secret|password)\s*[=:]\s*)\S+/gi, "$1<redacted>")}`);
  }

  show(): void {
    this.channel.show(true);
  }

  dispose(): void {
    this.channel.dispose();
  }

  private write(level: string, message: string, args: unknown[]): void {
    const rest = args.length ? " " + args.map(fmt).join(" ") : "";
    this.channel.appendLine(`${stamp()} [${level}] ${message}${rest}`);
  }
}

function stamp(): string {
  return new Date().toISOString().slice(11, 23);
}