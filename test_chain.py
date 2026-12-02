import copy
import tempfile
import unittest
from pathlib import Path

from chain import Chain, MAX_INT, apply_transaction, digest, sign_transaction, validate_chain, wallet


class ChainTests(unittest.TestCase):
    def setUp(self):
        self.a, self.b = wallet(), wallet()
        self.chain = Chain()
        self.chain.mine(self.a["address"])

    def tx(self, amount=12, nonce=0):
        return sign_transaction(self.a["private_key"], self.b["address"], amount, nonce)

    def test_transfer_and_replay(self):
        tx = self.tx()
        self.chain.submit(tx)
        with self.assertRaises(ValueError):
            self.chain.submit(tx)
        self.chain.mine(self.b["address"])
        self.assertEqual(self.chain.account(self.a["address"])["balance"], 38)
        self.assertEqual(self.chain.account(self.b["address"])["balance"], 62)
        self.assertEqual(self.chain.pending, [])
        with self.assertRaises(ValueError):
            self.chain.submit(tx)

    def test_invalid_transactions(self):
        for amount in (-1, 0, 51, True, 1.5):
            with self.assertRaises(ValueError):
                self.chain.submit(self.tx(amount))
        forged = self.tx()
        forged["amount"] = 13
        with self.assertRaises(ValueError):
            self.chain.submit(forged)
        self.chain.submit(self.tx(40))
        with self.assertRaises(ValueError):
            self.chain.submit(self.tx(20, 1))

    def test_tampering(self):
        self.chain.submit(self.tx())
        self.chain.mine(self.b["address"])
        blocks = self.chain.snapshot()
        blocks[2]["transactions"][0]["amount"] = 49
        with self.assertRaises(ValueError):
            validate_chain(blocks)
        blocks = self.chain.snapshot()
        blocks[0]["nonce"] = 1
        with self.assertRaises(ValueError):
            validate_chain(blocks)

    def test_persistence(self):
        with tempfile.TemporaryDirectory() as folder:
            path = Path(folder) / "chain.json"
            saved = Chain(path)
            saved.adopt(self.chain.snapshot())
            self.assertEqual(Chain(path).snapshot(), saved.snapshot())

    def test_reorganization_restores_orphan_transactions(self):
        rival = Chain()
        rival.adopt(self.chain.snapshot())
        self.chain.submit(self.tx())
        self.chain.mine(self.a["address"])
        rival.mine(self.b["address"])
        rival.mine(self.b["address"])
        self.assertTrue(self.chain.adopt(rival.snapshot()))
        self.assertEqual(len(self.chain.pending), 1)
        self.assertEqual(self.chain.account(self.a["address"])["balance"], 50)
        self.chain.mine(self.b["address"])
        self.assertEqual(self.chain.account(self.a["address"])["balance"], 38)
        self.assertFalse(self.chain.adopt(rival.snapshot()))

    def test_reject_invalid_longer_chain(self):
        blocks = copy.deepcopy(self.chain.snapshot())
        block = copy.deepcopy(blocks[-1])
        block["height"] = 2
        block["previous_hash"] = digest(blocks[-1])
        block["miner"] = "invalid"
        with self.assertRaises(ValueError):
            self.chain.adopt(blocks + [block])

    def test_protocol_integer_bounds(self):
        for field in ("height", "timestamp", "nonce"):
            blocks = self.chain.snapshot()
            blocks[1][field] = MAX_INT + 1
            with self.subTest(field=field), self.assertRaises(ValueError):
                validate_chain(blocks)
        for amount, nonce in ((MAX_INT + 1, 0), (1, MAX_INT)):
            with self.assertRaises(ValueError):
                self.chain.submit(self.tx(amount, nonce))
        tx = self.tx(1)
        balances = {self.a["address"]: 50, self.b["address"]: MAX_INT}
        with self.assertRaisesRegex(ValueError, "overflow"):
            apply_transaction(tx, balances, {})
        self.assertEqual(balances[self.a["address"]], 50)

    def test_case_insensitive_accounts_and_legacy_rewards(self):
        blocks = self.chain.snapshot()
        blocks[1]["miner"] = self.a["address"].upper()
        blocks[1]["nonce"] = 0
        while not digest(blocks[1]).startswith("000"):
            blocks[1]["nonce"] += 1
        restored = Chain()
        restored.adopt(blocks)
        self.assertEqual(restored.account(self.a["address"].upper())["balance"], 50)
        tx = sign_transaction(self.a["private_key"], self.b["address"].upper(), 12, 0)
        self.assertEqual(tx["recipient"], self.b["address"])
        restored.submit(tx)
        restored.mine(self.a["address"].upper())
        self.assertEqual(restored.account(self.a["address"])["balance"], 88)
        self.assertEqual(restored.account(self.b["address"].upper())["balance"], 12)


if __name__ == "__main__":
    unittest.main()
