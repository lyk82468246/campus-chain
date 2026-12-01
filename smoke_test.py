"""Exercise three real HTTP processes, including an offline node catching up."""
import json
import socket
import subprocess
import sys
import tempfile
import time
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
                        "--data", str(Path(folder) / f"node{index}.json"), "--sync-interval", "0.2"]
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
                deadline = time.monotonic() + 10
                while request(urls[2] + "/status")["height"] < 3:
                    if time.monotonic() >= deadline:
                        raise AssertionError("automatic sync timed out")
                    time.sleep(0.1)
                assert not request(urls[2] + "/sync", {})["adopted"]
                assert len({request(url + "/status")["tip"] for url in urls}) == 1
                print(json.dumps({"result": "PASS", "nodes": 3, "height": 3,
                                  "checks": ["explorer HTTP", "malformed transaction rejection", "broadcast", "signed transfer", "consistent state", "automatic offline sync", "manual sync"]}))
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
