"""Run all acceptance checks with the current Python interpreter."""
import subprocess
import sys
from pathlib import Path


if __name__ == "__main__":
    root = Path(__file__).parent
    for command in (["-m", "unittest", "-v"], ["smoke_test.py"], ["demo.py"]):
        print("Running: " + " ".join(command), flush=True)
        result = subprocess.run([sys.executable, *command], cwd=root)
        if result.returncode:
            sys.exit(result.returncode)
    print("PASS: unit tests, three-node integration, and presentation demo")
