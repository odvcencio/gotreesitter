package parse_test

import (
	"slices"
	"testing"
	"unicode/utf16"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestEmptyIncludedRanges parses a script in a page that is empty at first. The parser must not
// read the rest of the page then. The trees are those of C.
func TestEmptyIncludedRanges(t *testing.T) {
	lang := grammars.JavascriptLanguage()
	page := "<p>a</p><script></script>"
	in := func(from, to uint32) gotreesitter.Range {
		return gotreesitter.Range{StartByte: from, EndByte: to, StartPoint: gotreesitter.Point{Column: from}, EndPoint: gotreesitter.Point{Column: to}}
	}
	check := func(what string, tree *gotreesitter.Tree, err error, want string, from, to uint32) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if root := tree.RootNode(); root.SExpr(lang) != want || root.StartByte() != from || root.EndByte() != to {
			t.Errorf("%s: got %s %d-%d, want %s %d-%d", what, root.SExpr(lang), root.StartByte(), root.EndByte(), want, from, to)
		}
	}
	for _, c := range []struct {
		ranges   []gotreesitter.Range
		want     string
		from, to uint32
	}{
		{[]gotreesitter.Range{in(16, 16)}, "(program)", 16, 16},
		{[]gotreesitter.Range{in(3, 3), in(16, 16)}, "(program)", 16, 16},
		{[]gotreesitter.Range{in(3, 4), in(16, 16)}, "(program (expression_statement (identifier)))", 3, 16},
	} {
		parser := gotreesitter.NewParser(lang)
		parser.SetIncludedRanges(c.ranges)
		tree, err := parser.Parse([]byte(page))
		check("Parse", tree, err, c.want, c.from, c.to)
		if got := parser.IncludedRanges(); !slices.Equal(got, c.ranges) {
			t.Errorf("Parser.IncludedRanges: got %v, want %v", got, c.ranges)
		}
		if got := tree.IncludedRanges(); !slices.Equal(got, c.ranges) {
			t.Errorf("Tree.IncludedRanges: got %v, want %v", got, c.ranges)
		}

		tree, err = gotreesitter.NewParserPool(lang, gotreesitter.WithParserPoolIncludedRanges(c.ranges)).Parse([]byte(page))
		check("ParserPool.Parse", tree, err, c.want, c.from, c.to)

		units := make([]gotreesitter.UTF16Range, len(c.ranges))
		for i, r := range c.ranges {
			units[i] = gotreesitter.UTF16Range{StartCodeUnit: r.StartByte, EndCodeUnit: r.EndByte}
		}
		parser = gotreesitter.NewParser(lang)
		wide := utf16.Encode([]rune(page))
		if !parser.SetIncludedUTF16Ranges(wide, units) {
			t.Fatalf("SetIncludedUTF16Ranges refused %v", units)
		}
		tree, err = parser.ParseUTF16(wide)
		check("ParseUTF16", tree, err, c.want, c.from, c.to)
	}

	// The script gets some code, and loses it again.
	parser := gotreesitter.NewParser(lang)
	parser.SetIncludedRanges([]gotreesitter.Range{in(16, 16)})
	tree, err := parser.Parse([]byte(page))
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		page, want string
		edit       gotreesitter.InputEdit
		to         uint32
	}{
		{"<p>a</p><script>f()</script>", "(program (expression_statement (call_expression (identifier) (arguments))))", gotreesitter.InputEdit{StartByte: 16, OldEndByte: 16, NewEndByte: 19}, 19},
		{page, "(program)", gotreesitter.InputEdit{StartByte: 16, OldEndByte: 19, NewEndByte: 16}, 16},
		{"<p>a</p><script>b</script>", "(program (expression_statement (identifier)))", gotreesitter.InputEdit{StartByte: 16, OldEndByte: 16, NewEndByte: 17}, 17},
	} {
		e := step.edit
		e.StartPoint.Column, e.OldEndPoint.Column, e.NewEndPoint.Column = e.StartByte, e.OldEndByte, e.NewEndByte
		tree.Edit(e)
		parser.SetIncludedRanges([]gotreesitter.Range{in(16, step.to)})
		tree, err = parser.ParseIncremental([]byte(step.page), tree)
		check(step.page, tree, err, step.want, 16, step.to)
	}
}
