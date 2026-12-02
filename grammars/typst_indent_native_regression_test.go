//go:build !grammar_subset

package grammars

import (
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
)

// typstNestedListSource comes from typst/list/list-nested in the locked
// tree-sitter-typst corpus.
const typstNestedListSource = `- First level.

  - Second level.
    There are multiple paragraphs.

    - Third level.

    Still the same bullet point.

  - Still level 2.

- At the top.

`

const typstNestedListSExpr = `(source_file (item (text) (parbreak) (item (text) (text) (parbreak) (item (text)) (parbreak) (text)) (parbreak) (item (text))) (parbreak) (item (text)) (parbreak))`

const typstNestedListDigest = "d6a6dc404934db691499e7c80f719996ad1a94313fd9a7163bfaf7caac177632"

func TestTypstNestedListNeedsNoResultCompatibility(t *testing.T) {
	source := []byte(typstNestedListSource)
	language := TypstLanguage()
	tree, err := gotreesitter.NewParser(language).
		Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tree.Release)

	assertTypstNestedListTree(t, "compatibility-free", tree, language, source)
}

func TestTypstNestedListNativeRoutes(t *testing.T) {
	source := []byte(typstNestedListSource)
	language := TypstLanguage()

	productionParser := gotreesitter.NewParser(language)
	production, err := productionParser.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(production.Release)
	assertTypstNestedListTree(t, "production", production, language, source)

	baseSource := append([]byte(nil), source...)
	baseSource[2] = 'f'
	incrementalParser := gotreesitter.NewParser(language)
	oldTree, err := incrementalParser.Parse(baseSource)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(oldTree.Release)
	oldTree.Edit(gotreesitter.InputEdit{
		StartByte:   2,
		OldEndByte:  3,
		NewEndByte:  3,
		StartPoint:  gotreesitter.Point{Column: 2},
		OldEndPoint: gotreesitter.Point{Column: 3},
		NewEndPoint: gotreesitter.Point{Column: 3},
	})
	incremental, profile, err := incrementalParser.ParseIncrementalProfiled(source, oldTree)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(incremental.Release)
	if profile.ReuseUnsupported || !profile.OldTreeReuseRoute ||
		profile.ReusedSubtrees == 0 || profile.ReusedBytes == 0 {
		t.Fatalf("incremental route did not reuse the old tree: %+v", profile)
	}
	assertTypstNestedListTree(t, "incremental", incremental, language, source)
}

func assertTypstNestedListTree(
	t *testing.T,
	route string,
	tree *gotreesitter.Tree,
	language *gotreesitter.Language,
	source []byte,
) {
	t.Helper()
	root := tree.RootNode()
	if root == nil || root.HasError() {
		t.Fatalf("%s root = %v, want a clean tree", route, root)
	}
	if got := root.SExpr(language); got != typstNestedListSExpr {
		t.Fatalf("%s tree = %s, want %s", route, got, typstNestedListSExpr)
	}
	if got, want := root.StartByte(), uint32(0); got != want {
		t.Fatalf("%s root start = %d, want %d", route, got, want)
	}
	if got, want := root.EndByte(), uint32(len(source)); got != want {
		t.Fatalf("%s root end = %d, want %d", route, got, want)
	}
	inspection, err := benchfixtures.InspectGoTree(root, language)
	if err != nil {
		t.Fatal(err)
	}
	if got := inspection.SHA256; got != typstNestedListDigest {
		t.Fatalf("%s digest = %s, want %s", route, got, typstNestedListDigest)
	}
}
