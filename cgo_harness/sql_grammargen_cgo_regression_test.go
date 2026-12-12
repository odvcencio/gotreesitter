//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"bytes"
	"testing"
	"time"

	sitter "github.com/tree-sitter/go-tree-sitter"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

func TestSQLGrammargenCGORegressionCases(t *testing.T) {
	var grammar grammargenCGOGrammar
	found := false
	for _, g := range grammargenCGOGrammars {
		if g.name == "sql" {
			grammar = g
			found = true
			break
		}
	}
	if !found {
		t.Fatal("missing sql grammargen CGO config")
	}

	gram, err := importGrammargenSource(grammar)
	if err != nil {
		t.Skipf("import unavailable: %v", err)
	}
	timeout := grammar.genTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	genLang, err := grammargenGenerate(gram, timeout)
	if err != nil {
		t.Fatalf("generate grammar: %v", err)
	}
	refLang := grammar.blobFunc()
	adaptGrammargenCGOExternalScanner("sql", refLang, genLang)
	grammarHash, ok := genLang.GrammarBlobSHA256()
	if !ok {
		t.Fatal("generated SQL language has no authenticated grammar identity")
	}
	t.Logf("generated SQL blob identity: %x", grammarHash)
	assertGeneratedSQLIncrementalCheckpointReuse(t, genLang)
	assertGeneratedSQLStaleCheckpointFailsClosed(t, genLang, refLang)

	cLang, err := ParityCLanguage("sql")
	if err != nil {
		t.Skipf("C parser unavailable: %v", err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatalf("C SetLanguage: %v", err)
	}

	genParser := gotreesitter.NewParser(genLang)
	blobParser := gotreesitter.NewParser(refLang)

	cases := []struct {
		name string
		src  string
	}{
		{name: "select_identifier_list", src: "SELECT a, b;\n"},
		{name: "select_parenthesized_boolean", src: "SELECT (TRUE);\n"},
		{name: "select_dollar_quoted_string", src: "SELECT $$hey$$;\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte(tc.src)

			cTree := cParser.Parse(src, nil)
			if cTree == nil || cTree.RootNode() == nil {
				t.Fatal("C nil tree")
			}
			defer cTree.Close()
			cRoot := cTree.RootNode()
			if cRoot.HasError() {
				t.Fatalf("C root has error:\n%s", dumpCTree(cRoot, 0))
			}

			genTree, err := genParser.Parse(src)
			if err != nil {
				t.Fatalf("generated parse error: %v", err)
			}
			genRoot := genTree.RootNode()

			blobTree, err := blobParser.Parse(src)
			if err != nil {
				t.Fatalf("blob parse error: %v", err)
			}
			blobRoot := blobTree.RootNode()

			var genVsCErrs []string
			compareNodes(genRoot, genLang, cRoot, "root", &genVsCErrs)
			if len(genVsCErrs) == 0 {
				return
			}

			var genVsBlobErrs []string
			compareGoTreesForLangs(genRoot, genLang, blobRoot, refLang, "root", &genVsBlobErrs)

			var blobVsCErrs []string
			compareNodes(blobRoot, refLang, cRoot, "root", &blobVsCErrs)
			// A shared divergence is established only when the generated tree
			// exactly matches the blob; blob-vs-C errors alone prove nothing
			// about the generated tree.
			if len(genVsBlobErrs) == 0 && len(blobVsCErrs) > 0 {
				t.Logf(
					"generated matches blob and both diverge from C; shared divergence, not treating as grammargen-specific regression\nGEN-vs-C:\n%s\n\nblob-vs-C:\n%s",
					joinTopErrors(genVsCErrs),
					joinTopErrors(blobVsCErrs),
				)
				return
			}

			t.Fatalf(
				"generated-vs-C divergences:\n%s\n\ngenerated-vs-blob:\n%s\n\nblob-vs-C:\n%s\n\ngenerated:\n%s\n\nblob:\n%s\n\nc:\n%s",
				joinTopErrors(genVsCErrs),
				joinTopErrors(genVsBlobErrs),
				joinTopErrors(blobVsCErrs),
				genRoot.SExpr(genLang),
				blobRoot.SExpr(refLang),
				dumpCTree(cRoot, 0),
			)
		})
	}
}

