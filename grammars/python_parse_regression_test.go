package grammars

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestPythonComparisonOperatorFieldStaysOnOperatorToken(t *testing.T) {
	lang := PythonLanguage()
	parser := gotreesitter.NewParser(lang)

	src := []byte("if left != right:\n    pass\n")
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	if root.HasError() {
		t.Fatalf("expected error-free Python parse tree, got %s", root.SExpr(lang))
	}

	var cmp *gotreesitter.Node
	gotreesitter.Walk(root, func(node *gotreesitter.Node, depth int) gotreesitter.WalkAction {
		if node.IsNamed() && node.Type(lang) == "comparison_operator" {
			cmp = node
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if cmp == nil {
		t.Fatal("expected to find comparison_operator in Python parse tree")
	}

	operator := cmp.ChildByFieldName("operators", lang)
	if operator == nil {
		t.Fatal("comparison_operator missing operators field")
	}
	if got, want := operator.Text(src), "!="; got != want {
		t.Fatalf("operators field text = %q, want %q", got, want)
	}

	for i := 0; i < cmp.ChildCount(); i++ {
		child := cmp.Child(i)
		if child == nil || child == operator {
			continue
		}
		if got := cmp.FieldNameForChild(i, lang); got == "operators" {
			t.Fatalf("child %d (%s %q) unexpectedly has operators field", i, child.Type(lang), child.Text(src))
		}
	}
}

// Regression test for https://github.com/odvcencio/gotreesitter/issues/53
//
// An f-string in a decorator (e.g. @create_span(f"{__file__}.func")) causes
// the scanner's insideInterpolatedString flag to become stale after checkpoint
// restore, blocking all subsequent DEDENT tokens. This prevents the parser
// from forming try_statement nodes — the try body can never be closed.
//
// The test below reproduces the exact real-world pattern: an f-string
// decorator, a multi-line bracketed call inside a try body, a blank line,
// and then an except clause.
func TestPythonFStringDecoratorTryExceptBlankLine(t *testing.T) {
	src := []byte(`from datetime import datetime

AMPLITUDE_ASSET = "controller"
BRAZE_EVENT = "HH_SUBMITTED"

CONST_A = "a"
CONST_B = "b"
CONST_C = "c"


@create_span(f"{__file__}.report_status")
def report_status(
    *,
    virta_id: str,
    completed_on: datetime | None,
    status: str,
) -> None:
    """Report the status of the health history form."""
    amplitude_logger.log(
        virta_id,
        CONST_A if completed_on else CONST_B,
        {"asset": AMPLITUDE_ASSET},
    )

    if completed_on:
        try:
            BrazeClient(request_timeout=5).update_user(
                external_id=virta_id,
                attributes={
                    "is_labs_required": status
                    == "REQUIRED"
                },
                events=[
                    {
                        "name": BRAZE_EVENT,
                        "time": completed_on,
                    }
                ],
            )

        except Exception as e:
            send_to_sentry(e)
`)

	lang := PythonLanguage()
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	if root.HasError() {
		t.Fatalf("expected error-free parse tree, got %s", root.SExpr(lang))
	}

	// Verify try_statement with except_clause.
	var tryStmt *gotreesitter.Node
	gotreesitter.Walk(root, func(node *gotreesitter.Node, depth int) gotreesitter.WalkAction {
		if node.IsNamed() && node.Type(lang) == "try_statement" {
			tryStmt = node
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if tryStmt == nil {
		t.Fatalf("expected try_statement in tree, got %s", root.SExpr(lang))
	}
	var exceptClause *gotreesitter.Node
	for i := 0; i < tryStmt.NamedChildCount(); i++ {
		child := tryStmt.NamedChild(i)
		if child != nil && child.Type(lang) == "except_clause" {
			exceptClause = child
		}
	}
	if exceptClause == nil {
		t.Fatalf("expected except_clause in try_statement, got %s", tryStmt.SExpr(lang))
	}
}

func TestPythonUnderscoreAssignmentDoesNotTerminateModule(t *testing.T) {
	src := []byte(`import os
import sys

_ = os
_ = sys


def main():
    import boto3

    _ = boto3
`)

	lang := PythonLanguage()
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("parse returned nil root")
	}
	if got, want := root.EndByte(), uint32(len(src)); got != want {
		t.Fatalf("root end byte = %d, want %d: %s", got, want, root.SExpr(lang))
	}
	if tree.ParseRuntime().Truncated {
		t.Fatalf("parse runtime reports truncation: %s", tree.ParseRuntime().Summary())
	}
	if root.HasError() {
		t.Fatalf("expected error-free Python parse tree, got %s", root.SExpr(lang))
	}

	var foundFunction, foundBoto3 bool
	gotreesitter.Walk(root, func(node *gotreesitter.Node, depth int) gotreesitter.WalkAction {
		if node.IsNamed() && node.Type(lang) == "function_definition" {
			foundFunction = true
		}
		if node.IsNamed() && node.Type(lang) == "dotted_name" && node.Text(src) == "boto3" {
			foundBoto3 = true
		}
		if foundFunction && foundBoto3 {
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if !foundFunction {
		t.Fatalf("expected function_definition in tree, got %s", root.SExpr(lang))
	}
	if !foundBoto3 {
		t.Fatalf("expected nested boto3 import in tree, got %s", root.SExpr(lang))
	}
}

func TestParseFilePythonNestedMethodDedentsReturnToModule(t *testing.T) {
	src := []byte("import unittest\n\nclass GrammarTests(unittest.TestCase):\n    def test_case(self):\n        keywords = (1,)\n        cases = (2,)\n        for keyword in (1,):\n            for case in (2,):\n                pass\n\nif __name__ == '__main__':\n    unittest.main()\n")

	bt, err := ParseFile("script.py", src)
	if err != nil {
		t.Fatalf("ParseFile error: %v", err)
	}
	defer bt.Release()

	lang := PythonLanguage()
	root := bt.RootNode()
	if root == nil {
		t.Fatal("ParseFile returned nil root for Python nested-loop source")
	}
	if root.HasError() {
		t.Fatalf("expected error-free Python parse tree, got %s", root.SExpr(lang))
	}

	if got, want := root.NamedChildCount(), 3; got != want {
		t.Fatalf("root named child count = %d, want %d: %s", got, want, root.SExpr(lang))
	}
	if got, want := root.NamedChild(0).Type(lang), "import_statement"; got != want {
		t.Fatalf("root named child 0 type = %q, want %q", got, want)
	}
	if got, want := root.NamedChild(1).Type(lang), "class_definition"; got != want {
		t.Fatalf("root named child 1 type = %q, want %q", got, want)
	}
	if got, want := root.NamedChild(2).Type(lang), "if_statement"; got != want {
		t.Fatalf("root named child 2 type = %q, want %q", got, want)
	}
}
