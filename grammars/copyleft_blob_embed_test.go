//go:build !grammar_blobs_external

package grammars

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/jq"
)

// TestCopyleftBlobsFollowBuildTag checks the promise of the
// gotreesitter_no_copyleft tag at the level of bytes: a build with the tag
// embeds no grammar table that licenses/grammars.json marks copyleft, and
// every language that a build registers still has its table. Run it for the full
// and the Core100 blob source, with and without the tag:
//
//	go test ./grammars/ -run TestCopyleftBlobsFollowBuildTag
//	go test ./grammars/ -run TestCopyleftBlobsFollowBuildTag -tags gotreesitter_no_copyleft
//	go test ./grammars/ -run TestCopyleftBlobsFollowBuildTag -tags 'grammar_set_core gotreesitter_no_copyleft'
//
// The tests of this package do not compile under grammar_subset. The generator's
// own tests (cmd/gen_subset_blob_embeds) cover the subset embed files.
func TestCopyleftBlobsFollowBuildTag(t *testing.T) {
	for _, name := range copyleftGrammarsUnderTest {
		if copyleftLanguageAllowed(name) {
			continue
		}
		if blob, err := readGrammarBlob(name + ".bin"); err == nil {
			t.Errorf("build excludes copyleft grammars but embeds %s.bin (%d bytes)", name, len(blob.data))
			if blob.release != nil {
				blob.release()
			}
		}
	}

	registered := AllLanguages()
	if len(registered) == 0 {
		t.Fatal("build registers no language")
	}
	for _, entry := range registered {
		blob, err := readGrammarBlob(entry.Name + ".bin")
		if err != nil {
			t.Errorf("registered language %s has no embedded table: %v", entry.Name, err)
			continue
		}
		if len(blob.data) == 0 {
			t.Errorf("registered language %s has an empty table", entry.Name)
		}
		if blob.release != nil {
			blob.release()
		}
	}
}

// TestCopyleftPackageLoadsBesideTheCatalog imports one standalone grammar
// package next to the aggregate catalog. It must load in every build, also in
// one whose catalog leaves the grammar out: jq is in neither the Core100 set nor
// a gotreesitter_no_copyleft build.
func TestCopyleftPackageLoadsBesideTheCatalog(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("grammars/jq does not load beside the catalog: %v", r)
		}
	}()
	tree, err := gotreesitter.NewParser(jq.Language()).Parse([]byte(".a | map(.b)\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Release()
	if root := tree.RootNode(); root.HasError() || root.ChildCount() == 0 {
		t.Fatalf("grammars/jq parsed %q with an error or no children", ".a | map(.b)")
	}
}