func generatedSQLIncrementalWitness(t *testing.T) ([]byte, []byte, gotreesitter.InputEdit) {
	t.Helper()
	const sourceText = "SELECT $$hey$$;\n"
	source := []byte(sourceText)
	edited := append([]byte(nil), source...)
	editOffset := bytes.IndexByte(source, 'h')
	if editOffset < 0 {
		t.Fatal("generated SQL incremental witness has no editable scanner content")
	}
	edited[editOffset] = 'H'
	return source, edited, gotreesitter.InputEdit{
		StartByte:   uint32(editOffset),
		OldEndByte:  uint32(editOffset + 1),
		NewEndByte:  uint32(editOffset + 1),
		StartPoint:  gotreesitter.Point{Column: uint32(editOffset)},
		OldEndPoint: gotreesitter.Point{Column: uint32(editOffset + 1)},
		NewEndPoint: gotreesitter.Point{Column: uint32(editOffset + 1)},
	}
}

func assertGeneratedSQLIncrementalCheckpointReuse(t *testing.T, lang *gotreesitter.Language) {
	t.Helper()
	source, edited, edit := generatedSQLIncrementalWitness(t)

	parser := gotreesitter.NewParser(lang)
	oldTree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("generated SQL incremental old parse: %v", err)
	}
	defer oldTree.Release()
	oldTree.Edit(edit)
	incremental, profile, err := parser.ParseIncrementalProfiled(edited, oldTree)
	if err != nil {
		t.Fatalf("generated SQL incremental parse: %v", err)
	}
	if incremental == oldTree {
		t.Fatal("generated SQL incremental parse returned the edited old tree")
	}
	defer incremental.Release()
	fresh, err := gotreesitter.NewParser(lang).Parse(edited)
	if err != nil {
		t.Fatalf("generated SQL fresh edited parse: %v", err)
	}
	defer fresh.Release()
	if got, want := incremental.RootNode().SExpr(lang), fresh.RootNode().SExpr(lang); got != want {
		t.Fatalf("generated SQL incremental tree differs from fresh tree:\n got %s\nwant %s", got, want)
	}
	t.Logf("generated SQL incremental reuse: reused_subtrees=%d reused_bytes=%d old_tree_route=%t", profile.ReusedSubtrees, profile.ReusedBytes, profile.OldTreeReuseRoute)
}

func assertGeneratedSQLStaleCheckpointFailsClosed(t *testing.T, generated, stale *gotreesitter.Language) {
	t.Helper()
	source := []byte("SELECT $$hey$$;\n")
	edited := []byte("SELECT $$heyX$$;\n")
	edit := gotreesitter.InputEdit{
		StartByte:   12,
		OldEndByte:  12,
		NewEndByte:  13,
		StartPoint:  gotreesitter.Point{Column: 12},
		OldEndPoint: gotreesitter.Point{Column: 12},
		NewEndPoint: gotreesitter.Point{Column: 13},
	}
	parser := gotreesitter.NewParser(generated)
	oldTree, err := parser.Parse(source)
	if err != nil {
		t.Fatalf("generated SQL stale-checkpoint old parse: %v", err)
	}
	defer oldTree.Release()
	oldTree.Edit(edit)
	originalScanner := generated.ExternalScanner
	generated.ExternalScanner = stale.ExternalScanner
	defer func() { generated.ExternalScanner = originalScanner }()
	incremental, profile, err := parser.ParseIncrementalProfiled(edited, oldTree)
	generated.ExternalScanner = originalScanner
	if err != nil {
		t.Fatalf("generated SQL stale-checkpoint incremental parse: %v", err)
	}
	defer incremental.Release()
	fresh, err := gotreesitter.NewParser(generated).Parse(edited)
	if err != nil {
		t.Fatalf("generated SQL stale-checkpoint fresh parse: %v", err)
	}
	defer fresh.Release()
	if got, want := incremental.RootNode().SExpr(generated), fresh.RootNode().SExpr(generated); got != want {
		t.Fatalf("stale generated SQL incremental tree differs from fresh tree:\n got %s\nwant %s", got, want)
	}
	t.Logf("generated SQL stale checkpoint parse ok: reused_subtrees=%d reused_bytes=%d", profile.ReusedSubtrees, profile.ReusedBytes)
}
