import argparse
import json
from pathlib import Path

from chain import sign_transaction, wallet
from node import request


def main():
    parser = argparse.ArgumentParser(description="Campus Chain wallet and node client")
    parser.add_argument("--node", default="http://127.0.0.1:8001")
    commands = parser.add_subparsers(dest="command", required=True)
    create = commands.add_parser("wallet")
    create.add_argument("file")
    for name in ("balance", "mine"):
        cmd = commands.add_parser(name)
        cmd.add_argument("address")
    send = commands.add_parser("send")
    send.add_argument("wallet_file")
    send.add_argument("recipient")
    send.add_argument("amount", type=int)
    commands.add_parser("status")
    commands.add_parser("sync")
    args = parser.parse_args()
    if args.command == "wallet":
        result = wallet()
        target = Path(args.file)
        target.parent.mkdir(parents=True, exist_ok=True)
        with target.open("x", encoding="utf-8") as stream:
            json.dump(result, stream, indent=2)
        print(json.dumps({"address": result["address"], "saved_to": str(target)}, indent=2))
        return
    if args.command == "send":
        keys = json.loads(Path(args.wallet_file).read_text(encoding="utf-8"))
        account = request(args.node + "/accounts/" + keys["address"])
        result = request(args.node + "/transactions", sign_transaction(keys["private_key"], args.recipient, args.amount, account["next_nonce"]))
    elif args.command == "mine":
        result = request(args.node + "/mine", {"miner": args.address})
    elif args.command == "balance":
        result = request(args.node + "/accounts/" + args.address)
    else:
        result = request(args.node + "/" + args.command, {} if args.command == "sync" else None)
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()
