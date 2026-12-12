package parse_test

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

func TestIssue660AnonymousCommaHasNoField(t *testing.T) {
	lang := grammars.PythonLanguage()
	cases := []string{
		"from a import b, c\n",
		"import a, b\n",
		"x[a, b]\n",
	}

	for _, source := range cases {
		t.Run(source, func(t *testing.T) {
			parser := gotreesitter.NewParser(lang)
			tree, err := parser.Parse([]byte(source))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			defer tree.Release()
			// Positive control: each case contains exactly one anonymous
			// comma, so the field check below cannot pass vacuously on a
			// parse that produced no comma at all.
			if got := assertAnonymousCommasUnfielded(t, tree.RootNode(), lang, []byte(source)); got != 1 {
				t.Fatalf("anonymous comma count = %d, want exactly 1: %s", got, tree.RootNode().SExpr(lang))
			}
		})
	}

	// Missing-comma control: the same walk over a comma-free source finds
	// none, so the positive count above is what distinguishes the cases.
	t.Run("missing_comma_control", func(t *testing.T) {
		source := "import a\n"
		tree, err := gotreesitter.NewParser(lang).Parse([]byte(source))
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		defer tree.Release()
		if got := assertAnonymousCommasUnfielded(t, tree.RootNode(), lang, []byte(source)); got != 0 {
			t.Fatalf("anonymous comma count = %d, want 0 for comma-free source", got)
		}
	})
}

func assertAnonymousCommasUnfielded(t *testing.T, parent *gotreesitter.Node, lang *gotreesitter.Language, source []byte) int {
	t.Helper()
	if parent == nil {
		return 0
	}
	commas := 0
	for i := 0; i < parent.ChildCount(); i++ {
		child := parent.Child(i)
		if child == nil {
			continue
		}
		if child.Text(source) == "," {
			commas++
			if parent.FieldNameForChild(i, lang) != "" {
				t.Fatalf("anonymous comma at [%d,%d) has field %q in parent %s: %s",
					child.StartByte(), child.EndByte(), parent.FieldNameForChild(i, lang), parent.Type(lang), parent.SExpr(lang))
			}
		}
		commas += assertAnonymousCommasUnfielded(t, child, lang, source)
	}
	return commas
}
