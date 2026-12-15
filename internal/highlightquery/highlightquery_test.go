package highlightquery

import (
	"strings"
	"testing"
	"time"
)

func TestDropQueryPatternsUnterminatedElement(t *testing.T) {
	for _, q := range []string{
		``,
		`"abc`,
		`(a) "abc`,
		`"abc\`,
		`(foo "unterminated`,
		`(a (b) @x`,
		`((((`,
		`) ] "`,
		"(keep) @k\n\"open",
	} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("DropQueryPatterns(%q) panicked: %v", q, r)
				}
			}()
			_ = DropQueryPatterns(q, []string{"module_name"})
			_ = EndOfQueryPattern(q, 0)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("DropQueryPatterns(%q) did not finish", q)
		}
	}
	if got := DropQueryPatterns(`(a module_name) (b "x`, []string{"module_name"}); !strings.Contains(got, `(b "x`) {
		t.Errorf("kept pattern lost: %q", got)
	}
}

func TestDropQueryPatternsQuotedNodeAtEOF(t *testing.T) {
	for _, q := range []string{
		"[\n  \"keep\"\n  \"import\"",
		"[\n  \"keep\"\n  \"import\"  \t",
		"[\n  \"keep\"\n\"import\"",
	} {
		got := DropQueryPatterns(q, []string{`"import"`})
		if strings.Contains(got, `"import"`) {
			t.Errorf("DropQueryPatterns(%q) kept quoted node at EOF: %q", q, got)
		}
		if !strings.Contains(got, `"keep"`) {
			t.Errorf("DropQueryPatterns(%q) lost kept quoted node: %q", q, got)
		}
	}
	// The newline-terminated form must still be dropped.
	if got := DropQueryPatterns("[\n  \"keep\"\n  \"import\"\n]\n", []string{`"import"`}); strings.Contains(got, `"import"`) {
		t.Errorf("newline-terminated quoted node kept: %q", got)
	}
}

func TestDropQueryPatternsCommentMentionsDroppedNode(t *testing.T) {
	// A comment inside a pattern mentioning a dropped node must not
	// drop the pattern, and the comment itself stays in the output.
	q := "(foo ; module_name is gone\n  (bar)) @keep\n(type) @type\n"
	got := DropQueryPatterns(q, []string{"module_name"})
	for _, want := range []string{"(foo ; module_name is gone", "(bar)) @keep", "(type) @type"} {
		if !strings.Contains(got, want) {
			t.Errorf("DropQueryPatterns dropped pattern with comment mentioning dropped node, missing %q:\n%s", want, got)
		}
	}
	// A trailing comment after a pattern mentioning a dropped node
	// likewise keeps the pattern and the comment.
	q2 := "(identifier) @variable ; renamed from module_name\n(type) @type\n"
	got2 := DropQueryPatterns(q2, []string{"module_name"})
	for _, want := range []string{"(identifier) @variable", "; renamed from module_name", "(type) @type"} {
		if !strings.Contains(got2, want) {
			t.Errorf("DropQueryPatterns dropped pattern with trailing comment, missing %q:\n%s", want, got2)
		}
	}
	// A semicolon inside a double-quoted string is not a comment:
	// a real use of the dropped node after it must still drop.
	q3 := "(foo \"; not a comment\" module_name) @drop\n(keep) @keep\n"
	got3 := DropQueryPatterns(q3, []string{"module_name"})
	if strings.Contains(got3, "@drop") {
		t.Errorf("DropQueryPatterns kept pattern genuinely using dropped node after quoted semicolon:\n%s", got3)
	}
	if !strings.Contains(got3, "(keep) @keep") {
		t.Errorf("DropQueryPatterns lost unrelated pattern:\n%s", got3)
	}
	// An escaped quote inside a string does not end the string, so a
	// semicolon after it is still inside the string, not a comment.
	q4 := "(foo \"a\\\"; still string\" module_name) @drop\n(keep) @keep\n"
	got4 := DropQueryPatterns(q4, []string{"module_name"})
	if strings.Contains(got4, "@drop") {
		t.Errorf("DropQueryPatterns kept pattern genuinely using dropped node after escaped quote:\n%s", got4)
	}
	if !strings.Contains(got4, "(keep) @keep") {
		t.Errorf("DropQueryPatterns lost unrelated pattern:\n%s", got4)
	}
}
