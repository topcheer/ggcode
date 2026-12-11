// The `ggcode serve` handshake: one JSON object the backend hands to this
// extension once its HTTP+WebSocket API is listening. Printed on stdout and
// written to --ready-file. Mirrors serveReady in cmd/ggcode/serve.go.

export const SERVE_READY_TYPE = "ggcode.serve.ready";

/** Exit code asking the supervisor to start the backend again (onboarding just configured a provider). */
export const EXIT_RESTART_REQUESTED = 75;

export interface ServeReady {
  type: string;
  /** loopback host:port of the API */
  addr: string;
  url: string;
  /** bearer token every API and WebSocket request must present */
  token: string;
  pid: number;
  version: string;
  workspace: string;
  config_path: string;
  session_id?: string;
  mode?: string;
  /** false: no usable provider, only the configuration API is served (setup mode) */
  configured: boolean;
  /** true: no config file existed before this start (brand-new machine) */
  first_run: boolean;
}

export class ReadyParseError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ReadyParseError";
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

export function validateServeReady(value: unknown): ServeReady {
  if (!isRecord(value)) throw new ReadyParseError("handshake is not a JSON object");
  if (value.type !== SERVE_READY_TYPE) {
    throw new ReadyParseError(`unexpected handshake type ${JSON.stringify(value.type) ?? "missing"} (want ${SERVE_READY_TYPE})`);
  }
  const text = (key: string): string => {
    const v = value[key];
    if (typeof v !== "string" || !v) throw new ReadyParseError(`handshake field "${key}" is missing`);
    return v;
  };
  const optionalText = (key: string): string | undefined => (typeof value[key] === "string" ? (value[key] as string) : undefined);
  const addr = text("addr");
  return {
    type: SERVE_READY_TYPE,
    addr,
    url: optionalText("url") || `http://${addr}`,
    token: text("token"),
    pid: typeof value.pid === "number" ? value.pid : 0,
    version: optionalText("version") || "",
    workspace: optionalText("workspace") || "",
    config_path: optionalText("config_path") || "",
    session_id: optionalText("session_id"),
    mode: optionalText("mode"),
    configured: value.configured === true,
    first_run: value.first_run === true,
  };
}

export function parseServeReady(raw: string): ServeReady {
  let value: unknown;
  try {
    value = JSON.parse(raw);
  } catch (err) {
    throw new ReadyParseError(`handshake is not JSON: ${(err as Error).message}`);
  }
  return validateServeReady(value);
}

/**
 * Inspect one stdout line of the backend. Non-JSON lines (progress, warnings)
 * are ignored; a JSON line that claims to be the handshake but is malformed is
 * an error rather than something to wait past.
 */
export function parseServeReadyLine(line: string): ServeReady | undefined {
  const trimmed = line.trim();
  if (!trimmed.startsWith("{")) return undefined;
  let value: unknown;
  try {
    value = JSON.parse(trimmed);
  } catch {
    return undefined;
  }
  if (!isRecord(value) || value.type !== SERVE_READY_TYPE) return undefined;
  return validateServeReady(value);
}

/** A copy safe for logs, tests and status views. */
export function redactReady(ready: ServeReady): ServeReady {
  return { ...ready, token: "<redacted>" };
}
