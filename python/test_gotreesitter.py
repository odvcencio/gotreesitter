"""Unit and integration tests for the Python gotreesitter package."""

from __future__ import annotations

import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

import gotreesitter
from gotreesitter import Client, ServeError


class TestGotreesitterPython(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.binary = os.environ.get("GOTREESITTER_BIN", "")
        if not cls.binary:
            raise unittest.SkipTest("Set GOTREESITTER_BIN to run Python integration tests")

    def test_persistent_client_lifecycle(self) -> None:
        with Client(executable=self.binary) as client:
            self.assertEqual(client.ping()["protocol_version"], 1)

            parsed = client.parse("package main\nfunc hi() {}\n", language="go", include_tree=True)
            self.assertFalse(parsed["has_error"])
            self.assertEqual(parsed["tree"]["type"], "source_file")

            q = client.query(
                "(function_declaration name: (identifier) @name)",
                language="go",
                sources=["package p\nfunc a() {}\n", "package p\nfunc b() {}\n"],
            )
            self.assertEqual(len(q["results"]), 2)
            self.assertEqual(q["results"][0][0]["captures"][0]["text"], "a")
            self.assertEqual(q["results"][1][0]["captures"][0]["text"], "b")

            rewritten = client.grep(
                "add($A, $B)",
                "package p\nfunc f(){ _ = add(1, 2) }\n",
                language="go",
                replacement="sum($A, $B)",
            )
            self.assertIn("sum(1, 2)", rewritten["output"])

            opened = client.open("doc1", "package p\nfunc first() {}\n", language="go")
            self.assertEqual(opened["version"], 1)
            m1 = client.query_document("doc1", "(function_declaration name: (identifier) @name)")
            self.assertEqual(m1["matches"][0]["captures"][0]["text"], "first")

            edited = client.edit("doc1", "package p\nfunc second() {}\n")
            self.assertEqual(edited["version"], 2)
            m2 = client.query_document("doc1", "(function_declaration name: (identifier) @name)")
            self.assertEqual(m2["matches"][0]["captures"][0]["text"], "second")

            client.close_document("doc1")
            with self.assertRaises(ServeError) as ctx:
                client.query_document("doc1", "(identifier) @x")
            self.assertEqual(ctx.exception.code, "document_not_found")

    def test_query_batch(self) -> None:
        results = gotreesitter.query_batch(
            ["fun first() = 1\n", "fun second() = 2\n"],
            language="kotlin",
            query="(function_declaration (simple_identifier) @name)",
            executable=self.binary,
        )
        self.assertEqual(len(results), 2)
        self.assertEqual(results[0][0]["captures"][0]["text"], "first")
        self.assertEqual(results[1][0]["captures"][0]["text"], "second")


class TestGotreesitterPythonUnit(unittest.TestCase):
    def _write_stub(self, tmpdir: str, body: str) -> Path:
        path = Path(tmpdir) / "stub.py"
        path.write_text(f"#!{sys.executable}\n{body}", encoding="utf-8")
        path.chmod(0o755)
        return path

    def test_large_stderr_does_not_deadlock(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            stub = self._write_stub(
                tmpdir,
                """
import json, sys
# Exceed typical 64 KiB OS pipe buffer before replying on stdout.
sys.stderr.write("E" * (160 * 1024))
sys.stderr.flush()
for line in sys.stdin:
    req = json.loads(line)
    if req.get("method") == "shutdown":
        sys.stdout.write(json.dumps({"id": req["id"], "ok": True, "result": {}}) + "\\n")
        sys.stdout.flush()
        break
    sys.stdout.write(json.dumps({"id": req["id"], "ok": True, "result": {"protocol_version": 1}}) + "\\n")
    sys.stdout.flush()
""",
            )
            with Client(executable=stub) as client:
                self.assertEqual(client.ping()["protocol_version"], 1)

    def test_mismatched_response_id_resets_worker(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            marker = Path(tmpdir) / "calls.txt"
            stub = self._write_stub(
                tmpdir,
                f"""
import json, sys
from pathlib import Path
marker = Path({str(marker)!r})
count = len(marker.read_text().splitlines()) if marker.exists() else 0
marker.write_text(("x\\n") * (count + 1))
line = sys.stdin.readline()
req = json.loads(line)
if count == 0:
    sys.stdout.write(json.dumps({{"id": 999, "ok": True, "result": {{"protocol_version": 1}}}}) + "\\n")
    sys.stdout.flush()
    sys.stdin.readline()
else:
    sys.stdout.write(json.dumps({{"id": req["id"], "ok": True, "result": {{"protocol_version": 1}}}}) + "\\n")
    sys.stdout.flush()
""",
            )
            with Client(executable=stub) as client:
                with self.assertRaises(RuntimeError) as ctx:
                    client.ping()
                self.assertIn("protocol mismatch", str(ctx.exception))
                self.assertIsNone(client._proc)
                # Next request spawns a fresh worker instead of reusing the desynced one.
                self.assertEqual(client.ping()["protocol_version"], 1)

    def test_invalid_json_resets_worker(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            marker = Path(tmpdir) / "calls.txt"
            stub = self._write_stub(
                tmpdir,
                f"""
import json, sys
from pathlib import Path
marker = Path({str(marker)!r})
count = len(marker.read_text().splitlines()) if marker.exists() else 0
marker.write_text(("x\\n") * (count + 1))
line = sys.stdin.readline()
req = json.loads(line)
if count == 0:
    sys.stdout.write("not-json\\n")
    sys.stdout.flush()
else:
    sys.stdout.write(json.dumps({{"id": req["id"], "ok": True, "result": {{"protocol_version": 1}}}}) + "\\n")
    sys.stdout.flush()
""",
            )
            with Client(executable=stub) as client:
                with self.assertRaises(ValueError):
                    client.ping()
                self.assertIsNone(client._proc)
                self.assertEqual(client.ping()["protocol_version"], 1)

    def test_unexpected_exit_surfaces_stderr(self) -> None:
        with tempfile.TemporaryDirectory() as tmpdir:
            stub = self._write_stub(
                tmpdir,
                """
import sys
sys.stderr.write("boom diagnostic line\\n")
sys.stderr.flush()
sys.exit(2)
""",
            )
            with Client(executable=stub) as client:
                with self.assertRaises(RuntimeError) as ctx:
                    client.ping()
                self.assertIn("boom diagnostic line", str(ctx.exception))

    def test_broken_pipe_write_resets_worker_and_surfaces_stderr(self) -> None:
        from unittest import mock

        with tempfile.TemporaryDirectory() as tmpdir:
            stub = self._write_stub(
                tmpdir,
                """
import sys
sys.stderr.write("write failure diagnostic\\n")
sys.stderr.flush()
sys.exit(3)
""",
            )
            with Client(executable=stub) as client:
                proc = client._ensure_started()
                proc.wait(timeout=2.0)
                with mock.patch.object(client, "_ensure_started", return_value=proc):
                    with self.assertRaises(RuntimeError) as ctx:
                        client.ping()
                self.assertIsNone(client._proc)
                self.assertIn("write failure diagnostic", str(ctx.exception))


if __name__ == "__main__":
    unittest.main()
