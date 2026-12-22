package grammarruntime

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestGraphQLParseBlockStringEscapedTripleQuote(t *testing.T) {
	lang := GraphqlLanguage()
	parser := gotreesitter.NewParser(lang)
	src := []byte("fragment frag on Friend {\n  foo(obj: { block: \"\"\"\n    block string uses \\\"\"\"\n    \"\"\" })\n}\n")

	tree, err := parser.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if tree == nil || tree.RootNode() == nil {
		t.Fatal("parse returned nil root")
	}
	defer tree.Release()

	root := tree.RootNode()
	if root.Type(lang) != "source_file" {
		t.Fatalf("root type = %q, want source_file; tree: %s", root.Type(lang), root.SExpr(lang))
	}
	if !root.HasError() {
		t.Fatalf("expected localized C-oracle recovery error, got clean tree: %s", root.SExpr(lang))
	}
	if root.ChildCount() != 1 || root.Child(0).Type(lang) != "document" {
		t.Fatalf("expected recovered document definition, got: %s", root.SExpr(lang))
	}
	doc := root.Child(0)
	if doc.ChildCount() != 1 || doc.Child(0).Type(lang) != "definition" {
		t.Fatalf("expected recovered document definition, got: %s", root.SExpr(lang))
	}
}
