// Entry point VS Code calls with --extensionTestsPath. The tests themselves
// are bundled into dist/test/integration (see esbuild.mjs); loading them from
// here keeps this directory a plain, dependency-free extension whose only job
// is to make sure the real ggcode extension is installed and activated.
"use strict";

const path = require("node:path");

function run() {
  const suite = require(path.join(__dirname, "..", "dist", "test", "integration", "extension.test.js"));
  return suite.run();
}

module.exports = { run };
