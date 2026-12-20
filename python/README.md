# gotreesitter for Python

Pure-Go tree-sitter runtime (200+ permissive languages) packaged for Python as
platform-tagged binary wheels (`py3-none-<platform>`). Zero C compiler, zero
CPython ABI version coupling — works on Python 3.8+, PyPy, free-threaded
builds, Linux (glibc & musl), macOS (Apple Silicon & Intel), and Windows
(x64 & ARM64).

## Install

```sh
pip install gotreesitter
# or run the CLI directly with uvx:
uvx gotreesitter outline main.go
```

The wheels are not published to PyPI yet. Until they are, build them with
`python3 python/pack_wheels.py 1.0.0-rc.3 python/dist/1.0.0rc3 --local`
(below) and install the wheel for your platform from that directory, for
example `pip install python/dist/1.0.0rc3/gotreesitter-1.0.0rc3-py3-none-<platform>.whl`
with `<platform>` replaced by your platform tag.

## Quick start (persistent worker)

`Client` keeps one warm `gotreesitter serve` process alive across calls,
caching decoded grammars, parsers, and compiled queries in memory:

```python
from gotreesitter import Client

with Client() as ts:
    tree = ts.parse("package main\nfunc hello() {}\n", language="go", include_tree=True)
    matches = ts.query(
        "(function_declaration name: (identifier) @name)",
        language="go",
        source="package main\nfunc hello() {}\n",
    )
    outline = ts.outline("package main\nfunc hello() {}\n", language="go")

    # Stateful incremental editing:
    ts.open("main.go", "package main\nfunc first() {}\n", language="go")
    ts.edit("main.go", "package main\nfunc second() {}\n")
    doc_matches = ts.query_document("main.go", "(function_declaration name: (identifier) @name)")
    ts.close_document("main.go")
```

For single-shot batch queries using batch protocol v1, `query_batch(..., timeout=...)` is also
exported (and `python/gotreesitter_cli.py` remains available for standalone
stdlib-only use). `parse(..., max_nodes=...)` caps the serialized tree node count
returned by `serve` (and one-shot `gotreesitter.parse`). On invalid JSON or a
mismatched response `id`, `Client.request` terminates and resets the worker so
subsequent calls start cleanly on a fresh process.

## Build platform wheels locally

```sh
python3 python/pack_wheels.py 1.0.0-rc.3 python/dist/1.0.0rc3 --local
```

This cross-compiles all 6 `CGO_ENABLED=0` Go binaries with
`-tags gotreesitter_no_copyleft`. The tag removes Caddy, disassembly, jq, and
Nim from the registry and drops their scanners, but their compiled tables
stay in the binary; see [licensing](../docs/licensing.md). It packs all 8
platform wheels (`manylinux2014` & `musllinux_1_1` x64/arm64,
`macosx` arm64/x64, `win` amd64/arm64) plus `SHA256SUMS` using only the Python
standard library. Pass `--targets manylinux_x64` to build a single target.
