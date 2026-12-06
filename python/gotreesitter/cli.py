"""Console script entry point forwarding to the bundled gotreesitter binary."""

from __future__ import annotations

import subprocess
import sys

from .client import executable_path


def main() -> int:
    try:
        bin_path = executable_path()
    except FileNotFoundError as exc:
        print(f"gotreesitter: {exc}", file=sys.stderr)
        return 1
    completed = subprocess.run([bin_path, *sys.argv[1:]])
    return completed.returncode


if __name__ == "__main__":
    raise SystemExit(main())
