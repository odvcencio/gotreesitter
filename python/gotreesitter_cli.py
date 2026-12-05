"""Run queries against several documents in a single native gotreesitter process."""

import json
import subprocess


def query_batch(executable, sources, *, language, query, timeout=None):
    """Return one query result per source string, in input order.

    Pass the path to the native gotreesitter executable. If a parse stops early,
    CalledProcessError carries the exit status and stderr.
    """
    if isinstance(sources, str):
        raise TypeError("sources must be an iterable of source strings")
    if not isinstance(language, str) or not language or not isinstance(query, str) or not query:
        raise TypeError("language and query must be non-empty strings")
    frames = []
    for source in sources:
        if not isinstance(source, str):
            raise TypeError("each source must be a string")
        frames.append(json.dumps(source) + "\n")
    completed = subprocess.run(
        [executable, "query", "-batch", "-batch-version", "1", "-l", language, "-q", query],
        input="".join(frames).encode("utf-8"),
        capture_output=True,
        check=True,
        timeout=timeout,
    )
    results = [json.loads(line) for line in completed.stdout.splitlines()]
    if len(results) != len(frames):
        raise RuntimeError("gotreesitter returned the wrong number of results")
    return results
