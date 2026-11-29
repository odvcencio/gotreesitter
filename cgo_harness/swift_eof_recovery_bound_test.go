//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"os"
	"path/filepath"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// TestSwiftPrefixesEndingMidConstructMatchLockedC cuts a large Swift file at
// byte 8192 and 16384, inside a construct, and compares each prefix with the
// pinned C parser: the same tree, the same error flag, and a bounded parse. The
// earlier blob recovered from these cuts differently from C (its root was a
// source_file where C's was an ERROR); the table-built blob and the ported scanner
// give C's tree.
func TestSwiftPrefixesEndingMidConstructMatchLockedC(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "grammars", "testdata", "swift_corpus", "stdlib_FloatingPointToString.swift"))
	if err != nil {
		t.Fatal(err)
	}
	if len(source) < 16384 {
		t.Fatalf("Swift witness has %d bytes, want at least 16384", len(source))
	}
	goLang := grammars.SwiftLanguage()
	cLang, err := ParityCLanguage("swift")
	if err != nil {
		t.Fatal(err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{8192, 16384} {
		prefix := source[:size]
		goTree, err := gotreesitter.NewParser(goLang).Parse(prefix)
		if err != nil {
			t.Fatal(err)
		}
		cTree := cParser.Parse(prefix, nil)
		if cTree == nil || cTree.RootNode() == nil {
			goTree.Release()
			t.Fatalf("locked C returned no tree for the %d-byte prefix", size)
		}
		runtime := goTree.ParseRuntime()
		if runtime.StopReason != gotreesitter.ParseStopAccepted || runtime.Truncated || runtime.NodesAllocated > 40000 {
			t.Errorf("%d-byte prefix: stop=%s truncated=%t nodes=%d", size, runtime.StopReason, runtime.Truncated, runtime.NodesAllocated)
		}
		if goTree.RootNode().HasError() != cTree.RootNode().HasError() {
			t.Errorf("%d-byte prefix: HasError() Go=%t C=%t", size, goTree.RootNode().HasError(), cTree.RootNode().HasError())
		}
		if diff := FirstDivergenceDumpV1(goTree.RootNode(), goLang, cTree.RootNode()); diff != nil {
			t.Errorf("%d-byte prefix diverges from locked C: %+v", size, *diff)
		}
		t.Logf("%d-byte prefix: error=%t nodes=%d", size, goTree.RootNode().HasError(), runtime.NodesAllocated)
		cTree.Close()
		goTree.Release()
	}
}
