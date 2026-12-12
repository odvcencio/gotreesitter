//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"strings"
	"testing"

	sitter "github.com/tree-sitter/go-tree-sitter"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// TestGrammargenCGOSharedPointOnlyAttributionThroughProductionComparators
// covers FINDING-004: generated and blob trees that share a point-only
// divergence from C must be classified as a shared blob divergence. The
// two Go sources differ only in where the newline sits inside the same
// whitespace run, so every byte span and structural property matches C
// while start/end points after the whitespace differ. The three-way
// comparison here mirrors the production snippet in
// TestGrammargenCGOParity: generated-vs-C and generated-vs-blob use the
// snapshot comparators, and blob-vs-C uses
// grammargenCGOBlobVsCStrings, the same snapshot-based Go-versus-C
// comparator production now uses (not compareNodes, which ignores
// points and IsExtra).
func TestGrammargenCGOSharedPointOnlyAttributionThroughProductionComparators(t *testing.T) {
	const goSrc = "let\n  x = 1;\n"
	const cSrc = "let  \nx = 1;\n"

	refLang := grammars.JavascriptLanguage()
	goParser := gotreesitter.NewParser(refLang)
	genTree, err := goParser.Parse([]byte(goSrc))
	if err != nil {
		t.Fatalf("generated-role Go parse: %v", err)
	}
	defer genTree.Release()
	blobTree, err := goParser.Parse([]byte(goSrc))
	if err != nil {
		t.Fatalf("blob Go parse: %v", err)
	}
	defer blobTree.Release()
	genRoot := genTree.RootNode()
	blobRoot := blobTree.RootNode()
	if genRoot.HasError() || blobRoot.HasError() {
		t.Fatalf("Go parses have ERROR: gen=%s blob=%s", genRoot.Type(refLang), blobRoot.Type(refLang))
	}

	cLang, err := ParityCLanguage("javascript")
	if err != nil {
		t.Skipf("C javascript unavailable: %v", err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Skipf("C SetLanguage: %v", err)
	}
	cTree := cParser.Parse([]byte(cSrc), nil)
	if cTree == nil {
		t.Fatal("C parse returned nil tree")
	}
	defer cTree.Close()
	cRoot := cTree.RootNode()
	if cRoot.HasError() {
		t.Fatal("C parse has ERROR")
	}

	// Production comparison path (see TestGrammargenCGOParity).
	var genErrs []grammargenCGODivergence
	compareGrammargenVsC(genRoot, refLang, cRoot, "root", &genErrs)
	genVsC := grammargenDivergenceStrings(genErrs)
	var genVsBlob []string
	compareGoTreesForLangs(genRoot, refLang, blobRoot, refLang, "root", &genVsBlob)
	blobVsC := grammargenCGOBlobVsCStrings(blobRoot, refLang, cRoot)

	if len(genVsBlob) != 0 {
		t.Fatalf("genVsBlob = %v, want empty (identical Go parses)", genVsBlob)
	}
	if len(genVsC) == 0 {
		t.Fatal("genVsC empty, want point-only divergences from C")
	}
	for _, s := range genVsC {
		if !strings.Contains(s, "StartPoint") && !strings.Contains(s, "EndPoint") {
			t.Fatalf("genVsC contains non-point divergence %q in %v; fixture must be point-only", s, genVsC)
		}
	}
	if len(blobVsC) == 0 {
		t.Fatalf("blobVsC empty while genVsC=%v; shared point-only divergence missed by blob comparator", genVsC)
	}
	parity, div, attribution := grammargenCGOClassifyThreeWay(genVsC, genVsBlob, blobVsC)
	if parity != 0 || div != len(genVsC) || attribution != grammargenCGOAttributionSharedBlobDivergence {
		t.Fatalf("classify(genVsC=%v genVsBlob=%v blobVsC=%v) = parity %d div %d attribution %q, want 0/%d/%q",
			genVsC, genVsBlob, blobVsC, parity, div, attribution, len(genVsC), grammargenCGOAttributionSharedBlobDivergence)
	}
}
