package engine

import "testing"

// TestTaggerTagTreeNodesPastTheSource asserts that TagTree does not panic when the
// nodes of a tree end behind the source that the tree holds, as they can after an
// edit. extractTag used to slice source[StartByte:EndByte] for a definition capture
// with no @name text (or an @name whose text is empty because Node.Text is
// bounds-checked) and panicked; with the guard it leaves SymbolName empty.
func TestTaggerTagTreeNodesPastTheSource(t *testing.T) {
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
			tree.source = tree.source[:len("func ma")] // ends in the name

			tagger, err := NewTagger(lang, tc.query)
			if err != nil {
				t.Fatalf("NewTagger(%q): %v", tc.query, err)
			}
			tags := tagger.TagTree(tree)
			if len(tags) != 1 {
				t.Fatalf("tags = %+v, want 1 tag", tags)
			}
			tag := tags[0]
			if tag.Kind != "definition.function" {
				t.Fatalf("tag Kind = %q, want %q (tag %+v)", tag.Kind, "definition.function", tag)
			}
			if int(tag.Range.EndByte) <= len(tree.source) {
				t.Fatalf("tag Range = [%d,%d), want EndByte > %d", tag.Range.StartByte, tag.Range.EndByte, len(tree.source))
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
// Unlike TestTaggerTagTreeNodesPastTheSource (the synthetic-tree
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
