import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as path from "node:path";
import { resolveBinary, type BinaryDeps } from "../../src/binary";

/** An in-memory file system: a set of file paths, a subset of them executable. */
function fakeFs(files: Record<string, boolean>): BinaryDeps & { chmods: string[] } {
  return {
    chmods: [],
    async isFile(p: string) {
      return p in files;
    },
    async isExecutable(p: string) {
      return files[p] === true;
    },
    async makeExecutable(p: string) {
      this.chmods.push(p);
      files[p] = true;
    },
    async findOnPath(exeName: string, pathVar: string | undefined) {
      for (const dir of (pathVar ?? "").split(":")) {
        if (files[`${dir}/${exeName}`] === true) return `${dir}/${exeName}`;
      }
      return undefined;
    },
  };
}

const ROOT = "/ext";

test("uses the bundled runtime when nothing else is configured", async () => {
  const deps = fakeFs({ "/ext/bin/ggcode": true });
  assert.deepEqual(await resolveBinary({ extensionRoot: ROOT, deps }), { path: "/ext/bin/ggcode", source: "bundled" });
});

test("the setting wins over the bundled runtime and over the PATH", async () => {
  const deps = fakeFs({ "/ext/bin/ggcode": true, "/opt/ggcode": true, "/usr/local/bin/ggcode": true });
  const choice = await resolveBinary({ setting: "/opt/ggcode", extensionRoot: ROOT, deps, pathVar: "/usr/local/bin" });
  assert.deepEqual(choice, { path: "/opt/ggcode", source: "setting" });
});

test("a setting that is not an executable is an error, never a silent fallback", async () => {
  const deps = fakeFs({ "/ext/bin/ggcode": true });
  await assert.rejects(
    resolveBinary({ setting: "/missing/ggcode", extensionRoot: ROOT, deps }),
    /ggcode\.binaryPath is set to "\/missing\/ggcode"/,
  );
});

test("a bundled binary that lost its executable bit (VSIX extraction) is repaired and used", async () => {
  const deps = fakeFs({ "/ext/bin/ggcode": false, "/usr/local/bin/ggcode": true });
  const choice = await resolveBinary({ extensionRoot: ROOT, deps, pathVar: "/usr/local/bin" });
  assert.deepEqual(choice, { path: "/ext/bin/ggcode", source: "bundled" });
  assert.deepEqual(deps.chmods, ["/ext/bin/ggcode"]);
});

test("without a bundled runtime, a ggcode on the PATH is used", async () => {
  const deps = fakeFs({ "/usr/local/bin/ggcode": true });
  const choice = await resolveBinary({ extensionRoot: ROOT, deps, pathVar: "/usr/bin:/usr/local/bin" });
  assert.deepEqual(choice, { path: "/usr/local/bin/ggcode", source: "path" });
});

test("nothing found is reported as undefined, not an exception", async () => {
  const deps = fakeFs({});
  assert.equal(await resolveBinary({ extensionRoot: ROOT, deps, pathVar: "/usr/bin" }), undefined);
});

test("Windows: the bundled runtime is bin/ggcode.exe", async () => {
  // path.join uses the host's separator; the product runs the same code on Windows, where it is "\\".
  const bundled = path.join("C:\\ext", "bin", "ggcode.exe");
  const deps = fakeFs({ [bundled]: true });
  const choice = await resolveBinary({ extensionRoot: "C:\\ext", deps, isWindows: true });
  assert.deepEqual(choice, { path: bundled, source: "bundled" });
  // With isWindows=false the same tree holds no POSIX binary to find.
  assert.equal(await resolveBinary({ extensionRoot: "C:\\ext", deps, isWindows: false, pathVar: "" }), undefined);
});
