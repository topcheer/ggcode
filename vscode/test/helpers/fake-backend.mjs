#!/usr/bin/env node
// A stand-in for `ggcode serve`, driven by argv and FAKE_MODE:
//   (default)         write the handshake to --ready-file after FAKE_DELAY_MS
//   stdout-only       print the handshake on stdout, never write the file
//   exit-before-ready exit 3 with a message on stderr
//   never-ready       do nothing until killed
//   exit75            become ready, then exit with code 75 (restart request)
import * as fs from "node:fs";
import * as os from "node:os";
import * as path from "node:path";

const args = process.argv.slice(2);
const flag = (name) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
};

if (args[0] !== "serve" || !flag("--ready-file")) {
  process.stderr.write("usage: fake-backend serve --ready-file <path>\n");
  process.exit(2);
}
const readyFile = flag("--ready-file");
const mode = process.env.FAKE_MODE ?? "";
const delay = Number(process.env.FAKE_DELAY_MS ?? 0);
const pid = process.pid;

const handshake = {
  type: "ggcode.serve.ready",
  addr: "127.0.0.1:1",
  url: "http://127.0.0.1:1",
  token: `fake-token-${pid}`,
  pid,
  version: "fake",
  workspace: process.cwd(),
  config_path: path.join(os.tmpdir(), "ggcode.yaml"),
  configured: true,
  first_run: false,
};

process.stderr.write("fake backend starting\n");

if (mode === "exit-before-ready") {
  setTimeout(() => {
    process.stderr.write("fake backend: config is invalid\n");
    process.exit(3);
  }, Math.max(delay, 20));
} else if (mode === "never-ready") {
  setInterval(() => {}, 1000);
} else {
  const publish = () => {
    process.stdout.write("some progress line\n");
    process.stdout.write(JSON.stringify(handshake) + "\n");
    if (mode !== "stdout-only") {
      fs.mkdirSync(path.dirname(readyFile), { recursive: true });
      fs.writeFileSync(readyFile, JSON.stringify(handshake));
    }
    if (mode === "exit75") {
      setTimeout(() => process.exit(75), 150);
    }
  };
  if (delay > 0) setTimeout(publish, delay);
  else publish();
}

// A backend ignores stdin; it keeps running until it is signalled.
process.stdin.resume();
