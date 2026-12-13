package query_test

import (
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TestStrictPatternValidationAllowsExtraCommentChild asserts that a named
// extra token (Go's comment) is accepted as a child of any parent under
// strict pattern validation: extras can appear under any node, so
// (block (comment)) must not be reported impossible. A genuinely
// impossible pattern must still be rejected.
func TestStrictPatternValidationAllowsExtraCommentChild(t *testing.T) {
	lang := historicalDeadPatternLanguage(t, "go")

	q, err := gotreesitter.NewQueryWithOptions("(block (comment))", lang, gotreesitter.WithStrictPatternValidation())
	if err != nil {
		t.Fatalf("NewQueryWithOptions(strict) rejected (block (comment)): %v", err)
	}
	if q == nil {
		t.Fatal("NewQueryWithOptions(strict) returned nil query")
	}
	if issues := gotreesitter.ValidateQueryPatterns(lang, q); len(issues) != 0 {
		t.Fatalf("ValidateQueryPatterns((block (comment))) = %+v, want no issues", issues)
	}

	// A truly impossible pattern is still rejected under strict validation.
	jsLang := historicalDeadPatternLanguage(t, "javascript")
	dead := "(method_definition (identifier) @name) @definition.method"
	if _, err := gotreesitter.NewQueryWithOptions(dead, jsLang, gotreesitter.WithStrictPatternValidation()); err == nil {
		t.Fatalf("NewQueryWithOptions(strict) unexpectedly compiled impossible pattern %q", dead)
	} else if !strings.Contains(err.Error(), "identifier") || !strings.Contains(err.Error(), "method_definition") {
		t.Fatalf("strict error %q does not mention identifier under method_definition", err.Error())
	}
}
