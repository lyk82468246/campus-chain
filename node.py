"""Local HTTP node. No private keys are accepted by this server."""
import argparse
import json
import threading
import sqlite3
import logging
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.error import URLError
from urllib.parse import urlparse
from urllib.request import Request, urlopen

from chain import Chain, DIFFICULTY, REWARD, digest


def request(url, value=None):
    data = None if value is None else json.dumps(value).encode()
    req = Request(url, data=data, headers={"Content-Type": "application/json"})
    with urlopen(req, timeout=5) as response:
        return json.loads(response.read(8 * 1024 * 1024))


def serve(port, path, peers, sync_interval=3):
    chain = Chain(path)
    peers = list(dict.fromkeys(p.rstrip("/") for p in peers))
    stopping = threading.Event()
    sync_lock = threading.Lock()

    def synchronize():
        adopted = False
        with sync_lock:
            for peer in peers:
                try:
                    candidate = request(peer + "/chain")
                except (URLError, TimeoutError, OSError, ValueError):
                    continue
                try:
                    adopted = chain.adopt(candidate) or adopted
                except ValueError:
                    continue
        return adopted

    def automatic_sync():
        while not stopping.wait(sync_interval):
            try:
                synchronize()
            except (sqlite3.Error, OSError):
                logging.exception("Automatic sync could not persist the chain; retrying next round")

    def broadcast(endpoint, value):
        for peer in peers:
            try:
                request(peer + endpoint, value)
            except (URLError, TimeoutError, OSError, ValueError):
                pass  # A disconnected peer can catch up through /sync.

    class Handler(BaseHTTPRequestHandler):
        def reply(self, value, status=200):
            payload = json.dumps(value).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)

        def do_GET(self):
            path = urlparse(self.path).path
            if path == "/":
                payload = Path(__file__).with_name("explorer.html").read_bytes()
                self.send_response(200)
                self.send_header("Content-Type", "text/html; charset=utf-8")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)
            elif path == "/explorer":
                with chain.lock:
                    blocks = chain.snapshot()
                    self.reply({"blocks": [dict(b, hash=digest(b)) for b in blocks],
                                "pending": chain.pending, "peers": peers,
                                "difficulty": DIFFICULTY, "reward": REWARD,
                                "sync_interval": sync_interval})
            elif path == "/status":
                blocks = chain.snapshot()
                self.reply({"height": len(blocks) - 1, "tip": digest(blocks[-1]),
                            "difficulty": DIFFICULTY, "reward": REWARD, "peers": peers})
            elif path == "/chain":
                self.reply(chain.snapshot())
            elif path == "/pending":
                with chain.lock:
                    self.reply(chain.pending)
            elif path.startswith("/accounts/"):
                self.reply(chain.account(path.rsplit("/", 1)[-1]))
            else:
                self.reply({"error": "not found"}, 404)

        def do_POST(self):
            try:
                size = int(self.headers.get("Content-Length", "0"))
                if size < 0 or size > 2 * 1024 * 1024:
                    raise ValueError("request too large")
                value = json.loads(self.rfile.read(size) or b"{}")
                path = urlparse(self.path).path
                if path in ("/transactions", "/receive-transaction"):
                    txid = chain.submit(value)
                    if path == "/transactions":
                        broadcast("/receive-transaction", value)
                    self.reply({"transaction_id": txid}, 201)
                elif path == "/mine":
                    block = chain.mine(value["miner"])
                    broadcast("/receive-chain", chain.snapshot())
                    self.reply(block, 201)
                elif path == "/receive-chain":
                    self.reply({"adopted": chain.adopt(value)})
                elif path == "/sync":
                    adopted = synchronize()
                    self.reply({"adopted": adopted, "height": len(chain.snapshot()) - 1})
                else:
                    self.reply({"error": "not found"}, 404)
            except (ValueError, KeyError, TypeError) as exc:
                self.reply({"error": str(exc)}, 400)
            except (sqlite3.Error, OSError):
                logging.exception("Could not persist chain")
                self.reply({"error": "storage unavailable; chain was not updated"}, 503)

    server = ThreadingHTTPServer(("127.0.0.1", port), Handler)
    worker = None
    if sync_interval > 0:
        worker = threading.Thread(target=automatic_sync, daemon=True)
        worker.start()
    print(f"Campus Chain listening on http://127.0.0.1:{port}", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        stopping.set()
        server.server_close()
        if worker:
            worker.join(timeout=6)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=8001)
    parser.add_argument("--data", default="data/node1.sqlite3")
    parser.add_argument("--peer", action="append", default=[])
    parser.add_argument("--sync-interval", type=float, default=3,
                        help="seconds between automatic syncs; 0 disables")
    args = parser.parse_args()
    if not 0 <= args.sync_interval <= 3600:
        parser.error("sync interval must be between 0 and 3600 seconds")
    serve(args.port, args.data, args.peer, args.sync_interval)
