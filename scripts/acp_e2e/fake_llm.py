#!/usr/bin/env python3
"""A tiny OpenAI-compatible fake model for driving `ggcode acp` end to end.

Usage: fake_llm.py <port> <out-path-file>

Streaming requests alternate: odd ones ask for one write_file call (into the
path named by the out-path file, with a content that differs every time), even
ones answer with plain text. Non-streaming requests get a plain text answer.
"""
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
OUT_FILE = sys.argv[2]  # holds the path the driver wants written
calls = 0
lock = threading.Lock()


def out_path():
    with open(OUT_FILE) as f:
        return f.read().strip()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def do_POST(self):
        global calls
        length = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(length)
        try:
            req = json.loads(raw)
        except ValueError:
            req = {}
        if not req.get("stream"):
            # A plain chat completion: what token counting or side calls get.
            payload = {"id": "x", "object": "chat.completion", "created": 0, "model": "m",
                       "choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"},
                                    "finish_reason": "stop"}],
                       "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2}}
            data = json.dumps(payload).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return

        with lock:
            # A conversation that has no assistant message yet is a fresh one:
            # start its alternation over, so every new session gets a write first.
            if not any(m.get("role") == "assistant" for m in req.get("messages", [])):
                calls = 0
            calls += 1
            n = calls
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()

        def chunk(delta, finish=None):
            payload = {"id": "x", "object": "chat.completion.chunk", "created": 0, "model": "m",
                       "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            self.wfile.write(("data: " + json.dumps(payload) + "\n\n").encode())
            self.wfile.flush()

        if n % 2 == 1:
            args = json.dumps({"path": out_path(), "content": "hello %d" % n})
            chunk({"role": "assistant", "content": "Working"})
            chunk({"role": "assistant", "tool_calls": [{"index": 0, "id": "call-%d" % n, "type": "function",
                                                         "function": {"name": "write_file", "arguments": ""}}]})
            chunk({"tool_calls": [{"index": 0, "function": {"arguments": args}}]})
            chunk({}, "tool_calls")
        else:
            chunk({"role": "assistant", "content": "Done"})
            chunk({}, "stop")
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()
        self.close_connection = True

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
