import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as path from "node:path";
import { classifyHref } from "../../src/links";

const ROOTS = ["/work/repo"];

test("absolute paths with optional line and column", () => {
  assert.deepEqual(classifyHref("/work/repo/main.go", ROOTS), { kind: "file", candidates: ["/work/repo/main.go"] });
  assert.deepEqual(classifyHref("/work/repo/main.go:12", ROOTS), { kind: "file", candidates: ["/work/repo/main.go"], line: 12 });
  assert.deepEqual(classifyHref("/work/repo/main.go:12:5", ROOTS), {
    kind: "file",
    candidates: ["/work/repo/main.go"],
    line: 12,
    column: 5,
  });
  assert.deepEqual(classifyHref("/work/repo/main.go#L7", ROOTS), { kind: "file", candidates: ["/work/repo/main.go"], line: 7 });
});

test("relative paths are resolved against every workspace root", () => {
  const target = classifyHref("src/app.ts:3", ["/a", "/b"]);
  assert.deepEqual(target, {
    kind: "file",
    candidates: [path.resolve("/a", "src/app.ts"), path.resolve("/b", "src/app.ts")],
    line: 3,
  });
  assert.equal(classifyHref("src/app.ts", []).kind, "ignore");
});

test("file URLs", () => {
  assert.deepEqual(classifyHref("file:///work/repo/a%20b.txt", []), { kind: "file", candidates: ["/work/repo/a b.txt"] });
  assert.equal(classifyHref("file://remote-server/share/a.txt", []).kind, "ignore");
});

test("web links are opened externally; other schemes are ignored", () => {
  assert.deepEqual(classifyHref("https://example.com/docs?a=1", ROOTS), { kind: "url", url: "https://example.com/docs?a=1" });
  assert.equal(classifyHref("javascript:alert(1)", ROOTS).kind, "ignore");
  assert.equal(classifyHref("data:text/html,hi", ROOTS).kind, "ignore");
  assert.equal(classifyHref("vscode://file/x", ROOTS).kind, "ignore");
  assert.equal(classifyHref("", ROOTS).kind, "ignore");
});
