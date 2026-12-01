"""Run all acceptance checks with the current Python interpreter."""
import subprocess
import argparse
import os
import sys
from pathlib import Path


if __name__ == "__main__":
    root = Path(__file__).parent
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--with-go", action="store_true", help="also run Go unit tests and mixed-node interoperability")
    args = parser.parse_args()
    for command in (["-m", "unittest", "-v"], ["smoke_test.py"], ["demo.py"]):
        print("Running: " + " ".join(command), flush=True)
        result = subprocess.run([sys.executable, *command], cwd=root)
        if result.returncode:
            sys.exit(result.returncode)
    if args.with_go:
        environment = dict(os.environ)
        environment.setdefault("GOCACHE", str(root.resolve() / "data" / "go-cache"))
        for command, directory in ((["go", "test", "-v", "./..."], root / "go"),
                                   ([sys.executable, "cross_test.py"], root)):
            result = subprocess.run(command, cwd=directory, env=environment)
            if result.returncode:
                sys.exit(result.returncode)
    print("PASS: all requested acceptance checks")
