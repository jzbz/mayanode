#!/usr/bin/env python3
"""Transparent local regtest RPC proxy with an explicit broadcast-only gate."""
import hashlib
import json
import threading
import time
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from settings import STATE

LOCK = threading.Lock()
GATE = {"closed": False, "payloads": {}, "forwards": []}


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *_args):
        pass

    def reply(self, value):
        body = json.dumps(value).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        with LOCK:
            self.reply(GATE)

    def do_POST(self):
        data = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        request = json.loads(data)
        if self.path == "/gate":
            with LOCK:
                GATE["closed"] = bool(request["closed"])
                (STATE / "gate.json").write_text(json.dumps(GATE, indent=2))
                self.reply(GATE)
            return
        if request.get("method") == "sendrawtransaction":
            raw = request["params"][0]
            digest = hashlib.sha256(bytes.fromhex(raw)).hexdigest()
            with LOCK:
                if GATE["closed"]:
                    record = GATE["payloads"].setdefault(
                        digest, {"raw": raw, "attempts": 0, "first_seen": time.time()}
                    )
                    record["attempts"] += 1
                    (STATE / "gate.json").write_text(json.dumps(GATE, indent=2))
                    self.reply(
                        {
                            "jsonrpc": "2.0",
                            "id": request.get("id"),
                            "result": None,
                            "error": {
                                "code": -28,
                                "message": "local churn verification: broadcast held",
                            },
                        }
                    )
                    return
        try:
            forwarded = urllib.request.Request(
                "http://127.0.0.1:18242",
                data=data,
                headers={"Content-Type": "application/json"},
            )
            with urllib.request.urlopen(forwarded, timeout=60) as response:
                reply = json.load(response)
                if request.get("method") == "sendrawtransaction":
                    with LOCK:
                        GATE["forwards"].append(
                            {"digest": digest, "reply": reply, "at": time.time()}
                        )
                        (STATE / "gate.json").write_text(json.dumps(GATE, indent=2))
                self.reply(reply)
        except Exception as exc:
            self.reply(
                {
                    "jsonrpc": "2.0",
                    "id": request.get("id"),
                    "result": None,
                    "error": {"code": -32603, "message": str(exc)},
                }
            )


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 18243), Handler).serve_forever()
