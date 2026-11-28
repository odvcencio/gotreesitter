//go:build cgo && treesitter_c_parity

package cgoharness

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
	"github.com/odvcencio/gotreesitter/internal/benchfixtures"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func TestParitySwiftCleanRecoveryProbeControls(t *testing.T) {
	tests := []struct {
		name   string
		source string
	}{
		{
			name: "for-range",
			source: "func f(n: Int) -> Int {\n" +
				"  var total = 0\n" +
				"  for i in 0..<n { total += i }\n" +
				"  return total\n" +
				"}\n",
		},
		{
			name: "for-closed-range",
			source: "func f(n: Int) -> Int {\n" +
				"  var total = 0\n" +
				"  for i in 0...n { total += i }\n" +
				"  return total\n" +
				"}\n",
		},
		{
			name:   "native-ternary",
			source: "func f(x: Int) -> Int { return x > 0 ? 1 : 2 }\n",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runParityCase(t, parityCase{name: "swift", source: test.source}, test.name, []byte(test.source))
		})
	}
}

// swiftForInRangeLoopCountSource mirrors
// grammars.swiftForInRangeLoopCountSource: a single function containing count
// copies of the #123 for…in trailing-closure-ambiguity trigger
// (`for i in 0..<10 { }`). See that function's doc comment for why the loop
// count matters: it is the removed terminal-diagnostic-count pre-gate's own
// trigger variable.
func swiftForInRangeLoopCountSource(count int) string {
	var b strings.Builder
	b.WriteString("func manyLoops() {\n")
	for i := 0; i < count; i++ {
		b.WriteString("    for i in 0..<10 { }\n")
	}
	b.WriteString("}\n")
	return b.String()
}

// TestParitySwiftForInRangeLoopCountAgreesWithCOracle is the C-parity
// counterpart to grammars.TestSwiftForInRangeLoopCountParityWitness: for 9,
// 10, and 20 copies of the same for…in-range loop, gotreesitter's Go output
// must agree, node for node, with the locked C tree-sitter-swift oracle. The
// removed terminal-diagnostic-count pre-gates (mechanism 2) made Go return an
// ERROR tree at 10 and 20 loops while the C oracle stayed clean — this test
// is the direct proof that the fixed accept gate (swiftRecoveryProbeMatches
// LegacyRoute, parser_result_swift.go) no longer diverges from C at any of
// these counts.
func TestParitySwiftForInRangeLoopCountAgreesWithCOracle(t *testing.T) {
	for _, count := range []int{9, 10, 20} {
		source := swiftForInRangeLoopCountSource(count)
		t.Run(fmt.Sprintf("loops=%d", count), func(t *testing.T) {
			runParityCase(t, parityCase{name: "swift", source: source}, fmt.Sprintf("loops=%d", count), []byte(source))
		})
	}
}

// tree-sitter-swift 0.7.4 parses the `unsafe` expression (#576), so the witness
// file that carried the old known mismatch is clean in C and in Go, and the two
// trees are equal.
func TestSwiftUnsafeWitnessMatchesLockedC(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "grammars", "testdata", "swift_corpus", "stdlib_FloatingPointToString.swift"))
	if err != nil {
		t.Fatalf("read Swift unsafe witness: %v", err)
	}
	runParityCase(t, parityCase{name: "swift"}, "unsafe-witness", source)
}

func TestSwiftUnsafeMinimalWitnessMatchesLockedC(t *testing.T) {
	const sourceText = "let x = unsafe bar()"
	const wantSwiftGrammarCommit = "171fa3bc343233fe07f5e17205aaada33d778825"
	const wantCRuntimeVersion = "0.27.1"
	const wantCRuntimeCommit = "10eb5ac119eec9cb4267a8e035066473983f5f3a"
	const wantCGrammarRepo = "https://github.com/alex-pinkus/tree-sitter-swift"
	identity, err := COracleIdentity("swift")
	if err != nil {
		t.Fatalf("load Swift C oracle identity: %v", err)
	}
	if identity.GrammarCommit != wantSwiftGrammarCommit {
		t.Fatalf("Swift C grammar commit = %s, want %s", identity.GrammarCommit, wantSwiftGrammarCommit)
	}
	if identity.RuntimeVersion != wantCRuntimeVersion {
		t.Fatalf("Swift C runtime version = %s, want %s", identity.RuntimeVersion, wantCRuntimeVersion)
	}
	if identity.RuntimeCommit != wantCRuntimeCommit {
		t.Fatalf("Swift C runtime commit = %s, want %s", identity.RuntimeCommit, wantCRuntimeCommit)
	}
	if identity.GrammarRepo != wantCGrammarRepo {
		t.Fatalf("Swift C grammar repository = %s, want %s", identity.GrammarRepo, wantCGrammarRepo)
	}
	// The C parser.c is written from the pinned grammar.json by generator
	// v0.27.2 (parityPinnedGenerators), so its artifact hash depends on the
	// compiler of the host and is not pinned here.
	runParityCase(t, parityCase{name: "swift", source: sourceText}, "unsafe-minimal", []byte(sourceText))
}

