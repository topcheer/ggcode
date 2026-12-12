#!/usr/bin/env python3
"""A minimal MCP stdio server with one tool, for the config-MCP end-to-end
check: it lets a test see that a server named in ggcode.yaml reaches an ACP
session's tools.

Usage: fake_mcp.py  (speaks MCP JSON-RPC on stdin/stdout)
"""
import json
import sys

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        msg = json.loads(line)
    except ValueError:
        continue
    method = msg.get("method")
    rid = msg.get("id")
    if method == "initialize":
        result = {"protocolVersion": "2024-11-05", "capabilities": {"tools": {}},
                  "serverInfo": {"name": "fake-mcp", "version": "0"}}
    elif method == "tools/list":
        result = {"tools": [{"name": "echo", "description": "Echoes its text back.",
                             "inputSchema": {"type": "object", "properties": {"text": {"type": "string"}},
                                             "required": ["text"]}}]}
    elif method == "tools/call":
        text = ((msg.get("params") or {}).get("arguments") or {}).get("text", "")
        result = {"content": [{"type": "text", "text": "echo: " + text}]}
    else:
        result = {}
    if rid is None:
        continue  # a notification: nothing to answer
    sys.stdout.write(json.dumps({"jsonrpc": "2.0", "id": rid, "result": result}) + "\n")
    sys.stdout.flush()
