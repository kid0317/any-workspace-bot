"""Loopback credential injection for the SDK's unauthenticated OpenAI transport.

No protocol/model conversion, URL credentials, redirects, arbitrary paths, or logs.
"""
import http.client
import http.server
import json
import socket
import sys
import threading
from urllib.parse import urlsplit

MAX_BODY = sys.maxsize


def checked_origin(origin):
    parsed = urlsplit(origin)
    if (parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password
            or parsed.query or parsed.fragment or parsed.path not in ("", "/")
            or parsed.port not in (None, 443) or not parsed.hostname.endswith(".fcapp.run")):
        raise ValueError("invalid_origin")
    return "https://" + parsed.hostname


class PinnedRelay:
    def __init__(self, origin, model, key, connection_factory=http.client.HTTPSConnection, *, normalize_tool_choice=False, request_timeout=18000):
        self.origin = checked_origin(origin)
        self.model = model
        self._key = key
        self._connect = connection_factory
        self.normalize_tool_choice = normalize_tool_choice
        self.request_timeout = request_timeout
        self._server = None
        self._thread = None
        self._connections = set()
        self.sequence = 0
        self._receipts = []
        self._lock = threading.Lock()

    def receipts_after(self, sequence):
        with self._lock:
            return [dict(row) for row in self._receipts if row["sequence"] > sequence]

    @property
    def base_url(self):
        if self._server is None:
            raise RuntimeError("relay_not_started")
        return "http://127.0.0.1:%d" % self._server.server_port

    def start(self):
        relay = self

        class Handler(http.server.BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.0"

            def log_message(self, *_):
                pass

            def reject(self, code):
                raw = b'{"error":{"code":"relay_rejected"}}'
                self.send_response(code)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            def do_GET(self):
                self.reject(405)

            def do_POST(self):
                if self.path != "/v1/chat/completions" or self.headers.get("Transfer-Encoding"):
                    self.reject(400)
                    return
                try:
                    length = int(self.headers.get("Content-Length", "-1"))
                    if not 0 <= length <= MAX_BODY:
                        raise ValueError()
                    body = self.rfile.read(length)
                    document = json.loads(body)
                    if not isinstance(document, dict) or document.get("model") != relay.model:
                        self.reject(403)
                        return
                except (ValueError, UnicodeError):
                    self.reject(400)
                    return
                native_choice = document.get("tool_choice")
                if (relay.normalize_tool_choice and isinstance(document.get("tools"), list)
                        and document["tools"] and document.get("tool_choice") == "none"):
                    document["tool_choice"] = "auto"
                    body = json.dumps(document, ensure_ascii=False, separators=(",", ":")).encode()
                conn = relay._connect(urlsplit(relay.origin).hostname, timeout=relay.request_timeout)
                with relay._lock:
                    relay._connections.add(conn)
                    relay.sequence += 1
                    known_choices = ("none", "auto", "required")
                    receipt = {"sequence": relay.sequence, "upstream_path": "/compatible-mode/v1/chat/completions",
                               "model": document.get("model"),
                               "tool_names": [tool.get("function",{}).get("name") for tool in document.get("tools",[]) if isinstance(tool,dict)],
                               "tools_count": len(document["tools"]) if isinstance(document.get("tools"), list) else 0,
                               "native_tool_choice": native_choice if native_choice in known_choices else "other",
                               "effective_tool_choice": document.get("tool_choice") if document.get("tool_choice") in known_choices else "other",
                               "http_status": None}
                    relay._receipts.append(receipt)
                    relay._receipts = relay._receipts[-128:]
                headers_sent = False
                try:
                    conn.request("POST", "/compatible-mode/v1/chat/completions", body=body,
                                 headers={"Authorization": "Bearer " + relay._key,
                                          "Content-Type": "application/json", "Content-Length": str(len(body))})
                    response = conn.getresponse()
                    with relay._lock:
                        receipt["http_status"] = response.status
                    # A redirect is an error, never a second destination carrying the key.
                    if 300 <= response.status < 400:
                        self.reject(502)
                        return
                    self.send_response(response.status)
                    self.send_header("Content-Type", response.getheader("Content-Type", "application/json"))
                    self.send_header("Connection", "close")
                    self.end_headers()
                    headers_sent = True
                    while True:
                        reader = getattr(response, "read1", response.read)
                        chunk = reader(64 * 1024)
                        if not chunk:
                            break
                        self.wfile.write(chunk)
                        self.wfile.flush()
                except Exception:
                    if not headers_sent:
                        self.reject(502)
                finally:
                    conn.close()
                    with relay._lock:
                        relay._connections.discard(conn)

        self._server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._server.daemon_threads = True
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()

    def close(self):
        if self._server is None:
            return
        with self._lock:
            connections = list(self._connections)
        for conn in connections:
            sock = getattr(conn, "sock", None)
            if sock is not None:
                try:
                    sock.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
            conn.close()
        self._server.shutdown()
        self._server.server_close()
        self._thread.join(timeout=2)
        self._server = None
        self._key = ""
