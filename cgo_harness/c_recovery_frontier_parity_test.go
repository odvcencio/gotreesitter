//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestCRecoveryFrontierMatchesFreshC is shrunk from an edit of Git's ctype.c. The byte
// before the comment makes the preprocessor line an error, and the reparse once left the
// unchanged enum marked HasError although fresh Go and C keep it clean.
func TestCRecoveryFrontierMatchesFreshC(t *testing.T) {
	before := []byte("/**/#e\nenum{L,/**/C,/**/T,E};r e[]{}")
	after := append([]byte{'x'}, before...)
	lang := grammars.CLanguage()
	cl, err := COracleLanguage("c")
	if err != nil {
		t.Fatal(err)
	}
	cp := sitter.NewParser()
	defer cp.Close()
	if err := cp.SetLanguage(cl); err != nil {
		t.Fatal(err)
	}
	cBefore, cAfter := cp.Parse(before, nil), cp.Parse(after, nil)
	defer cBefore.Close()
	defer cAfter.Close()
	if cBefore.RootNode().HasError() || !cAfter.RootNode().HasError() {
		t.Fatal("locked C must accept the original and recover the inserted prefix")
	}
	p := gts.NewParser(lang)
	parse := func(name string, src []byte, old *gts.Tree) *gts.Tree {
		t.Helper()
		tree, err := p.ParseIncremental(src, old)
		if err != nil || tree == nil {
			t.Fatalf("%s: tree=%v error=%v", name, tree != nil, err)
		}
		return tree
	}
	fresh := parse("fresh", after, nil)
	defer fresh.Release()
	assertLockedCTreeExactWithErrors(t, "fresh", fresh, lang, cAfter)
	old := parse("original", before, nil)
	defer old.Release()
	assertLockedCTreeExact(t, "original", old, lang, cBefore)
	old.Edit(canonicalGoInputEdit(before, after, 0, 0, 1))
	next := parse("incremental", after, old)
	defer next.Release()
	assertLockedCTreeExactWithErrors(t, "incremental", next, lang, cAfter)
}
