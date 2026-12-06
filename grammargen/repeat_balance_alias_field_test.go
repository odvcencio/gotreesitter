package grammargen

import (
	"fmt"
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func assertCSTIntegrity(t *testing.T, n *gotreesitter.Node, lang *gotreesitter.Language) {
	t.Helper()
	if n == nil {
		t.Fatal("nil CST node")
	}
	prevEnd := n.StartByte()
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c == nil {
			t.Fatalf("%s[%d:%d] has nil Child(%d/%d)", n.Type(lang), n.StartByte(), n.EndByte(), i, n.ChildCount())
		}
		if c.StartByte() < prevEnd || c.EndByte() < c.StartByte() || c.StartByte() < n.StartByte() || c.EndByte() > n.EndByte() {
			t.Fatalf("%s[%d:%d] has out-of-order Child(%d)=%s[%d:%d] (prevEnd=%d)",
				n.Type(lang), n.StartByte(), n.EndByte(), i, c.Type(lang), c.StartByte(), c.EndByte(), prevEnd)
		}
		prevEnd = c.EndByte()
		assertCSTIntegrity(t, c, lang)
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		if n.NamedChild(i) == nil {
			t.Fatalf("%s[%d:%d] has nil NamedChild(%d/%d)", n.Type(lang), n.StartByte(), n.EndByte(), i, n.NamedChildCount())
		}
	}
}

