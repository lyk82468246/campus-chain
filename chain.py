"""A small, deliberately low-difficulty account-based proof-of-work chain."""
import copy
import hashlib
import json
import threading
import time
from pathlib import Path
from storage import SQLiteStore

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey, Ed25519PublicKey

DIFFICULTY = 3  # leading hexadecimal zeros; fixed for the whole network
REWARD = 50
MAX_TRANSACTIONS = 100
MAX_INT = 2**63 - 1


def protocol_integer(value, minimum=0, maximum=MAX_INT):
    return type(value) is int and minimum <= value <= maximum


def encoded(value):
    return json.dumps(value, sort_keys=True, separators=(",", ":"), ensure_ascii=True).encode()


def digest(value):
    return hashlib.sha256(encoded(value)).hexdigest()


def wallet():
    key = Ed25519PrivateKey.generate()
    return {
        "private_key": key.private_bytes(serialization.Encoding.Raw, serialization.PrivateFormat.Raw,
                                         serialization.NoEncryption()).hex(),
        "address": key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw).hex(),
    }


def address_valid(value):
    try:
        return isinstance(value, str) and len(value) == 64 and len(bytes.fromhex(value)) == 32
    except ValueError:
        return False


def sign_transaction(private_key, recipient, amount, nonce):
    key = Ed25519PrivateKey.from_private_bytes(bytes.fromhex(private_key))
    tx = {"sender": key.public_key().public_bytes(serialization.Encoding.Raw, serialization.PublicFormat.Raw).hex(),
          "recipient": recipient.lower(), "amount": amount, "nonce": nonce}
    return dict(tx, signature=key.sign(encoded(tx)).hex())


GENESIS = {"height": 0, "previous_hash": "0" * 64, "timestamp": 0,
           "transactions": [], "miner": "", "nonce": 0}


def apply_transaction(tx, balances, nonces):
    if not isinstance(tx, dict) or set(tx) != {"sender", "recipient", "amount", "nonce", "signature"}:
        raise ValueError("invalid transaction fields")
    sender, recipient, amount, nonce = (tx[k] for k in ("sender", "recipient", "amount", "nonce"))
    if not address_valid(sender) or not address_valid(recipient):
        raise ValueError("invalid address")
    if not protocol_integer(amount, 1) or not protocol_integer(nonce, maximum=MAX_INT - 1):
        raise ValueError("amount or account nonce outside protocol integer range")
    sender, recipient = sender.lower(), recipient.lower()
    if nonce != nonces.get(sender, 0):
        raise ValueError("incorrect account nonce")
    if balances.get(sender, 0) < amount:
        raise ValueError("insufficient balance")
    try:
        body = {k: v for k, v in tx.items() if k != "signature"}
        Ed25519PublicKey.from_public_bytes(bytes.fromhex(sender)).verify(bytes.fromhex(tx["signature"]), encoded(body))
    except (InvalidSignature, ValueError, TypeError):
        raise ValueError("invalid signature") from None
    if sender != recipient and balances.get(recipient, 0) > MAX_INT - amount:
        raise ValueError("balance overflow")
    balances[sender] = balances.get(sender, 0) - amount
    balances[recipient] = balances.get(recipient, 0) + amount
    nonces[sender] = nonce + 1


