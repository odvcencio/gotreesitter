//go:build !grammar_subset

package grammars

import (
	"fmt"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/internal/langtables"
	"github.com/odvcencio/gotreesitter/internal/lexexact"
	"github.com/odvcencio/gotreesitter/internal/tablebuild"
)

// Before the converter read end-of-input conditions the way C evaluates them,
// it gave 31 fish lexer states an end-of-input edge to the word state, where
// C's ts_lex takes no step: `!sym_word_character_set_3(lookahead)` is false at
// the end of input because the set contains 0. So `set x 1` without a final
// newline lexed 1 as word, where C lexes integer.

// TestFishLexerEndOfInputEdgesMatchC compares every main lexer state's
// end-of-input edge in the shipped fish blob with the step that the C-equivalent
// tablebuild layout (tree-sitter 0.27.1 generator port) gives at end of input.
func TestFishLexerEndOfInputEdgesMatchC(t *testing.T) {
	lang := FishLanguage()
	text, err := grammargen.ExportGrammarJSON(grammargen.FishGrammar())
	if err != nil {
		t.Fatalf("export fish grammar.json: %v", err)
	}
	g, err := tablebuild.Prepare(text)
	if err != nil {
		t.Fatalf("prepare fish grammar: %v", err)
	}
	info, err := tablebuild.GetVariableInfo(g.Syntax, g.Lex, g.DefaultAliases)
	if err != nil {
		t.Fatalf("fish variable info: %v", err)
	}
	tables, err := tablebuild.BuildTables(g, info, tablebuild.OptMergeStates)
	if err != nil {
		t.Fatalf("build fish tables: %v", err)
	}
	layout, err := tablebuild.RenderTables(tables, g, tablebuild.GetSupertypeSymbolMap(g.Syntax, g.DefaultAliases, info), tablebuild.ABIVersionMax)
	if err != nil {
		t.Fatalf("render fish tables: %v", err)
	}
	rec := layout.LexExact()
	if rec == nil {
		t.Fatal("fish layout produced no exact-lexer record")
	}
	if len(rec.Main.OnEOF) != len(langtables.Fields(lang).LexStates) {
		t.Fatalf("record has %d lexer states, blob %d", len(rec.Main.OnEOF), len(langtables.Fields(lang).LexStates))
	}
	differ := 0
	for i, code := range rec.Main.OnEOF {
		want := -1
		if step, ok := lexexact.UnpackStep(code); ok {
			want = step.Target
		}
		if got := langtables.Fields(lang).LexStates[i].EOF; got != want {
			if differ < 5 {
				t.Errorf("lexer state %d: end-of-input edge %d, C steps to %d", i, got, want)
			}
			differ++
		}
	}
	if differ > 0 {
		t.Fatalf("%d of %d fish lexer states have an end-of-input edge that differs from C", differ, len(langtables.Fields(lang).LexStates))
	}
}

// fishEOFEdgeShape writes a node as (type [start,end] flags children...), with
// the field name before each child that has one.
func fishEOFEdgeShape(b *strings.Builder, node *gotreesitter.Node, lang *gotreesitter.Language) {
	typ := node.Type(lang)
	if !node.IsNamed() {
		typ = fmt.Sprintf("%q", typ)
	}
	fmt.Fprintf(b, "(%s [%d,%d]", typ, node.StartByte(), node.EndByte())
	if node.IsExtra() {
		b.WriteString(" extra")
	}
	if node.IsMissing() {
		b.WriteString(" missing")
	}
	if node.HasError() {
		b.WriteString(" error")
	}
	for i := 0; i < node.ChildCount(); i++ {
		b.WriteByte(' ')
		if field := node.FieldNameForChild(i, lang); field != "" {
			b.WriteString(field + ": ")
		}
		fishEOFEdgeShape(b, node.Child(i), lang)
	}
	b.WriteByte(')')
}

// TestFishIntegerAtEndOfInputMatchesC checks the tree that the pinned C parser
// (tree-sitter-fish fa2143f5, runtime 0.27.1) gives for `set x 1` without a
// final newline.
func TestFishIntegerAtEndOfInputMatchesC(t *testing.T) {
	const source = "set x 1"
	const want = `(program [0,7] error (ERROR [0,7] extra error (command [0,7] name: (word [0,3]) argument: (word [4,5]) argument: (integer [6,7]))))`
	lang := FishLanguage()
	tree, err := gotreesitter.NewParser(lang).Parse([]byte(source))
	if err != nil {
		t.Fatalf("parse %q: %v", source, err)
	}
	defer tree.Release()
	var b strings.Builder
	fishEOFEdgeShape(&b, tree.RootNode(), lang)
	if got := b.String(); got != want {
		t.Fatalf("parse %q:\n got  %s\n want %s", source, got, want)
	}
}
