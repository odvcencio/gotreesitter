package grammargen

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
)

func TestNonterminalExtraChainRuntimeProducesReducedExtraNode(t *testing.T) {
	g := NewGrammar("extra_chain_runtime")
	g.Define("source_file", Repeat1(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	tree, err := gotreesitter.NewParser(report.Language).Parse([]byte("/**/foo"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 16))
	}
	if root.EndByte() != 7 {
		t.Fatalf("root end byte = %d, want 7", root.EndByte())
	}
	if root.ChildCount() < 2 {
		t.Fatalf("root child count = %d, want at least 2", root.ChildCount())
	}
	if got := root.Child(0).Type(report.Language); got != "block_comment" {
		t.Fatalf("child[0] type = %q, want block_comment; sexpr=%s", got, safeSExpr(root, report.Language, 16))
	}
	if got := root.Child(1).Type(report.Language); got != "item" {
		t.Fatalf("child[1] type = %q, want item; sexpr=%s", got, safeSExpr(root, report.Language, 16))
	}
}

func TestNonterminalExtraChainRuntimeProducesReducedRepeatedExtraNode(t *testing.T) {
	g := NewGrammar("extra_chain_runtime_repeat")
	g.Define("source_file", Repeat1(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Choice(Token(Pat(`.`)), Token(Str("//")))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	tree, err := gotreesitter.NewParser(report.Language).Parse([]byte("/**/foo"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 16))
	}
	if got := safeSExpr(root, report.Language, 16); got != "(source_file (block_comment) (item))" {
		t.Fatalf("sexpr = %s, want (source_file (block_comment) (item))", got)
	}
}

func TestNonterminalExtraChainRuntimeProducesReducedRepeatedExtraNodeWithSiblingCommentExtra(t *testing.T) {
	g := NewGrammar("extra_chain_runtime_repeat_comment")
	g.Define("source_file", Repeat1(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("comment", Seq(Token(Str("//")), Token(Prec(-1, Pat(`.+`)))))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Choice(Token(Pat(`.`)), Token(Str("//")))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("comment"), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	tree, err := gotreesitter.NewParser(report.Language).Parse([]byte("/**/foo"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 16))
	}
	if got := safeSExpr(root, report.Language, 16); got != "(source_file (block_comment) (item))" {
		t.Fatalf("sexpr = %s, want (source_file (block_comment) (item))", got)
	}
}

func TestNonterminalExtraChainRuntimeKeepsSiblingCommentStartAsBlockText(t *testing.T) {
	g := NewGrammar("extra_chain_runtime_comment_start_text")
	g.Define("source_file", Repeat(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("comment", Seq(Token(Str("//")), Token(Prec(-1, Pat(`.+`)))))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Choice(Token(Pat(`[\s\S]`)), Token(Str("//")))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("comment"), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	for _, tc := range []struct {
		name string
		src  []byte
		want string
	}{
		{name: "eof", src: []byte("/* // */"), want: "(source_file (block_comment))"},
		{name: "before_item", src: []byte("/* // */foo"), want: "(source_file (block_comment) (item))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := gotreesitter.NewParser(report.Language).Parse(tc.src)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			root := tree.RootNode()
			if root == nil {
				t.Fatal("nil root")
			}
			if root.HasError() {
				t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 16))
			}
			if got := safeSExpr(root, report.Language, 16); got != tc.want {
				t.Fatalf("sexpr = %s, want %s", got, tc.want)
			}
			block := root.Child(0)
			if block == nil || block.Type(report.Language) != "block_comment" {
				t.Fatalf("first child = %v, want block_comment; tree=%s", block, safeSExpr(root, report.Language, 16))
			}
			// The spans of the pinned C runtime with the tables that the
			// generator 0.27.1 writes: the space before // and */ also
			// starts a text token, so it belongs to the next token.
			wantSpans := [][2]uint32{{0, 2}, {2, 5}, {5, 8}}
			if got := block.ChildCount(); got != len(wantSpans) {
				t.Fatalf("block_comment child count = %d, want %d; tree=%s", got, len(wantSpans), safeSExpr(root, report.Language, 16))
			}
			for i, want := range wantSpans {
				child := block.Child(i)
				if child == nil {
					t.Fatalf("block child %d is nil", i)
				}
				if child.StartByte() != want[0] || child.EndByte() != want[1] {
					t.Fatalf("block child %d span = %d..%d (%q), want %d..%d",
						i, child.StartByte(), child.EndByte(), string(tc.src[child.StartByte():child.EndByte()]), want[0], want[1])
				}
			}
		})
	}
}

func TestNonterminalExtraChainRuntimeProducesReducedRepeatedExtraNodeAtEOF(t *testing.T) {
	g := NewGrammar("extra_chain_runtime_repeat_eof")
	g.Define("source_file", Repeat(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Choice(Token(Pat(`.`)), Token(Str("//")))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	tree, err := gotreesitter.NewParser(report.Language).Parse([]byte("/**/"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 16))
	}
	if got := safeSExpr(root, report.Language, 16); got != "(source_file (block_comment))" {
		t.Fatalf("sexpr = %s, want (source_file (block_comment))", got)
	}
}

func TestNonterminalExtraChainRuntimeSupportsNestedExtras(t *testing.T) {
	g := NewGrammar("extra_chain_nested_runtime")
	g.Define("source_file", Repeat1(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Token(Pat(`.`))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	tree, err := gotreesitter.NewParser(report.Language).Parse([]byte("/*a/*b*/c*/foo"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 16))
	}
	if root.ChildCount() < 2 {
		t.Fatalf("root child count = %d, want at least 2; sexpr=%s", root.ChildCount(), safeSExpr(root, report.Language, 32))
	}
	outer := root.Child(0)
	if got := outer.Type(report.Language); got != "block_comment" {
		t.Fatalf("child[0] type = %q, want block_comment; sexpr=%s", got, safeSExpr(root, report.Language, 32))
	}
	if got := root.Child(1).Type(report.Language); got != "item" {
		t.Fatalf("child[1] type = %q, want item; sexpr=%s", got, safeSExpr(root, report.Language, 32))
	}
	if got := safeSExpr(root, report.Language, 32); got != "(source_file (block_comment (block_comment)) (item))" {
		t.Fatalf("sexpr = %s, want nested block_comment shape", got)
	}
}

func TestNonterminalExtraChainRuntimeMatchesScalaStyleNestedBlockComments(t *testing.T) {
	g := NewGrammar("extra_chain_scala_style")
	g.Define("source_file", Repeat1(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("comment", Seq(Token(Str("//")), Token(Prec(-1, Pat(`.+`)))))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Choice(Token(Pat(`[\s\S]`)), Token(Str("//")))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("comment"), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	src := []byte(`/**/
/** comment 1
 * /* comment 2
 *  /* / * * /comment 3 */
 // comment 4
 * @param
 *  */
*/
foo`)
	tree, err := gotreesitter.NewParser(report.Language).Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 64))
	}
	if got := safeSExpr(root, report.Language, 64); got != "(source_file (block_comment) (block_comment (block_comment (block_comment))) (item))" {
		t.Fatalf("sexpr = %s, want Scala-style nested block_comment shape", got)
	}
}

func TestNonterminalExtraChainRuntimeMatchesScalaStyleNestedBlockCommentsAtEOF(t *testing.T) {
	g := NewGrammar("extra_chain_scala_style_eof")
	g.Define("source_file", Repeat(Sym("item")))
	g.Define("item", Pat(`[a-z]+`))
	g.Define("comment", Seq(Token(Str("//")), Token(Prec(-1, Pat(`.+`)))))
	g.Define("block_comment", Seq(
		Token(Str("/*")),
		Repeat(Choice(Token(Pat(`[\s\S]`)), Token(Str("//")))),
		Token(Str("*/")),
	))
	g.SetExtras(Pat(`\s`), Sym("comment"), Sym("block_comment"))

	report, err := GenerateWithReport(g)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	src := []byte(`/**/
/** comment 1
 * /* comment 2
 *  /* / * * /comment 3 */
 // comment 4
 * @param
 *  */
*/`)
	tree, err := gotreesitter.NewParser(report.Language).Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	root := tree.RootNode()
	if root == nil {
		t.Fatal("nil root")
	}
	if root.HasError() {
		t.Fatalf("root has error: %s", safeSExpr(root, report.Language, 64))
	}
	if got := safeSExpr(root, report.Language, 64); got != "(source_file (block_comment) (block_comment (block_comment (block_comment))))" {
		t.Fatalf("sexpr = %s, want Scala-style nested block_comment EOF shape", got)
	}
}
