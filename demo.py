"""Run a self-contained three-node demonstration without touching existing data."""
import argparse
import json
import socket
import subprocess
import sys
import time
import uuid
from contextlib import ExitStack
from datetime import datetime
from pathlib import Path
from urllib.error import HTTPError

from chain import sign_transaction, wallet
from node import request


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def demonstrate(output):
    output = Path(output).resolve()
    output.mkdir(parents=True, exist_ok=False)
    processes = {}
    steps = []
    with ExitStack() as resources:
        sockets = [resources.enter_context(socket.socket()) for _ in range(3)]
        for sock in sockets:
            sock.bind(("127.0.0.1", 0))
        ports = [sock.getsockname()[1] for sock in sockets]
        urls = [f"http://127.0.0.1:{port}" for port in ports]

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
            sockets[index].close()
            log = resources.enter_context((output / f"node-{index}.log").open("a", encoding="utf-8"))
            args = [sys.executable, str(Path(__file__).with_name("node.py")), "--port", str(ports[index]),
                    "--data", str(output / f"node-{index}.sqlite3"), "--sync-interval", "0.3"]
            for peer in urls:
                if peer != urls[index]:
                    args.extend(["--peer", peer])
            process = subprocess.Popen(args, stdout=log, stderr=log,
                                       creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
            processes[index] = process
            deadline = time.monotonic() + 15
            while time.monotonic() < deadline:
                require(process.poll() is None, f"node {index} exited; inspect its log")
                try:
                    request(urls[index] + "/status")
                    return
                except OSError:
                    time.sleep(0.1)
            raise RuntimeError(f"node {index} startup timed out")

        def record(name, **details):
            steps.append({"step": name, **details})
            print(json.dumps(steps[-1], ensure_ascii=True), flush=True)

        def rejected(name, transaction):
            try:
                request(urls[0] + "/transactions", transaction)
            except HTTPError as error:
                require(error.code == 400, f"unexpected HTTP status {error.code}")
                record(name, error=json.loads(error.read())["error"])
                return
            raise RuntimeError(f"{name}: invalid transaction was accepted")

        try:
            for index in range(3):
                start(index)
            alice, bob = wallet(), wallet()
            record("start_three_nodes", urls=urls)
            request(urls[0] + "/mine", {"miner": alice["address"]})
            record("mine_initial_reward", alice_balance=request(urls[0] + "/accounts/" + alice["address"])["balance"])
            forged = sign_transaction(alice["private_key"], bob["address"], 12, 0)
            forged["amount"] = 13
            rejected("reject_forged_signature", forged)
            rejected("reject_overspending", sign_transaction(alice["private_key"], bob["address"], 51, 0))
            transaction = sign_transaction(alice["private_key"], bob["address"], 12, 0)
            request(urls[0] + "/transactions", transaction)
            rejected("reject_replay", transaction)
            request(urls[1] + "/mine", {"miner": alice["address"]})
            alice_balance = request(urls[0] + "/accounts/" + alice["address"])["balance"]
            balances = [request(url + "/accounts/" + bob["address"])["balance"] for url in urls]
            require(alice_balance == 88 and balances == [12, 12, 12], "unexpected transfer balances")
            record("confirm_transfer", alice_balance=alice_balance, bob_balances=balances)
            stop(2)
            request(urls[0] + "/mine", {"miner": alice["address"]})
            record("mine_while_node_offline", offline_node=2, height=3)
            start(2)
            deadline = time.monotonic() + 15
            while request(urls[2] + "/status")["height"] != 3:
                require(time.monotonic() < deadline, "automatic sync timed out")
                time.sleep(0.1)
            statuses = [request(url + "/status") for url in urls]
            require(len({status["tip"] for status in statuses}) == 1, "node tips differ")
            record("automatic_recovery", heights=[s["height"] for s in statuses], tip=statuses[0]["tip"])
            result = {"result": "PASS", "steps": steps,
                      "accounts": {"alice": alice["address"], "bob": bob["address"]},
                      "final_balances": {"alice": 138, "bob": 12}}
            require(all(request(url + "/accounts/" + alice["address"])["balance"] == 138 for url in urls),
                    "final balances differ")
            (output / "result.json").write_text(json.dumps(result, indent=2), encoding="utf-8")
            print(json.dumps({"result": "PASS", "artifacts": str(output)}, ensure_ascii=True))
            return result
        finally:
            for index in processes:
                stop(index)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", help="new artifact directory; existing directories are never overwritten")
    args = parser.parse_args()
    destination = args.output or str(Path(__file__).parent / "data" / "demos" /
                                     (datetime.now().strftime("%Y%m%d-%H%M%S") + "-" + uuid.uuid4().hex[:8]))
    demonstrate(destination)
