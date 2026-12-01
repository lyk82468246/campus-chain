import json
import sqlite3
import tempfile
import unittest
from contextlib import closing
from pathlib import Path

from chain import Chain, wallet
from migrate import migrate


class StorageTests(unittest.TestCase):
    def setUp(self):
        self.folder = tempfile.TemporaryDirectory()
        self.addCleanup(self.folder.cleanup)
        self.path = Path(self.folder.name) / "chain.sqlite3"
        self.address = wallet()["address"]

    def test_sqlite_restart_restores_state(self):
        chain = Chain(self.path)
        chain.mine(self.address)
        restored = Chain(self.path)
        self.assertEqual(restored.snapshot(), chain.snapshot())
        self.assertEqual(restored.account(self.address)["balance"], 50)
        self.assertEqual(self.path.read_bytes()[:16], b"SQLite format 3\x00")

    def test_failed_write_rolls_back_disk_and_memory(self):
        chain = Chain(self.path)
        chain.mine(self.address)
        before = chain.snapshot()
        with closing(chain.store.connect()) as connection, connection:
            connection.execute("CREATE TRIGGER reject_insert BEFORE INSERT ON blocks WHEN NEW.height=2 BEGIN SELECT RAISE(ABORT, 'simulated write failure'); END")
        with self.assertRaises(sqlite3.IntegrityError):
            chain.mine(self.address)
        self.assertEqual(chain.snapshot(), before)
        self.assertEqual(Chain(self.path).snapshot(), before)

    def test_migration_preserves_source_and_refuses_overwrite(self):
        source = Path(self.folder.name) / "old.json"
        legacy = Chain(source)
        legacy.mine(self.address)
        before = source.read_bytes()
        self.assertEqual(migrate(source, self.path), 1)
        self.assertEqual(source.read_bytes(), before)
        self.assertEqual(Chain(self.path).snapshot(), legacy.snapshot())
        with self.assertRaises(FileExistsError):
            migrate(source, self.path)
        self.assertEqual(Chain(self.path).snapshot(), legacy.snapshot())

    def test_invalid_migration_creates_no_database(self):
        source = Path(self.folder.name) / "invalid.json"
        source.write_text(json.dumps([{"height": 0}]), encoding="utf-8")
        with self.assertRaises(ValueError):
            migrate(source, self.path)
        self.assertFalse(self.path.exists())

    def test_corrupted_database_is_rejected(self):
        chain = Chain(self.path)
        chain.mine(self.address)
        with closing(chain.store.connect()) as connection, connection:
            connection.execute("UPDATE blocks SET body='{}' WHERE height=1")
        with self.assertRaises(ValueError):
            Chain(self.path)


if __name__ == "__main__":
    unittest.main()
