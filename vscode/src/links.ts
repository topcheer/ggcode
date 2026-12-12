// Turning the links the WebUI shows (file paths with line numbers, external
// URLs) into something the extension host can act on. Pure: no Node fs, no
// `vscode`, so the rules are unit-tested.
import * as path from "node:path";
import { fileURLToPath } from "node:url";

export type OpenTarget =
  | { kind: "file"; candidates: string[]; line?: number; column?: number }
  | { kind: "url"; url: string }
  | { kind: "ignore" };

const IGNORE: OpenTarget = { kind: "ignore" };

// `/path/file.go:12` / `C:\dir\file.go:12:5` / `file.go#L12`
const LOCATION = /^(.*?)(?:#L(\d+)(?:C(\d+))?|:(\d+)(?::(\d+))?)?$/;
const WINDOWS_ABS = /^[a-zA-Z]:[\\/]/;

function splitLocation(raw: string): { file: string; at?: { line: number; column?: number } } {
  const m = LOCATION.exec(raw);
  if (!m) return { file: raw };
  const line = Number(m[2] ?? m[4]) || undefined;
  if (line === undefined) return { file: m[1] };
  const column = Number(m[3] ?? m[5]) || undefined;
  return column === undefined ? { file: m[1], at: { line } } : { file: m[1], at: { line, column } };
}

function fileTarget(candidate: string, location: { at?: { line: number; column?: number } }): OpenTarget {
  return location.at ? { kind: "file", candidates: [candidate], ...location.at } : { kind: "file", candidates: [candidate] };
}

/**
 * Classifies an href clicked inside the embedded WebUI.
 *  - file:// URLs and absolute paths become file candidates (with optional line/column)
 *  - relative paths are resolved against every workspace folder
 *  - http(s) URLs are opened externally; every other scheme (javascript:,
 *    vscode:, data:, ...) is ignored
 */
export function classifyHref(href: string, workspaceRoots: string[]): OpenTarget {
  const raw = href.trim();
  if (!raw) return IGNORE;

  if (raw.startsWith("file://")) {
    try {
      const url = new URL(raw);
      return fileTarget(fileURLToPath(url), splitLocation(decodeURIComponent(url.hash.replace(/^#/, ""))));
    } catch {
      return IGNORE;
    }
  }

  if (/^https?:\/\//i.test(raw)) {
    try {
      return { kind: "url", url: new URL(raw).toString() };
    } catch {
      return IGNORE;
    }
  }

  const looksLikeScheme = /^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(raw);
  if (looksLikeScheme && !WINDOWS_ABS.test(raw)) return IGNORE;

  const location = splitLocation(raw);
  if (path.isAbsolute(location.file) || WINDOWS_ABS.test(location.file)) {
    return fileTarget(location.file, location);
  }
  if (!workspaceRoots.length) return IGNORE;
  const candidates = workspaceRoots.map((root) => path.resolve(root, location.file));
  return location.at ? { kind: "file", candidates, ...location.at } : { kind: "file", candidates };
}
