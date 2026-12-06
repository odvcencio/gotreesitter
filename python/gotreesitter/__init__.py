"""Pure-Go tree-sitter runtime (200+ languages) for Python."""

from .client import (
    Client,
    ServeError,
    executable_path,
    grep,
    highlight,
    languages,
    outline,
    parse,
    query,
    query_batch,
    tags,
)

__all__ = [
    "Client",
    "ServeError",
    "executable_path",
    "grep",
    "highlight",
    "languages",
    "outline",
    "parse",
    "query",
    "query_batch",
    "tags",
]