def validate_chain(blocks):
    if not isinstance(blocks, list) or not blocks or encoded(blocks[0]) != encoded(GENESIS):
        raise ValueError("incorrect genesis block")
    balances, nonces = {}, {}
    for height, block in enumerate(blocks[1:], 1):
        if not isinstance(block, dict) or set(block) != set(GENESIS):
            raise ValueError("invalid block fields")
        if not protocol_integer(block["height"]) or block["height"] != height or block["previous_hash"] != digest(blocks[height - 1]):
            raise ValueError("broken block link")
        if not protocol_integer(block["timestamp"]) or block["timestamp"] < blocks[height - 1]["timestamp"]:
            raise ValueError("invalid timestamp")
        if not protocol_integer(block["nonce"]) or not digest(block).startswith("0" * DIFFICULTY):
            raise ValueError("invalid proof of work")
        if not address_valid(block["miner"]):
            raise ValueError("invalid miner address")
        if not isinstance(block["transactions"], list) or len(block["transactions"]) > MAX_TRANSACTIONS:
            raise ValueError("invalid transaction list")
        for tx in block["transactions"]:
            apply_transaction(tx, balances, nonces)
        miner = block["miner"].lower()
        if balances.get(miner, 0) > MAX_INT - REWARD:
            raise ValueError("reward overflow")
        balances[miner] = balances.get(miner, 0) + REWARD
    return balances, nonces


class Chain:
    def __init__(self, path=None):
        self.lock = threading.RLock()
        self.path = Path(path) if path else None
        self.store = SQLiteStore(self.path) if self.path and self.path.suffix.lower() != ".json" else None
        if self.store:
            loaded = self.store.load()
        elif self.path and self.path.exists():
            loaded = json.loads(self.path.read_text(encoding="utf-8"))
        else:
            loaded = None
        self.blocks = loaded if loaded is not None else [copy.deepcopy(GENESIS)]
        validate_chain(self.blocks)
        self.pending = []
        if loaded is None:
            self._persist(self.blocks)

    def snapshot(self):
        with self.lock:
            return copy.deepcopy(self.blocks)

    def account(self, address):
        address = address.lower()
        with self.lock:
            balances, nonces = validate_chain(self.blocks)
            confirmed_nonce = nonces.get(address, 0)
            confirmed_balance = balances.get(address, 0)
            for tx in self.pending:
                apply_transaction(tx, balances, nonces)
            return {"address": address, "balance": confirmed_balance, "nonce": confirmed_nonce,
                    "available_balance": balances.get(address, 0), "next_nonce": nonces.get(address, 0)}

    def submit(self, tx):
        with self.lock:
            balances, nonces = validate_chain(self.blocks)
            for pending in self.pending:
                apply_transaction(pending, balances, nonces)
            apply_transaction(tx, balances, nonces)
            self.pending.append(copy.deepcopy(tx))
            return digest(tx)

    def _persist(self, blocks):
        if self.store:
            self.store.replace(blocks)
        elif self.path:
            self.path.parent.mkdir(parents=True, exist_ok=True)
            temporary = self.path.with_suffix(".tmp")
            temporary.write_text(json.dumps(blocks, indent=2), encoding="utf-8")
            temporary.replace(self.path)

    def adopt(self, blocks):
        with self.lock:
            balances, nonces = validate_chain(blocks)
            if len(blocks) <= len(self.blocks):
                return False
            # Each block uses the same target, so length represents cumulative work.
            candidates = [tx for block in self.blocks[1:] for tx in block["transactions"]] + self.pending
            pending = []
            for tx in candidates:
                try:
                    apply_transaction(tx, balances, nonces)
                    pending.append(tx)
                except ValueError:
                    pass
            self._persist(blocks)
            self.blocks = copy.deepcopy(blocks)
            self.pending = copy.deepcopy(pending)
            return True

    def mine(self, miner):
        if not address_valid(miner):
            raise ValueError("invalid miner address")
        miner = miner.lower()
        with self.lock:
            base = self.snapshot()
            block = {"height": len(base), "previous_hash": digest(base[-1]),
                     "timestamp": max(int(time.time()), base[-1]["timestamp"]),
                     "transactions": copy.deepcopy(self.pending[:MAX_TRANSACTIONS]), "miner": miner, "nonce": 0}
        while not digest(block).startswith("0" * DIFFICULTY):
            if block["nonce"] == MAX_INT:
                raise ValueError("mining nonce exhausted")
            block["nonce"] += 1
        if not self.adopt(base + [block]):
            raise ValueError("chain advanced during mining; retry")
        return block
