"""Build Go and exercise one Python node plus two Go nodes and both CLIs."""
import json
import os
import socket
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack
from pathlib import Path
from urllib.error import HTTPError
from urllib.request import urlopen

from chain import Chain, sign_transaction, wallet
from demo import require
from node import request


def run():
    root = Path(__file__).parent.resolve()
    environment = dict(os.environ)
    environment.setdefault("GOCACHE", str(root / "data" / "go-cache"))
    with tempfile.TemporaryDirectory() as temporary, ExitStack() as resources:
        folder = Path(temporary)
        executable = folder / ("campus-chain.exe" if os.name == "nt" else "campus-chain")
        subprocess.run(["go", "build", "-o", str(executable), "."], cwd=root / "go", env=environment, check=True)
        reservations = [resources.enter_context(socket.socket()) for _ in range(3)]
        for sock in reservations:
            sock.bind(("127.0.0.1", 0))
        ports = [sock.getsockname()[1] for sock in reservations]
        urls = [f"http://127.0.0.1:{port}" for port in ports]
        processes = {}

        def stop(index):
            process = processes.get(index)
            if process and process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)

        def start(index):
            reservations[index].close()
            args = ([sys.executable, str(root / "node.py")] if index == 0 else [str(executable), "node"])
            args += ["--port", str(ports[index]), "--data", str(folder / f"node-{index}.json"), "--sync-interval", "0.2"]
            for peer in urls:
                if peer != urls[index]:
                    args += ["--peer", peer]
            log = resources.enter_context((folder / f"node-{index}.log").open("a", encoding="utf-8"))
            process = subprocess.Popen(args, stdout=log, stderr=log,
                                       creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
            processes[index] = process
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                require(process.poll() is None, f"node {index} exited")
                try:
                    request(urls[index] + "/status")
                    return
                except OSError:
                    time.sleep(0.1)
            raise RuntimeError("node startup timed out")

        def cli(*args):
            result = subprocess.run([str(executable), *args], capture_output=True, text=True, check=True)
            return json.loads(result.stdout)

        try:
            for i in range(3):
                start(i)
            tips = [request(url + "/status")["tip"] for url in urls]
            require(len(set(tips)) == 1, "genesis differs")
            for url in urls[1:]:
                with urlopen(url, timeout=5) as response:
                    require("区块浏览器" in response.read().decode(), "Go explorer missing")
                require(request(url + "/explorer")["blocks"][0]["hash"] == tips[0], "explorer hash differs")
            alice = wallet()
            wallet_file = folder / "bob.json"
            bob = cli("wallet", "--file", str(wallet_file))
            # Python mining and signature, Go receives and mines the transaction.
            request(urls[0] + "/mine", {"miner": alice["address"].upper()})
            transaction = sign_transaction(alice["private_key"], bob["address"].upper(), 12, 0)
            request(urls[0] + "/transactions", transaction)
            request(urls[1] + "/mine", {"miner": alice["address"].upper()})
            require(all(request(url + "/accounts/" + bob["address"])["balance"] == 12 for url in urls), "Python-to-Go transfer failed")
            # Go signs with its wallet; Python verifies and mines.
            cli("send", "--node", urls[1], "--file", str(wallet_file), "--to", alice["address"].upper(), "--amount", "5")
            request(urls[0] + "/mine", {"miner": bob["address"]})
            for url in urls:
                require(request(url + "/accounts/" + alice["address"])["balance"] == 93, "Alice state mismatch")
                require(request(url + "/accounts/" + alice["address"].upper())["balance"] == 93, "uppercase account mismatch")
                require(request(url + "/accounts/" + bob["address"])["balance"] == 57, "Bob state mismatch")
                try:
                    request(url + "/transactions", transaction)
                    raise RuntimeError("replay accepted")
                except HTTPError as error:
                    require(error.code == 400, "incorrect replay error")
            for malformed in ({}, [], {"height": 0}):
                try:
                    request(urls[1] + "/receive-chain", malformed)
                    raise RuntimeError("malformed chain accepted")
                except HTTPError as error:
                    require(error.code == 400, "incorrect invalid-chain error")
            overflow_chain = request(urls[0] + "/chain")
            overflow_chain[-1]["timestamp"] = 2**63
            for url in urls:
                try:
                    request(url + "/receive-chain", overflow_chain)
                    raise RuntimeError("integer overflow chain accepted")
                except HTTPError as error:
                    require(error.code == 400, "incorrect integer overflow error")
            stop(2)
            request(urls[0] + "/mine", {"miner": alice["address"]})
            start(2)
            deadline = time.monotonic() + 15
            while request(urls[2] + "/status")["height"] != 4:
                require(time.monotonic() < deadline, "Go automatic recovery timed out")
                time.sleep(0.1)
            require(len({request(url + "/status")["tip"] for url in urls}) == 1, "mixed tips differ")
            # Go's persisted JSON is also accepted by the Python implementation.
            stop(2)
            require(len(Chain(folder / "node-2.json").snapshot()) == 5, "Go disk chain rejected by Python")
            print(json.dumps({"result": "PASS", "nodes": ["Python", "Go", "Go"], "height": 4,
                              "checks": ["shared genesis", "Python-to-Go transfer", "Go-to-Python transfer",
                                         "mixed mining", "replay rejection", "Go restart and sync", "JSON storage compatibility", "Go explorer"]}))
        finally:
            for i in processes:
                stop(i)


if __name__ == "__main__":
    run()
