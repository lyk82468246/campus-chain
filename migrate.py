"""Validate a legacy JSON chain and copy it to a new SQLite database."""
import argparse
import json
from pathlib import Path

from chain import validate_chain
from storage import SQLiteStore


def migrate(source, destination):
    source, destination = Path(source), Path(destination)
    if destination.suffix.lower() not in (".sqlite3", ".db", ".sqlite"):
        raise ValueError("destination must end in .sqlite3, .sqlite or .db")
    blocks = json.loads(source.read_text(encoding="utf-8"))
    validate_chain(blocks)
    destination.parent.mkdir(parents=True, exist_ok=True)
    # Exclusive creation protects existing databases, including an empty file.
    with destination.open("xb"):
        pass
    try:
        SQLiteStore(destination).replace(blocks)
    except Exception:
        destination.unlink()
        raise
    return len(blocks) - 1


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("source")
    parser.add_argument("destination")
    args = parser.parse_args()
    height = migrate(args.source, args.destination)
    print(json.dumps({"height": height, "database": args.destination}))