func TestSwiftUnsafeMinimalWitnessMatchesLockedCAfterPooledRecoveryControl(t *testing.T) {
	control := []byte("func f(n: Int) -> Int {\n" +
		"  var total = 0\n" +
		"  for i in 0..<n { total += i }\n" +
		"  return total\n" +
		"}\n")
	minimal := []byte("let x = unsafe bar()")

	goLang := grammars.SwiftLanguage()
	pool := gotreesitter.NewParserPool(goLang)
	cLang, err := ParityCLanguage("swift")
	if err != nil {
		t.Fatalf("load locked Swift C parser: %v", err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatalf("set locked Swift C parser language: %v", err)
	}

	assertPooledParity := func(label string, source []byte) {
		t.Helper()
		goTree, err := pool.Parse(source)
		if err != nil {
			t.Fatalf("%s pooled Go parse: %v", label, err)
		}
		if goTree == nil || goTree.RootNode() == nil {
			t.Fatalf("%s pooled Go parser returned no tree", label)
		}
		defer goTree.Release()

		cTree := cParser.Parse(source, nil)
		if cTree == nil || cTree.RootNode() == nil {
			t.Fatalf("%s locked C parser returned no tree", label)
		}
		defer cTree.Close()
		if diff := FirstDivergenceDumpV1(goTree.RootNode(), goLang, cTree.RootNode()); diff != nil {
			t.Fatalf("%s pooled Go tree diverges from locked C: %+v", label, *diff)
		}
		inspection, err := benchfixtures.InspectGoTree(goTree.RootNode(), goLang)
		if err != nil {
			t.Fatalf("inspect %s pooled Go tree: %v", label, err)
		}
		cDigest, err := COracleDeepDigest(cTree)
		if err != nil {
			t.Fatalf("inspect %s locked C tree: %v", label, err)
		}
		if inspection.SHA256 != cDigest {
			t.Fatalf("%s pooled Go digest = %s, locked C digest = %s", label, inspection.SHA256, cDigest)
		}
	}

	assertPooledParity("for-range control", control)
	assertPooledParity("unsafe minimal witness", minimal)
}

func TestSwiftUnsafeLargeWitnessKeepsDigestAfterPooledRecoveryControl(t *testing.T) {
	control := []byte("func f(n: Int) -> Int {\n" +
		"  var total = 0\n" +
		"  for i in 0..<n { total += i }\n" +
		"  return total\n" +
		"}\n")
	large, err := os.ReadFile(filepath.Join("..", "grammars", "testdata", "swift_corpus", "stdlib_FloatingPointToString.swift"))
	if err != nil {
		t.Fatalf("read Swift unsafe witness: %v", err)
	}

	goLang := grammars.SwiftLanguage()
	pool := gotreesitter.NewParserPool(goLang)
	cLang, err := ParityCLanguage("swift")
	if err != nil {
		t.Fatalf("load locked Swift C parser: %v", err)
	}
	cParser := sitter.NewParser()
	defer cParser.Close()
	if err := cParser.SetLanguage(cLang); err != nil {
		t.Fatalf("set locked Swift C parser language: %v", err)
	}

	controlGo, err := pool.Parse(control)
	if err != nil {
		t.Fatalf("parse for-range control with pooled Go parser: %v", err)
	}
	controlC := cParser.Parse(control, nil)
	if controlC == nil || controlC.RootNode() == nil {
		controlGo.Release()
		t.Fatal("locked C parser returned no for-range control tree")
	}
	if diff := FirstDivergenceDumpV1(controlGo.RootNode(), goLang, controlC.RootNode()); diff != nil {
		controlC.Close()
		controlGo.Release()
		t.Fatalf("for-range control diverges from locked C: %+v", *diff)
	}
	controlC.Close()
	controlGo.Release()

	largeGo, err := pool.Parse(large)
	if err != nil {
		t.Fatalf("parse Swift unsafe witness with pooled Go parser: %v", err)
	}
	defer largeGo.Release()
	largeC := cParser.Parse(large, nil)
	if largeC == nil || largeC.RootNode() == nil {
		t.Fatal("locked C parser returned no Swift unsafe witness tree")
	}
	defer largeC.Close()
	runtime := largeGo.ParseRuntime()
	if runtime.StopReason != gotreesitter.ParseStopAccepted || runtime.Truncated {
		t.Fatalf("Swift parse did not accept: stop=%s truncated=%t nodes=%d", runtime.StopReason, runtime.Truncated, runtime.NodesAllocated)
	}
	if diff := FirstDivergenceDumpV1(largeGo.RootNode(), goLang, largeC.RootNode()); diff != nil {
		t.Fatalf("Swift unsafe witness diverges from locked C after the pooled control: %+v", *diff)
	}
	inspection, err := benchfixtures.InspectGoTree(largeGo.RootNode(), goLang)
	if err != nil {
		t.Fatalf("inspect pooled Swift unsafe witness: %v", err)
	}
	cDigest, err := COracleDeepDigest(largeC)
	if err != nil {
		t.Fatalf("inspect locked C Swift unsafe witness: %v", err)
	}
	if inspection.SHA256 != cDigest {
		t.Fatalf("pooled Swift unsafe witness digest = %s, locked C digest = %s", inspection.SHA256, cDigest)
	}
	controlAgain, err := pool.Parse(control)
	if err != nil {
		t.Fatalf("parse for-range control after the large witness: %v", err)
	}
	defer controlAgain.Release()
	if got := controlAgain.ParseRuntime().CRecoverEOFFallbacks; got != 0 {
		t.Fatalf("EOF fallback count leaked into the next parse: %d", got)
	}
}
