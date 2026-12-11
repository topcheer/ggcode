// Bundles the extension and its tests. No runtime dependencies: everything
// under src/ is either Node built-ins or the `vscode` API (external).
//
//   node esbuild.mjs               development build (sourcemaps, no minify)
//   node esbuild.mjs --production  minified, what the VSIX ships
//   node esbuild.mjs --watch      rebuild on change
import * as esbuild from "esbuild";
import * as path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.dirname(fileURLToPath(import.meta.url));
const production = process.argv.includes("--production");
const watch = process.argv.includes("--watch");
const testOnly = process.argv.includes("--test");

const shared = {
  bundle: true,
  platform: "node",
  format: "cjs",
  target: "node20",
  external: ["vscode"],
  sourcemap: !production,
  minify: production,
  logLevel: "info",
};

const contexts = [];

if (!testOnly) {
  contexts.push(
    await esbuild.context({
      ...shared,
      entryPoints: ["src/extension.ts"],
      outfile: path.join(root, "dist", "extension.js"),
    }),
  );
}

contexts.push(
  await esbuild.context({
    ...shared,
    entryPoints: ["test/unit/*.test.ts", "test/integration/*.test.ts"],
    outdir: path.join(root, "dist", "test"),
    outExtension: { ".js": ".js" },
  }),
);

if (watch) {
  await Promise.all(contexts.map((c) => c.watch()));
  console.log("[esbuild] watching...");
} else {
  for (const c of contexts) {
    await c.rebuild();
    await c.dispose();
  }
}