func TestRepeatBalancePreservesAliasesAndFields(t *testing.T) {
	t.Run("alias_in_repeat", func(t *testing.T) {
		g := NewGrammar("repeat_alias")
		g.Extras = []*Rule{Pat(`\s+`)}
		g.Define("program", Seq(
			Alias(Sym("identifier"), "field_identifier", true),
			Repeat(Seq(Str(","), Alias(Sym("identifier"), "field_identifier", true))),
		))
		g.Define("identifier", Pat(`[a-zA-Z_][a-zA-Z0-9_]*`))

		lang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage: %v", err)
		}
		src := []byte("a, b, c, d, e, f, g, h")
		tree, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		defer tree.Release()

		root := tree.RootNode()
		if root.HasError() {
			t.Fatalf("unexpected parse error: %s", root.SExpr(lang))
		}
		assertCSTIntegrity(t, root, lang)
		if got, want := root.NamedChildCount(), 8; got != want {
			t.Fatalf("NamedChildCount = %d, want %d\n%s", got, want, root.SExpr(lang))
		}
		for i := 0; i < 8; i++ {
			c := root.NamedChild(i)
			if got := c.Type(lang); got != "field_identifier" {
				t.Fatalf("NamedChild(%d).Type = %q, want field_identifier\n%s", i, got, root.SExpr(lang))
			}
			if c.ChildCount() != 0 {
				t.Fatalf("NamedChild(%d) is not a leaf (ChildCount=%d)\n%s", i, c.ChildCount(), root.SExpr(lang))
			}
		}
	})

	t.Run("field_in_repeat", func(t *testing.T) {
		g := NewGrammar("repeat_field")
		g.Extras = []*Rule{Pat(`\s+`)}
		// Use non-alphabetical first-appearance order ("zeta" before "alpha")
		// to verify FieldMapEntries stays sorted by FieldID, not FieldName.
		g.Define("program", Repeat1(Seq(
			Field("zeta", Sym("identifier")),
			Str(":"),
			Field("alpha", Sym("identifier")),
		)))
		g.Define("identifier", Pat(`[a-zA-Z_][a-zA-Z0-9_]*`))

		lang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage: %v", err)
		}
		src := []byte("k1:v1 k2:v2 k3:v3 k4:v4 k5:v5 k6:v6 k7:v7 k8:v8")
		tree, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		defer tree.Release()

		root := tree.RootNode()
		if root.HasError() {
			t.Fatalf("unexpected parse error: %s", root.SExpr(lang))
		}
		assertCSTIntegrity(t, root, lang)
		if got, want := root.ChildCount(), 24; got != want {
			t.Fatalf("ChildCount = %d, want %d\n%s", got, want, root.SExpr(lang))
		}
		for i := 0; i < 8; i++ {
			if got := root.FieldNameForChild(3*i, lang); got != "zeta" {
				t.Fatalf("child[%d] field = %q, want zeta", 3*i, got)
			}
			if got := root.FieldNameForChild(3*i+1, lang); got != "" {
				t.Fatalf("child[%d] (:) field = %q, want empty", 3*i+1, got)
			}
			if got := root.FieldNameForChild(3*i+2, lang); got != "alpha" {
				t.Fatalf("child[%d] field = %q, want alpha", 3*i+2, got)
			}
		}
		if got := root.ChildByFieldName("zeta", lang); got == nil || got.Text(src) != "k1" {
			t.Fatalf("ChildByFieldName(zeta) = %v, want k1", got)
		}
		if got := root.ChildByFieldName("alpha", lang); got == nil || got.Text(src) != "v1" {
			t.Fatalf("ChildByFieldName(alpha) = %v, want v1", got)
		}
		q, err := gotreesitter.NewQuery(`(program zeta: (identifier) @k)`, lang)
		if err != nil {
			t.Fatalf("NewQuery(zeta): %v", err)
		}
		if got := len(q.Execute(tree)); got != 8 {
			t.Fatalf("query zeta matches = %d, want 8", got)
		}
		qv, err := gotreesitter.NewQuery(`(program alpha: (identifier) @v)`, lang)
		if err != nil {
			t.Fatalf("NewQuery(alpha): %v", err)
		}
		if got := len(qv.Execute(tree)); got != 8 {
			t.Fatalf("query alpha matches = %d, want 8", got)
		}
	})

	t.Run("top_level_hidden_repeat1_alias", func(t *testing.T) {
		g := NewGrammar("top_level_hidden_repeat1")
		g.Define("program", Seq(Str("("), Sym("_items"), Str(")")))
		g.Define("_items", Repeat1(Seq(Str(","), Alias(Sym("identifier"), "item_name", true))))
		g.Define("identifier", Pat(`[a-zA-Z_][a-zA-Z0-9_]*`))

		lang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage: %v", err)
		}
		src := []byte("(,a,b,c,d,e,f,g,h,i,j)")
		tree, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		defer tree.Release()

		root := tree.RootNode()
		if root.HasError() {
			t.Fatalf("unexpected parse error: %s", root.SExpr(lang))
		}
		assertCSTIntegrity(t, root, lang)
		if got, want := root.NamedChildCount(), 10; got != want {
			t.Fatalf("NamedChildCount = %d, want %d\n%s", got, want, root.SExpr(lang))
		}
		for i := 0; i < 10; i++ {
			c := root.NamedChild(i)
			if got := c.Type(lang); got != "item_name" {
				t.Fatalf("NamedChild(%d).Type = %q, want item_name\n%s", i, got, root.SExpr(lang))
			}
			if c.ChildCount() != 0 {
				t.Fatalf("NamedChild(%d) is not a leaf (ChildCount=%d)\n%s", i, c.ChildCount(), root.SExpr(lang))
			}
		}
	})

	t.Run("hidden_helper_inlined_into_repeat", func(t *testing.T) {
		g := NewGrammar("hidden_helper_repeat")
		g.Define("program", Seq(
			Sym("identifier"),
			Repeat(Sym("_entry")),
		))
		g.Define("_entry", Choice(
			Seq(Str(","), Field("elem", Alias(Sym("identifier"), "elem_name", true))),
			Seq(Str(";"), Field("elem", Alias(Sym("identifier"), "elem_name", true))),
		))
		g.Define("identifier", Pat(`[a-zA-Z_][a-zA-Z0-9_]*`))

		lang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage: %v", err)
		}
		src := []byte("head,a,b;c,d;e,f,g,h,i,j")
		tree, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		defer tree.Release()

		root := tree.RootNode()
		if root.HasError() {
			t.Fatalf("unexpected parse error: %s", root.SExpr(lang))
		}
		assertCSTIntegrity(t, root, lang)
		if got, want := root.NamedChildCount(), 11; got != want {
			t.Fatalf("NamedChildCount = %d, want %d\n%s", got, want, root.SExpr(lang))
		}
		elemFields := 0
		for i := 0; i < root.ChildCount(); i++ {
			if root.FieldNameForChild(i, lang) == "elem" {
				if got := root.Child(i).Type(lang); got != "elem_name" {
					t.Fatalf("Child(%d).Type = %q, want elem_name", i, got)
				}
				elemFields++
			}
		}
		if elemFields != 10 {
			t.Fatalf("elem field count = %d, want 10\n%s", elemFields, root.SExpr(lang))
		}
	})

	t.Run("go_grammar_multi_field_struct", func(t *testing.T) {
		lang, err := GenerateLanguage(GoGrammar())
		if err != nil {
			t.Fatalf("GenerateLanguage(GoGrammar): %v", err)
		}
		src := []byte("package p; type T struct{ DriftX, DriftZ, BellX, BellZ, StarX, StarZ float64 };")
		tree, err := gotreesitter.NewParser(lang).Parse(src)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		defer tree.Release()

		root := tree.RootNode()
		if root.HasError() {
			t.Fatalf("unexpected parse error: %s", root.SExpr(lang))
		}
		assertCSTIntegrity(t, root, lang)

		var fd *gotreesitter.Node
		var find func(*gotreesitter.Node)
		find = func(n *gotreesitter.Node) {
			if n == nil || fd != nil {
				return
			}
			if n.Type(lang) == "field_declaration" {
				fd = n
				return
			}
			for i := 0; i < n.ChildCount(); i++ {
				find(n.Child(i))
			}
		}
		find(root)
		if fd == nil {
			t.Fatalf("missing field_declaration in %s", root.SExpr(lang))
		}
		if got, want := fd.NamedChildCount(), 7; got != want {
			t.Fatalf("field_declaration NamedChildCount = %d, want %d\n%s", got, want, fd.SExpr(lang))
		}
		for i := 0; i < 6; i++ {
			c := fd.NamedChild(i)
			if got := c.Type(lang); got != "field_identifier" {
				t.Fatalf("NamedChild(%d).Type = %q, want field_identifier", i, got)
			}
			if c.ChildCount() != 0 {
				t.Fatalf("NamedChild(%d) has %d children, want leaf: %s", i, c.ChildCount(), fmt.Sprintf("%q", c.Text(src)))
			}
		}
		if got := fd.NamedChild(6).Type(lang); got != "type_identifier" {
			t.Fatalf("NamedChild(6).Type = %q, want type_identifier", got)
		}
	})
}
