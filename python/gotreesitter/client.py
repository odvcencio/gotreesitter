"""Typed client for the gotreesitter CLI and persistent serve worker."""

from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import threading
from pathlib import Path
from typing import Any, Iterable, Optional, Sequence

_MAX_STDERR_BYTES = 64 * 1024


class ServeError(RuntimeError):
    """Structured error returned by `gotreesitter serve`."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(message or code)
        self.code = code
        self.message = message


def executable_path(explicit: Optional[os.PathLike[str] | str] = None) -> str:
    """Resolve the gotreesitter native executable path.

    Resolution order:
    1. Explicit argument
    2. GOTREESITTER_BIN environment variable
    3. Binary bundled inside the installed gotreesitter wheel
    4. `gotreesitter` on PATH
    """
    if explicit:
        return os.fspath(explicit)
    env_bin = os.environ.get("GOTREESITTER_BIN")
    if env_bin:
        return env_bin
    exe_name = "gotreesitter.exe" if sys.platform == "win32" else "gotreesitter"
    bundled = Path(__file__).resolve().parent / "bin" / exe_name
    if bundled.is_file():
        return str(bundled)
    found = shutil.which(exe_name)
    if found:
        return found
    raise FileNotFoundError(
        "gotreesitter executable not found; install a platform wheel, put gotreesitter on PATH, "
        "or set GOTREESITTER_BIN"
    )


class Client:
    """Persistent client backed by a warm `gotreesitter serve` process.

    Use as a context manager (`with Client() as client:`) to ensure the
    underlying worker shuts down cleanly.
    """

    def __init__(self, executable: Optional[os.PathLike[str] | str] = None) -> None:
        self._executable = executable
        self._proc: Optional[subprocess.Popen[bytes]] = None
        self._next_id = 1
        self._closed = False
        self._stderr_chunks: list[bytes] = []
        self._stderr_bytes = 0
        self._stderr_lock = threading.Lock()
        self._stderr_thread: Optional[threading.Thread] = None

    def _drain_stderr(self, proc: subprocess.Popen[bytes]) -> None:
        pipe = proc.stderr
        if pipe is None:
            return
        try:
            while True:
                chunk = pipe.read(4096)
                if not chunk:
                    break
                with self._stderr_lock:
                    if self._stderr_bytes < _MAX_STDERR_BYTES:
                        remaining = _MAX_STDERR_BYTES - self._stderr_bytes
                        piece = chunk[:remaining]
                        self._stderr_chunks.append(piece)
                        self._stderr_bytes += len(piece)
        except (ValueError, OSError):
            pass

    def _collected_stderr(self) -> str:
        with self._stderr_lock:
            return b"".join(self._stderr_chunks).decode("utf-8", errors="replace").strip()

    def __enter__(self) -> "Client":
        self._ensure_started()
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        self.close()

    def _ensure_started(self) -> subprocess.Popen[bytes]:
        if self._closed:
            raise RuntimeError("gotreesitter Client is closed")
        if self._proc is None or self._proc.poll() is not None:
            if self._proc is not None:
                self._reset_proc()
            if self._stderr_thread is not None and self._stderr_thread.is_alive():
                self._stderr_thread.join(timeout=0.5)
            with self._stderr_lock:
                self._stderr_chunks = []
                self._stderr_bytes = 0
            bin_path = executable_path(self._executable)
            proc = subprocess.Popen(
                [bin_path, "serve", "-protocol-version", "1"],
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
            )
            self._proc = proc
            t = threading.Thread(target=self._drain_stderr, args=(proc,), daemon=True)
            t.start()
            self._stderr_thread = t
        return self._proc

    def _reset_proc(self) -> None:
        proc = self._proc
        self._proc = None
        stderr_thread = self._stderr_thread
        self._stderr_thread = None
        if proc is None:
            return
        try:
            if proc.poll() is None:
                proc.terminate()
                try:
                    proc.wait(timeout=0.5)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()
        except OSError:
            pass
        finally:
            for stream in (proc.stdin, proc.stdout, proc.stderr):
                if stream is not None:
                    try:
                        stream.close()
                    except OSError:
                        pass
            if stderr_thread is not None and stderr_thread.is_alive():
                stderr_thread.join(timeout=0.5)

    def request(self, method: str, params: Optional[dict[str, Any]] = None) -> Any:
        proc = self._ensure_started()
        assert proc.stdin is not None and proc.stdout is not None
        req_id = self._next_id
        self._next_id += 1
        envelope: dict[str, Any] = {"id": req_id, "method": method}
        if params is not None:
            envelope["params"] = params
        line = (json.dumps(envelope, separators=(",", ":")) + "\n").encode("utf-8")
        try:
            proc.stdin.write(line)
            proc.stdin.flush()
        except OSError as exc:
            stderr_thread = self._stderr_thread
            if stderr_thread is not None:
                stderr_thread.join(timeout=1.0)
            stderr = self._collected_stderr()
            self._reset_proc()
            raise RuntimeError(stderr or f"gotreesitter serve write failed: {exc}") from exc
        raw = proc.stdout.readline()
        if not raw:
            rc = proc.wait()
            stderr_thread = self._stderr_thread
            if stderr_thread is not None:
                stderr_thread.join(timeout=1.0)
            stderr = self._collected_stderr()
            self._reset_proc()
            raise RuntimeError(stderr or f"gotreesitter serve exited unexpectedly (code {rc})")
        try:
            msg = json.loads(raw)
        except ValueError:
            self._reset_proc()
            raise
        if not isinstance(msg, dict) or msg.get("id") != req_id:
            got_id = msg.get("id") if isinstance(msg, dict) else type(msg).__name__
            self._reset_proc()
            raise RuntimeError(
                f"gotreesitter serve protocol mismatch: expected id {req_id}, got {got_id!r}"
            )
        if msg.get("ok"):
            return msg.get("result")
        err = msg.get("error") or {}
        raise ServeError(err.get("code", "internal_error"), err.get("message", "gotreesitter serve error"))

    def ping(self) -> dict[str, Any]:
        return self.request("ping")

    def languages(self) -> list[dict[str, Any]]:
        return self.request("languages")["languages"]

    def load_blob(
        self,
        name: str,
        *,
        path: Optional[str] = None,
        blob_base64: Optional[str] = None,
        highlight_query: str = "",
        tags_query: str = "",
    ) -> dict[str, Any]:
        params: dict[str, Any] = {"name": name}
        if path is not None:
            params["path"] = path
        if blob_base64 is not None:
            params["blob_base64"] = blob_base64
        if highlight_query:
            params["highlight_query"] = highlight_query
        if tags_query:
            params["tags_query"] = tags_query
        return self.request("load_blob", params)

    def parse(
        self,
        source: str,
        *,
        language: str = "",
        file: str = "",
        include_tree: bool = False,
        max_nodes: int = 0,
    ) -> dict[str, Any]:
        params: dict[str, Any] = {"source": source, "include_tree": include_tree}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        if max_nodes > 0:
            params["max_nodes"] = max_nodes
        return self.request("parse", params)

    def query(
        self,
        pattern: str,
        *,
        language: str = "",
        file: str = "",
        source: Optional[str] = None,
        sources: Optional[Sequence[str]] = None,
    ) -> dict[str, Any]:
        params: dict[str, Any] = {"query": pattern}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        if source is not None:
            params["source"] = source
        if sources is not None:
            params["sources"] = list(sources)
        return self.request("query", params)

    def highlight(self, source: str, *, language: str = "", file: str = "") -> list[dict[str, Any]]:
        params: dict[str, Any] = {"source": source}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        return self.request("highlight", params).get("ranges") or []

    def tags(self, source: str, *, language: str = "", file: str = "") -> list[dict[str, Any]]:
        params: dict[str, Any] = {"source": source}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        return self.request("tags", params).get("tags") or []

    def outline(self, source: str, *, language: str = "", file: str = "") -> dict[str, Any]:
        params: dict[str, Any] = {"source": source}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        return self.request("outline", params)

    def grep(
        self,
        pattern: str,
        source: str,
        *,
        language: str = "",
        file: str = "",
        replacement: Optional[str] = None,
    ) -> dict[str, Any]:
        params: dict[str, Any] = {"pattern": pattern, "source": source}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        if replacement is not None:
            params["replacement"] = replacement
        return self.request("grep", params)

    def open(self, doc_id: str, source: str, *, language: str = "", file: str = "") -> dict[str, Any]:
        params: dict[str, Any] = {"id": doc_id, "source": source}
        if language:
            params["language"] = language
        if file:
            params["file"] = file
        return self.request("open", params)

    def edit(self, doc_id: str, source: str) -> dict[str, Any]:
        return self.request("edit", {"id": doc_id, "source": source})

    def query_document(self, doc_id: str, pattern: str) -> dict[str, Any]:
        return self.request("query_document", {"id": doc_id, "query": pattern})

    def close_document(self, doc_id: str) -> dict[str, Any]:
        return self.request("close", {"id": doc_id})

    def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        proc = self._proc
        self._proc = None
        stderr_thread = self._stderr_thread
        self._stderr_thread = None
        if proc is None:
            return
        try:
            if proc.poll() is None and proc.stdin is not None:
                proc.stdin.write(b'{"id":0,"method":"shutdown"}\n')
                proc.stdin.flush()
                proc.stdin.close()
                proc.wait(timeout=5)
        except Exception:
            proc.kill()
            proc.wait()
        finally:
            if proc.stdin is not None:
                try:
                    proc.stdin.close()
                except OSError:
                    pass
            if stderr_thread is not None and stderr_thread.is_alive():
                stderr_thread.join(timeout=1.0)
            if proc.stdout is not None:
                proc.stdout.close()
            if proc.stderr is not None:
                proc.stderr.close()


def query_batch(
    sources: Iterable[str],
    *,
    language: str,
    query: str,
    executable: Optional[os.PathLike[str] | str] = None,
    timeout: Optional[float] = None,
) -> list[Any]:
    """Run one query across multiple documents in a single native process (batch protocol v1)."""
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
        [executable_path(executable), "query", "-batch", "-batch-version", "1", "-l", language, "-q", query],
        input="".join(frames).encode("utf-8"),
        capture_output=True,
        check=True,
        timeout=timeout,
    )
    results = [json.loads(line) for line in completed.stdout.splitlines()]
    if len(results) != len(frames):
        raise RuntimeError("gotreesitter returned the wrong number of results")
    return results


def parse(source: str, *, language: str = "", file: str = "", include_tree: bool = False, max_nodes: int = 0, executable: Optional[os.PathLike[str] | str] = None) -> dict[str, Any]:
    with Client(executable=executable) as client:
        return client.parse(source, language=language, file=file, include_tree=include_tree, max_nodes=max_nodes)


def query(pattern: str, *, language: str = "", file: str = "", source: Optional[str] = None, sources: Optional[Sequence[str]] = None, executable: Optional[os.PathLike[str] | str] = None) -> dict[str, Any]:
    with Client(executable=executable) as client:
        return client.query(pattern, language=language, file=file, source=source, sources=sources)


def highlight(source: str, *, language: str = "", file: str = "", executable: Optional[os.PathLike[str] | str] = None) -> list[dict[str, Any]]:
    with Client(executable=executable) as client:
        return client.highlight(source, language=language, file=file)


def tags(source: str, *, language: str = "", file: str = "", executable: Optional[os.PathLike[str] | str] = None) -> list[dict[str, Any]]:
    with Client(executable=executable) as client:
        return client.tags(source, language=language, file=file)


def outline(source: str, *, language: str = "", file: str = "", executable: Optional[os.PathLike[str] | str] = None) -> dict[str, Any]:
    with Client(executable=executable) as client:
        return client.outline(source, language=language, file=file)


def grep(pattern: str, source: str, *, language: str = "", file: str = "", replacement: Optional[str] = None, executable: Optional[os.PathLike[str] | str] = None) -> dict[str, Any]:
    with Client(executable=executable) as client:
        return client.grep(pattern, source, language=language, file=file, replacement=replacement)


def languages(*, executable: Optional[os.PathLike[str] | str] = None) -> list[dict[str, Any]]:
    with Client(executable=executable) as client:
        return client.languages()
