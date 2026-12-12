#!/usr/bin/env python3
"""A tiny OpenAI-compatible fake model for driving `ggcode acp` end to end.

Usage: fake_llm.py <port> <out-path-file> [<request-log>]

Streaming requests alternate: odd ones ask for one write_file call (into the
path named by the out-path file, with a content that differs every time), even
ones answer with plain text. A fresh conversation (no assistant message yet)
starts the alternation over. Non-streaming requests get a plain text answer.

A user message that contains "[[call:<tool>:<json arguments>]]" is answered
with one call of that tool instead, until a tool result is in the
conversation. With a request log, every request is appended to it as one JSON
line: the model asked for, the system prompt, the tool names offered and the
last message that is not the system prompt.
"""
import json
import sys
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
OUT_FILE = sys.argv[2]  # holds the path the driver wants written
LOG_FILE = sys.argv[3] if len(sys.argv) > 3 else ""
calls = 0
lock = threading.Lock()


def out_path():
    with open(OUT_FILE) as f:
        return f.read().strip()


def text_of(content):
    if isinstance(content, list):
        return "".join(part.get("text", "") for part in content if isinstance(part, dict))
    return content or ""


def spoken_messages(messages):
    return [m for m in messages if m.get("role") != "system"]


def last_message(messages):
    spoken = spoken_messages(messages)
    if not spoken:
        return {"role": "", "content": ""}
    return {"role": spoken[-1].get("role"), "content": text_of(spoken[-1].get("content"))}


def requested_call(messages):
    """The "[[call:...]]" marker of the turn, or None. The agent may add a
    message of its own after the user's (a mode switch adds an autopilot
    nudge), and once a tool result is in the call was made."""
    spoken = spoken_messages(messages)
    if not spoken or spoken[-1].get("role") == "tool":
        return None
    for m in reversed(spoken[-3:]):
        if m.get("role") == "user" and "[[call:" in text_of(m.get("content")):
            marked = text_of(m.get("content"))
            spec = marked.split("[[call:", 1)[1].split("]]", 1)[0]
            name, _, args = spec.partition(":")
            return name.strip(), (args or "{}")
    return None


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
        messages = req.get("messages", [])
        if LOG_FILE:
            entry = {
                "model": req.get("model"),
                "tools": sorted((t.get("function") or {}).get("name", "") for t in (req.get("tools") or [])),
                "system": [text_of(m.get("content")) for m in messages if m.get("role") == "system"],
                "last": last_message(messages),
            }
            with lock:
                with open(LOG_FILE, "a") as f:
                    f.write(json.dumps(entry) + "\n")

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

        call = requested_call(messages)
        with lock:
            # A conversation that has no assistant message yet is a fresh one:
            # start its alternation over, so every new session gets a write first.
            if not any(m.get("role") == "assistant" for m in messages):
                calls = 0
            calls += 1
            n = calls
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()

        def chunk(delta, finish=None, usage=None):
            payload = {"id": "x", "object": "chat.completion.chunk", "created": 0, "model": "m",
                       "choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            if usage is not None:
                payload["usage"] = usage
            self.wfile.write(("data: " + json.dumps(payload) + "\n\n").encode())
            self.wfile.flush()

        if call:
            name, args = call
            chunk({"role": "assistant", "content": "Looking"})
            chunk({"role": "assistant", "tool_calls": [{"index": 0, "id": "call-%d" % n, "type": "function",
                                                         "function": {"name": name, "arguments": ""}}]})
            chunk({"tool_calls": [{"index": 0, "function": {"arguments": args}}]})
            chunk({}, "tool_calls")
        elif n % 2 == 1:
            args = json.dumps({"path": out_path(), "content": "hello %d" % n})
            chunk({"role": "assistant", "content": "Working"})
            chunk({"role": "assistant", "tool_calls": [{"index": 0, "id": "call-%d" % n, "type": "function",
                                                         "function": {"name": "write_file", "arguments": ""}}]})
            chunk({"tool_calls": [{"index": 0, "function": {"arguments": args}}]})
            chunk({}, "tool_calls")
        else:
            chunk({"role": "assistant", "content": "Done"})
            chunk({}, "stop", usage={"prompt_tokens": 1200, "completion_tokens": 80, "total_tokens": 1280})
        self.wfile.write(b"data: [DONE]\n\n")
        self.wfile.flush()
        self.close_connection = True

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
