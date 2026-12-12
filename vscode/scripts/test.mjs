// Builds the test bundles and runs the unit tests with node:test.
//   node scripts/test.mjs            unit tests only
//   node scripts/test.mjs --typecheck   also run tsc
import { spawnSync } from "node:child_process";
import * as fs from "node:fs";
import * as path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");

function run(args, cwd = root) {
  const result = spawnSync(process.execPath, args, { cwd, stdio: "inherit" });
  if (result.status !== 0) process.exit(result.status ?? 1);
}

if (process.argv.includes("--typecheck")) run([path.join(root, "node_modules", "typescript", "bin", "tsc"), "--noEmit", "-p", root]);
run([path.join(root, "esbuild.mjs"), "--test"]);

const unitDir = path.join(root, "dist", "test", "unit");
const files = fs
  .readdirSync(unitDir)
  .filter((name) => name.endsWith(".test.js"))
  .map((name) => path.join(unitDir, name));
run(["--enable-source-maps", "--test", "--test-reporter=spec", ...files]);
