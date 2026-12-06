"""Unit and integration tests for the Python gotreesitter package."""

from __future__ import annotations

import os
import sys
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


if __name__ == "__main__":
    unittest.main()
