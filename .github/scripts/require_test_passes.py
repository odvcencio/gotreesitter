#!/usr/bin/env python3
"""Fail unless every named test reported a top-level pass.

Two modes, standard library only:

  require_test_passes.py --json <file> <package>:<Test> [...]
      Reads `go test -json` output. A name passes only when some event has
      Action "pass" with that exact Package and that exact (top-level) Test.

  require_test_passes.py --text <file> <Test> [...]
      Reads `go test -v` output. A name passes only when a line matches
      ^--- PASS: <name> \\( exactly, so indented subtest lines do not count.

  --min-passes N (either mode, before the names)
      Also requires at least N distinct top-level tests that passed: pass
      events with distinct Package and Test in JSON mode, distinct names on
      ^--- PASS: lines in text mode. Use it where the test names come from a
      pattern computed at run time, so no name can be listed: a pattern that
      selects nothing, or only top-level tests that skip, then fails. A test
      whose subtests all skip still counts as a pass. With --min-passes the
      name list may be empty.

On failure, prints one ::error:: line per missing name and exits 1. An
unreadable file is a failure, and so is an empty name list without
--min-passes.
"""

import argparse
import json
import re
import sys


def read_lines(path):
    with open(path, encoding="utf-8", errors="replace") as handle:
        return handle.readlines()


def json_passed(lines):
    passed = set()
    for line in lines:
        line = line.strip()
        if not line:
            continue
        try:
            event = json.loads(line)
        except ValueError:
            continue
        if not isinstance(event, dict):
            continue
        if event.get("Action") != "pass":
            continue
        package = event.get("Package")
        test = event.get("Test")
        if isinstance(package, str) and isinstance(test, str):
            passed.add((package, test))
    return passed


def text_passed(lines):
    passed = set()
    for line in lines:
        match = re.match(r"^--- PASS: (\S+) \(", line)
        if match:
            passed.add(match.group(1))
    return passed


def positive_int(text):
    value = int(text)
    if value < 1:
        raise argparse.ArgumentTypeError("must be at least 1")
    return value


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--json", metavar="FILE", help="file with go test -json output")
    mode.add_argument("--text", metavar="FILE", help="file with go test -v output")
    parser.add_argument(
        "--min-passes",
        type=positive_int,
        metavar="N",
        help="also require at least N distinct top-level tests that passed",
    )
    parser.add_argument("names", nargs="*", metavar="NAME")
    args = parser.parse_args(argv)

    if not args.names and args.min_passes is None:
        print("::error::no test names given")
        return 1

    path = args.json if args.json is not None else args.text
    try:
        lines = read_lines(path)
    except OSError as error:
        print(f"::error::cannot read {path}: {error}")
        for name in args.names:
            if args.json is not None:
                print(f"::error::no pass event for {name}")
            else:
                print(f"::error::no top-level PASS line for {name}")
        if args.min_passes is not None:
            print(f"::error::0 top-level passes, need {args.min_passes}")
        return 1

    missing = []
    if args.json is not None:
        passed = json_passed(lines)
        top_level = {key for key in passed if "/" not in key[1]}
        for name in args.names:
            package, sep, test = name.rpartition(":")
            if not sep or not package or not test or (package, test) not in passed:
                missing.append(name)
    else:
        top_level = text_passed(lines)
        for name in args.names:
            pattern = r"^--- PASS: " + re.escape(name) + r" \("
            if not any(re.match(pattern, line) for line in lines):
                missing.append(name)

    for name in missing:
        if args.json is not None:
            print(f"::error::no pass event for {name}")
        else:
            print(f"::error::no top-level PASS line for {name}")
    short = args.min_passes is not None and len(top_level) < args.min_passes
    if short:
        print(
            f"::error::{len(top_level)} top-level passes in {path}, "
            f"need {args.min_passes}"
        )
    return 1 if missing or short else 0


if __name__ == "__main__":
    sys.exit(main())
