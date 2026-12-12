// Minimal OpenAI-compatible fake model server for tests.
//
// It speaks just enough of the Chat Completions API for ggcode's OpenAI
// provider to complete a turn (stream and non-stream) and for `ggcode
// llm-probe` to report OK, so onboarding and chat can be verified end to end
// without a real key or network access.
//
//   FAKE_LLM_PORT    port to listen on (0 = pick a free one; default 0)
//   FAKE_LLM_KEY     the only API key accepted (default "test-key")
//   FAKE_LLM_MODEL   model id served (default "fake-model")
//   FAKE_LLM_REPLY   text returned as the assistant message
//
// On startup it prints one JSON line {"port":<n>} on stdout.
import http from "node:http";

const key = process.env.FAKE_LLM_KEY || "test-key";
const model = process.env.FAKE_LLM_MODEL || "fake-model";
const reply = process.env.FAKE_LLM_REPLY || "Hello from the fake model. Everything is wired end to end.";

function chatCompletion(body) {
  return {
    id: "chatcmpl-fake",
    object: "chat.completion",
    created: Math.floor(Date.now() / 1000),
    model: body.model || model,
    choices: [{ index: 0, message: { role: "assistant", content: reply }, finish_reason: "stop" }],
    usage: { prompt_tokens: 12, completion_tokens: 8, total_tokens: 20 },
  };
}

function chunk(body, delta, finish) {
  return {
    id: "chatcmpl-fake",
    object: "chat.completion.chunk",
    created: Math.floor(Date.now() / 1000),
    model: body.model || model,
    choices: [{ index: 0, delta, finish_reason: finish }],
  };
}

const server = http.createServer((req, res) => {
  const url = new URL(req.url || "/", "http://localhost");
  const auth = req.headers.authorization || "";

  if (req.method === "POST" && url.pathname.endsWith("/chat/completions")) {
    if (auth !== `Bearer ${key}`) {
      res.writeHead(401, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: { message: "Invalid API key", type: "invalid_request_error", code: "invalid_api_key" } }));
      return;
    }
    let raw = "";
    req.on("data", (c) => (raw += c));
    req.on("end", () => {
      let body = {};
      try {
        body = JSON.parse(raw || "{}");
      } catch {
        body = {};
      }
      if (!body.stream) {
        res.writeHead(200, { "content-type": "application/json" });
        res.end(JSON.stringify(chatCompletion(body)));
        return;
      }
      res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache", connection: "keep-alive" });
      const send = (obj) => res.write(`data: ${JSON.stringify(obj)}\n\n`);
      send(chunk(body, { role: "assistant", content: "" }, null));
      for (const piece of reply.match(/.{1,16}/g) || []) {
        send(chunk(body, { content: piece }, null));
      }
      send(chunk(body, {}, "stop"));
      if (body.stream_options && body.stream_options.include_usage) {
        send({
          id: "chatcmpl-fake",
          object: "chat.completion.chunk",
          created: Math.floor(Date.now() / 1000),
          model: body.model || model,
          choices: [],
          usage: { prompt_tokens: 12, completion_tokens: 8, total_tokens: 20 },
        });
      }
      res.write("data: [DONE]\n\n");
      res.end();
    });
    return;
  }

  if (req.method === "GET" && url.pathname.endsWith("/models")) {
    if (auth !== `Bearer ${key}`) {
      res.writeHead(401, { "content-type": "application/json" });
      res.end(JSON.stringify({ error: { message: "Invalid API key", type: "invalid_request_error", code: "invalid_api_key" } }));
      return;
    }
    res.writeHead(200, { "content-type": "application/json" });
    res.end(JSON.stringify({ object: "list", data: [{ id: model, object: "model", created: 0, owned_by: "fake" }] }));
    return;
  }

  res.writeHead(404, { "content-type": "application/json" });
  res.end(JSON.stringify({ error: { message: `fake-llm has no route for ${req.method} ${url.pathname}` } }));
});

server.listen(Number(process.env.FAKE_LLM_PORT || 0), "127.0.0.1", () => {
  process.stdout.write(JSON.stringify({ port: server.address().port }) + "\n");
});
