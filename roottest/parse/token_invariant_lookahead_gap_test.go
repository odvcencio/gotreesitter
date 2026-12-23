package parse_test

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammargen"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

func TestTokenInvariantLookaheadSkippedExtraGap(t *testing.T) {
	g := grammargen.NewGrammar("token_invariant_gap")
	g.Define("program", grammargen.Seq(grammargen.Str("a"), grammargen.Sym("word"), grammargen.Sym("word")))
	g.Define("word", grammargen.Pat("[xy]"))
	g.SetExtras(grammargen.Pat(" +"), grammargen.Pat(" +x+"))
	lang, err := grammargen.GenerateLanguage(g)
	if err != nil {
		t.Fatal(err)
	}
	p := gts.NewParser(lang)
	old, err := p.Parse([]byte("a yy"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { old.Release() }()
	if old.RootNode().HasError() {
		t.Fatal("initial fixture did not parse cleanly")
	}
	word := old.RootNode().Child(1)
	if word == nil || word.Type(lang) != "word" || word.StartByte() != 2 || word.EndByte() != 3 {
		t.Fatal("initial fixture did not retain the word at bytes 2..3")
	}
	// Lexing "xy" from byte 2 gives the word "x", the same symbol and length as
	// before. Lexing from the gap takes " x" as an extra on the way to "y", so
	// C reads one word "xy" and the second word is missing.
	for _, source := range []string{"a xy", "a yy", "a xy"} {
		old.Edit(gts.InputEdit{StartByte: 2, OldEndByte: 3, NewEndByte: 3,
			StartPoint: gts.Point{Column: 2}, OldEndPoint: gts.Point{Column: 3}, NewEndPoint: gts.Point{Column: 3}})
		next, profile, err := p.ParseIncrementalProfiled([]byte(source), old)
		if err != nil {
			t.Fatal(err)
		}
		old.Release()
		old = next
		freshParser := gts.NewParser(lang)
		fresh, err := freshParser.Parse([]byte(source))
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer fresh.Release()
			if fresh.RootNode().HasError() != (source == "a xy") {
				t.Fatalf("fresh gap fixture has unexpected error state: %q %s", source, fresh.RootNode().SExpr(lang))
			}
			got, err := benchfixtures.InspectGoTree(next.RootNode(), lang)
			if err != nil {
				t.Fatal(err)
			}
			want, err := benchfixtures.InspectGoTree(fresh.RootNode(), lang)
			if err != nil {
				t.Fatal(err)
			}
			if got.SHA256 != want.SHA256 {
				t.Errorf("source=%q incremental=%s fresh=%s digest=%s want=%s reparse_ns=%d", source,
					next.RootNode().SExpr(lang), fresh.RootNode().SExpr(lang), got.SHA256, want.SHA256, profile.ReparseNanos)
			}
		}()
	}
}
