// Locating the ggcode runtime. The extension ships one; a setting or the PATH
// can substitute another.
import * as fs from "node:fs/promises";
import * as os from "node:os";
import * as path from "node:path";

export type BinarySource = "setting" | "bundled" | "path";

export interface BinaryChoice {
  path: string;
  source: BinarySource;
}

export interface BinaryDeps {
  isFile(p: string): Promise<boolean>;
  isExecutable(p: string): Promise<boolean>;
  makeExecutable(p: string): Promise<void>;
  findOnPath(exeName: string, pathVar: string | undefined): Promise<string | undefined>;
}

async function isFile(p: string): Promise<boolean> {
  try {
    return (await fs.stat(p)).isFile();
  } catch {
    return false;
  }
}

async function isExecutable(p: string): Promise<boolean> {
  if (process.platform === "win32") return isFile(p);
  try {
    const st = await fs.stat(p);
    return st.isFile() && (st.mode & 0o111) !== 0;
  } catch {
    return false;
  }
}

async function makeExecutable(p: string): Promise<void> {
  await fs.chmod(p, 0o755);
}

async function findOnPath(exeName: string, pathVar: string | undefined): Promise<string | undefined> {
  for (const dir of (pathVar ?? "").split(path.delimiter)) {
    const cleaned = dir.replace(/^"|"$/g, "");
    if (!cleaned) continue;
    const candidate = path.resolve(cleaned, exeName);
    if (await isExecutable(candidate)) return candidate;
  }
  return undefined;
}

export const nodeBinaryDeps: BinaryDeps = { isFile, isExecutable, makeExecutable, findOnPath };

export async function resolveBinary(opts: {
  setting?: string;
  extensionRoot: string;
  isWindows?: boolean;
  pathVar?: string;
  deps?: BinaryDeps;
}): Promise<BinaryChoice | undefined> {
  const isWindows = opts.isWindows ?? process.platform === "win32";
  const deps = opts.deps ?? nodeBinaryDeps;

  // 1. The user's explicit choice, or nothing.
  const setting = opts.setting?.trim();
  if (setting) {
    const expanded = /^~(?=$|\/|\\)/.test(setting) ? path.join(os.homedir(), setting.slice(1)) : setting;
    if (await deps.isExecutable(expanded)) return { path: expanded, source: "setting" };
    throw new Error(
      `ggcode.binaryPath is set to "${setting}", which is not an executable file. Fix or clear the setting to use the bundled runtime.`,
    );
  }

  // 2. The runtime packaged with this extension. VSIX extraction does not
  //    preserve permission bits on every platform, so repair them once.
  const exeName = isWindows ? "ggcode.exe" : "ggcode";
  const bundled = path.join(opts.extensionRoot, "bin", exeName);
  if (await deps.isFile(bundled)) {
    if (!(await deps.isExecutable(bundled))) await deps.makeExecutable(bundled);
    return { path: bundled, source: "bundled" };
  }

  // 3. A ggcode already installed by the user.
  const onPath = await deps.findOnPath(exeName, opts.pathVar);
  if (onPath) return { path: onPath, source: "path" };
  return undefined;
}
