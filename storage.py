"""SQLite block storage; each replacement commits as a single transaction."""
import json
import sqlite3
from contextlib import closing
from pathlib import Path


class SQLiteStore:
    def __init__(self, path):
        self.path = Path(path)
        self.path.parent.mkdir(parents=True, exist_ok=True)
        with closing(self.connect()) as connection, connection:
            version = connection.execute("PRAGMA user_version").fetchone()[0]
            if version not in (0, 1):
                raise ValueError(f"unsupported database version: {version}")
            connection.execute("CREATE TABLE IF NOT EXISTS blocks (height INTEGER PRIMARY KEY, body TEXT NOT NULL)")
            connection.execute("PRAGMA user_version = 1")

    def connect(self):
        return sqlite3.connect(self.path, timeout=5)

    def load(self):
        with closing(self.connect()) as connection:
            rows = connection.execute("SELECT height, body FROM blocks ORDER BY height").fetchall()
        if not rows:
            return None
        if [height for height, _ in rows] != list(range(len(rows))):
            raise ValueError("database contains nonconsecutive block heights")
        return [json.loads(body) for _, body in rows]

    def replace(self, blocks):
        rows = [(block["height"], json.dumps(block, sort_keys=True, separators=(",", ":"))) for block in blocks]
        with closing(self.connect()) as connection, connection:
            connection.execute("DELETE FROM blocks")
            connection.executemany("INSERT INTO blocks(height, body) VALUES (?, ?)", rows)
