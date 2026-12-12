import { test } from "node:test";
import * as assert from "node:assert/strict";
import * as http from "node:http";
import type { AddressInfo } from "node:net";
import { ApiClient, ApiError } from "../../src/api";

const TOKEN = "t0k";

// A few endpoints of the backend's API, enough to check auth, JSON bodies and error mapping.
async function startServer(): Promise<{ baseUrl: string; seen: Array<{ method: string; url: string; auth: string | undefined; body: unknown }>; close(): Promise<void> }> {
  const seen: Array<{ method: string; url: string; auth: string | undefined; body: unknown }> = [];
  const server = http.createServer((req, res) => {
    let raw = "";
    req.on("data", (chunk: string) => (raw += chunk));
    req.on("end", () => {
      const auth = req.headers.authorization;
      let body: unknown;
      try {
        body = raw ? JSON.parse(raw) : undefined;
      } catch {
        body = raw;
      }
      seen.push({ method: req.method ?? "", url: req.url ?? "", auth, body });
      if (auth !== `Bearer ${TOKEN}`) {
        res.writeHead(401, { "content-type": "application/json" });
        res.end(JSON.stringify({ error: "Unauthorized" }));
        return;
      }
      if (req.url === "/api/config/active" && req.method === "PUT") {
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify(body));
        return;
      }
      if (req.url === "/api/vendors/fake/endpoints/default/apikey" && req.method === "PUT") {
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify({ status: "ok" }));
        return;
      }
      res.writeHead(400, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: "bad input" }));
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  return {
    baseUrl: `http://127.0.0.1:${(server.address() as AddressInfo).port}`,
    seen,
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}

test("every request carries the bearer token; bodies are JSON", async () => {
  const server = await startServer();
  try {
    const api = new ApiClient(server.baseUrl, TOKEN);
    const active = await api.setActive("fake", "default", "fake-model");
    assert.deepEqual(active, { vendor: "fake", endpoint: "default", model: "fake-model" });
    assert.equal(server.seen[0].auth, `Bearer ${TOKEN}`);
    assert.equal(server.seen[0].method, "PUT");
    assert.deepEqual(server.seen[0].body, { vendor: "fake", endpoint: "default", model: "fake-model" });

    await api.setEndpointAPIKey("fake", "default", "sk-1");
    assert.equal(server.seen[1].url, "/api/vendors/fake/endpoints/default/apikey");
    assert.deepEqual(server.seen[1].body, { api_key: "sk-1" });
  } finally {
    await server.close();
  }
});

test("backend errors keep their message, status and path", async () => {
  const server = await startServer();
  try {
    const api = new ApiClient(server.baseUrl, TOKEN);
    await assert.rejects(api.getVendors(), (err: unknown) => err instanceof ApiError && err.status === 400 && err.message === "bad input" && err.path === "/api/vendors");
  } finally {
    await server.close();
  }
});

test("the token is not optional", async () => {
  const server = await startServer();
  try {
    const api = new ApiClient(server.baseUrl, "wrong");
    await assert.rejects(api.status(), (err: unknown) => err instanceof ApiError && err.status === 401 && err.message === "Unauthorized");
  } finally {
    await server.close();
  }
});

test("an unreachable backend is a clear error, not a crash", async () => {
  const server = await startServer();
  const baseUrl = server.baseUrl;
  await server.close();
  const api = new ApiClient(baseUrl, TOKEN);
  await assert.rejects(api.status(), (err: unknown) => err instanceof ApiError && err.status === 0 && /cannot reach the ggcode backend/.test(err.message));
});
