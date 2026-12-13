package engine

import "testing"

// TestTaggerTagTreeAfterInsertionEditOutOfBounds asserts that TagTree does
// not panic when an edited tree's node ranges extend past the (old) source
// held by the tree. buildSimpleTree is the hand-built tree for
// "func main() { 42 }" used by the other tagger tests; inserting 10 bytes at
// offset 0 shifts every node by 10, so the function_declaration and its
// identifier both end past len(source)==18. The
// fallback in extractTag used to slice source[StartByte:EndByte] for a
// definition capture with no @name text (or an @name whose text is empty
// because Node.Text is bounds-checked) and panicked; with the guard it
// leaves SymbolName empty.
func TestTaggerTagTreeAfterInsertionEditOutOfBounds(t *testing.T) {
	lang := queryTestLanguage()
	cases := []struct {
		name  string
		query string
	}{
		{name: "definition capture only", query: `(function_declaration) @definition.function`},
		{name: "name capture", query: `(function_declaration name: (identifier) @name) @definition.function`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree := buildSimpleTree(lang)
			defer tree.Release()
			oldSource := tree.Source()
			if got, want := len(oldSource), len("func main() { 42 }"); got != want {
				t.Fatalf("len(old source) = %d, want %d", got, want)
			}
			tree.Edit(InputEdit{
				StartByte:   0,
				OldEndByte:  0,
				NewEndByte:  10,
				StartPoint:  Point{0, 0},
				OldEndPoint: Point{0, 0},
				NewEndPoint: Point{0, 10},
			})
			root := tree.RootNode()
			if root == nil {
				t.Fatal("edited tree has nil root")
			}
			if uint64(root.EndByte()) <= uint64(len(oldSource)) {
				t.Fatalf("root EndByte after insertion = %d, want > len(old source) %d", root.EndByte(), len(oldSource))
			}

			tagger, err := NewTagger(lang, tc.query)
			if err != nil {
				t.Fatalf("NewTagger(%q): %v", tc.query, err)
			}
			// Tagging the edited tree against its old source must not
			// slice past that source.
			tags := tagger.TagTree(tree)
			if len(tags) != 1 {
				t.Fatalf("tags = %+v, want 1 tag", tags)
			}
			tag := tags[0]
			if tag.Kind != "definition.function" {
				t.Fatalf("tag Kind = %q, want %q (tag %+v)", tag.Kind, "definition.function", tag)
			}
			if uint64(tag.Range.EndByte) <= uint64(len(oldSource)) {
				t.Fatalf("tag Range = [%d,%d), want EndByte > len(old source) %d", tag.Range.StartByte, tag.Range.EndByte, len(oldSource))
			}
			if tag.SymbolName != "" {
				t.Fatalf("tag SymbolName = %q, want empty for the out-of-bounds range", tag.SymbolName)
			}
			if tag.NameRange != tag.Range {
				t.Fatalf("tag NameRange = %+v, want it to fall back to Range %+v", tag.NameRange, tag.Range)
			}
		})
	}
}

// TestTaggerTagTreeParsedAfterInsertionEditOutOfBounds is the parsed-tree
// counterpart: parse "1+2" with the arithmetic language, insert one byte at
// offset 0 so the tail ranges pass the old source, and tag that old source.
// Unlike TestTaggerTagTreeAfterInsertionEditOutOfBounds (the synthetic-tree
// test above, which is the one that fails without the extractTag guard),
// this test passes with the base commit's tagger.go: the parsed-tree path
// goes through the already-guarded core path, and coreNodeText checks
// bounds, so neither a definition-only capture nor an @name capture panicked
// there even before the fix. It pins that already-held behaviour (no panic,
// and the out-of-bounds tail tag keeps an empty SymbolName) rather than
// testing the fix itself.
func TestTaggerTagTreeParsedAfterInsertionEditOutOfBounds(t *testing.T) {
	lang := buildArithmeticLanguage()
	cases := []struct {
		name  string
		query string
		kind  string
	}{
		{name: "definition capture only", query: `(NUMBER) @definition.number`, kind: "definition.number"},
		{name: "name capture", query: `(expression (NUMBER) @name) @definition.expression`, kind: "definition.expression"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree := mustParse(t, NewParser(lang), []byte("1+2"))
			defer tree.Release()
			oldSource := tree.Source()
			tree.Edit(InputEdit{
				StartByte:   0,
				OldEndByte:  0,
				NewEndByte:  1,
				StartPoint:  Point{0, 0},
				OldEndPoint: Point{0, 0},
				NewEndPoint: Point{0, 1},
			})
			if root := tree.RootNode(); root == nil || uint64(root.EndByte()) <= uint64(len(oldSource)) {
				t.Fatalf("root EndByte after insertion = %v, want > len(old source) %d", root, len(oldSource))
			}
			tagger, err := NewTagger(lang, tc.query)
			if err != nil {
				t.Fatalf("NewTagger(%q): %v", tc.query, err)
			}
			tags := tagger.TagTree(tree)
			if len(tags) != 2 {
				t.Fatalf("tags = %+v, want 2 tags", tags)
			}
			sawEmptyName := false
			for _, tag := range tags {
				if tag.Kind != tc.kind {
					t.Fatalf("tag Kind = %q, want %q (tag %+v)", tag.Kind, tc.kind, tag)
				}
				if tag.SymbolName == "" {
					sawEmptyName = true
				}
			}
			if !sawEmptyName {
				t.Fatalf("tags = %+v, want the out-of-bounds tail tag to keep an empty SymbolName", tags)
			}
		})
	}
}
