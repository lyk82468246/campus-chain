"""Exercise three real HTTP processes, including an offline node catching up."""
import json
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
from contextlib import closing
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import urlopen

from chain import sign_transaction, wallet
from node import request


def run():
    processes = []
    reservations = []
    try:
        for _ in range(3):
            sock = socket.socket()
            sock.bind(("127.0.0.1", 0))
            reservations.append(sock)
        ports = [sock.getsockname()[1] for sock in reservations]
        urls = [f"http://127.0.0.1:{port}" for port in ports]
        with tempfile.TemporaryDirectory() as folder:
            def start(index):
                args = [sys.executable, "node.py", "--port", str(ports[index]),
                        "--data", str(Path(folder) / f"node{index}.sqlite3"), "--sync-interval", "0.2"]
                for peer in urls:
                    if peer != urls[index]:
                        args += ["--peer", peer]
                process = subprocess.Popen(args, cwd=Path(__file__).parent, stdout=subprocess.DEVNULL,
                                           stderr=subprocess.DEVNULL)
                processes.append(process)
                for _ in range(100):
                    if process.poll() is not None:
                        raise RuntimeError("node exited during startup")
                    try:
                        request(urls[index] + "/status")
                        return process
                    except OSError:
                        time.sleep(0.05)
                raise RuntimeError("node startup timed out")

            try:
                for i, sock in enumerate(reservations):
                    sock.close()
                    start(i)
                alice, bob = wallet(), wallet()
                with urlopen(urls[0], timeout=5) as response:
                    assert "区块浏览器" in response.read().decode("utf-8")
                assert request(urls[0] + "/explorer")["blocks"][0]["height"] == 0
                try:
                    request(urls[0] + "/transactions", {"sender": "invalid"})
                    raise AssertionError("malformed transaction accepted")
                except HTTPError as error:
                    assert error.code == 400
                for endpoint, body in (("/mine", []), ("/mine", {"miner": None}),
                                       ("/transactions", None), ("/receive-chain", {})):
                    try:
                        request(urls[0] + endpoint, body if body is not None else [])
                        raise AssertionError("malformed request accepted")
                    except HTTPError as error:
                        assert error.code == 400
                assert request(urls[0] + "/status")["height"] == 0
                database = Path(folder) / "node0.sqlite3"
                with closing(sqlite3.connect(database)) as connection, connection:
                    connection.execute("CREATE TRIGGER reject_insert BEFORE INSERT ON blocks WHEN NEW.height=1 BEGIN SELECT RAISE(ABORT, 'simulated write failure'); END")
                try:
                    request(urls[0] + "/mine", {"miner": alice["address"]})
                    raise AssertionError("failed database write reported as successful")
                except HTTPError as error:
                    assert error.code == 503
                    assert json.loads(error.read())["error"] == "storage unavailable; chain was not updated"
                assert request(urls[0] + "/status")["height"] == 0
                with closing(sqlite3.connect(database)) as connection, connection:
                    connection.execute("DROP TRIGGER reject_insert")
                request(urls[0] + "/mine", {"miner": alice["address"]})
                request(urls[0] + "/transactions", sign_transaction(alice["private_key"], bob["address"], 12, 0))
                assert all(len(request(url + "/pending")) == 1 for url in urls)
                request(urls[1] + "/mine", {"miner": alice["address"]})
                assert all(request(url + "/accounts/" + bob["address"])["balance"] == 12 for url in urls)
                assert len({request(url + "/status")["tip"] for url in urls}) == 1
                offline = processes[2]
                offline.terminate()
                offline.wait(timeout=10)
                request(urls[0] + "/mine", {"miner": alice["address"]})
                start(2)
                # Before reconnecting, the SQLite file must contain the pre-outage state.
                with closing(sqlite3.connect(Path(folder) / "node2.sqlite3")) as connection:
                    assert connection.execute("SELECT COUNT(*) FROM blocks").fetchone()[0] >= 3
                deadline = time.monotonic() + 10
                while request(urls[2] + "/status")["height"] < 3:
                    if time.monotonic() >= deadline:
                        raise AssertionError("automatic sync timed out")
                    time.sleep(0.1)
                assert not request(urls[2] + "/sync", {})["adopted"]
                assert len({request(url + "/status")["tip"] for url in urls}) == 1
                print(json.dumps({"result": "PASS", "nodes": 3, "height": 3,
                                  "checks": ["explorer HTTP", "malformed request rejection", "storage error HTTP 503", "broadcast", "signed transfer", "consistent state", "SQLite restart persistence", "automatic offline sync", "manual sync"]}))
            finally:
                for process in processes:
                    if process.poll() is None:
                        process.terminate()
                        process.wait(timeout=10)
    finally:
        for sock in reservations:
            sock.close()


if __name__ == "__main__":
    run()
