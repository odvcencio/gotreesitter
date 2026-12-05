# Query from Python

Place `gotreesitter_cli.py` beside your script and pass the path to a native
gotreesitter executable with [batch query protocol v1](../npm/batch-protocol.md)
support. The wrapper uses the Python standard library.

```py
from gotreesitter_cli import query_batch

results = query_batch(
    "/absolute/path/to/gotreesitter",
    ["fun first() = 1\n", "fun second() = 2\n"],
    language="kotlin",
    query="(function_declaration (simple_identifier) @name)",
)
```

Use the `.exe` path on Windows. The results are in input order and have the
same structure as `gotreesitter query -json`. If the query fails or a parse
stops early, `subprocess.CalledProcessError` carries the exit code and stderr.
