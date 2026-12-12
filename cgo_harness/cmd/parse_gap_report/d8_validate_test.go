//go:build cgo && treesitter_c_parity

package main

import (
	"reflect"
	"strings"
	"testing"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"

	cgoharness "github.com/odvcencio/gotreesitter/cgo_harness"
	"github.com/odvcencio/gotreesitter/internal/ccore/certified"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

func d8TestSitterEdit(source, edited []byte, start, oldEnd int, repl []byte) sitter.InputEdit {
	cand := editCandidate{start: start, oldEnd: oldEnd, replacement: repl}
	e := cand.inputEdit(source, edited)
	return sitter.InputEdit{
		StartByte: uint(e.StartByte), OldEndByte: uint(e.OldEndByte), NewEndByte: uint(e.NewEndByte),
		StartPosition:  sitter.Point{Row: uint(e.StartPoint.Row), Column: uint(e.StartPoint.Column)},
		OldEndPosition: sitter.Point{Row: uint(e.OldEndPoint.Row), Column: uint(e.OldEndPoint.Column)},
		NewEndPosition: sitter.Point{Row: uint(e.NewEndPoint.Row), Column: uint(e.NewEndPoint.Column)},
	}
}

// TestValidateResolvedEditD8ErrorSplit pins D8's error half: from a fresh old
// tree, one edit served incrementally on an ErrReuse grammar may legitimately
// differ from the fresh Go parse when pinned C's incremental and fresh
// results also differ. The witness was found by a bounded search with the C
// oracle over the ErrReuse corpus languages (JavaScript here).
func TestValidateResolvedEditD8ErrorSplit(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("javascript", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(javascript): %v", err)
	}
	defer r.close()
	if !errReuseCertifiedForTest(r) {
		t.Fatalf("precondition: javascript grammar certificate does not carry ErrReuse")
	}

	source := []byte("function f() { while(true) { do x++; while(false); } return 1; }\n")
	edited := []byte("f(nction f() { while(true) { do x++; while(false); } return 1; }\n")
	resolved := resolvedEdit{
		EditedSource: edited,
		Candidate:    editCandidate{start: 1, oldEnd: 2, replacement: []byte{'('}},
	}

	// Preconditions, computed independently of validateResolvedEdit, so the
	// test fails instead of passing vacuously if the witness stops splitting.
	cOld := r.c.Parse(source, nil)
	if cOld == nil {
		t.Fatal("precondition: C old parse returned nil")
	}
	se := d8TestSitterEdit(source, edited, 1, 2, []byte{'('})
	cOld.Edit(&se)
	cIncTree := r.c.Parse(edited, cOld)
	cOld.Close()
	if cIncTree == nil {
		t.Fatal("precondition: C incremental parse returned nil")
	}
	defer cIncTree.Close()
	cFreshTree := r.c.Parse(edited, nil)
	if cFreshTree == nil {
		t.Fatal("precondition: C fresh parse returned nil")
	}
	defer cFreshTree.Close()
	if reflect.DeepEqual(cgoharness.DumpV1FromC(cIncTree.RootNode()).Nodes, cgoharness.DumpV1FromC(cFreshTree.RootNode()).Nodes) {
		t.Fatal("precondition: C incremental and fresh digests are equal, want a D8 split witness")
	}
	if !cIncTree.RootNode().HasError() {
		t.Fatal("precondition: C incremental tree has no error, want an error step")
	}

	goOld, err := parseGo(r, source)
	if err != nil {
		t.Fatal(err)
	}
	oldErr := goOld.RootNode().HasError()
	goOld.Edit(resolved.Candidate.inputEdit(source, edited))
	incTree, profile, _, err := parseGoIncremental(r, edited, goOld)
	goOld.Release()
	if err != nil || incTree == nil {
		t.Fatalf("precondition: Go incremental parse: %v", err)
	}
	defer incTree.Release()
	if profile.ReuseUnsupported || !profile.OldTreeReuseRoute {
		t.Fatalf("precondition: reparse was not served incrementally (route=%v unsupported=%v reason=%q)", profile.OldTreeReuseRoute, profile.ReuseUnsupported, profile.ReuseUnsupportedReason)
	}
	freshTree, err := parseGo(r, edited)
	if err != nil {
		t.Fatal(err)
	}
	defer freshTree.Release()
	if incTree.RootNode().SExpr(r.goLang) == freshTree.RootNode().SExpr(r.goLang) {
		t.Fatal("precondition: Go incremental SExpr equals Go fresh SExpr, want a split")
	}
	if !oldErr && !incTree.RootNode().HasError() && !cIncTree.RootNode().HasError() {
		t.Fatal("precondition: no error trigger (old/inc/C-inc all clean)")
	}
	if diff := cgoharness.FirstDivergenceDumpV1(incTree.RootNode(), r.goLang, cIncTree.RootNode()); diff != nil {
		t.Fatalf("precondition: Go incremental != C incremental: %+v", diff)
	}
	if diff := cgoharness.FirstDivergenceDumpV1(freshTree.RootNode(), r.goLang, cFreshTree.RootNode()); diff != nil {
		t.Fatalf("precondition: Go fresh != C fresh: %+v", diff)
	}

	if err := validateResolvedEdit(r, source, resolved); err != nil {
		t.Fatalf("validateResolvedEdit on D8 error-split witness: %v, want nil", err)
	}
}

func errReuseCertifiedForTest(r *runner) bool {
	if r == nil || r.goLang == nil {
		return false
	}
	sha, ok := r.goLang.GrammarBlobSHA256()
	return ok && certified.Blobs[sha].Modes&certified.ErrReuse != 0
}

// TestValidateD8ErrorHalfRejectsTamperedExpectations shows the error half
// rejects as well as accepts: swapping a C expectation must fail.
func TestValidateD8ErrorHalfRejectsTamperedExpectations(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("javascript", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(javascript): %v", err)
	}
	defer r.close()

	source := []byte("function f() { while(true) { do x++; while(false); } return 1; }\n")
	edited := []byte("f(nction f() { while(true) { do x++; while(false); } return 1; }\n")
	cand := editCandidate{start: 1, oldEnd: 2, replacement: []byte{'('}}

	cOld := r.c.Parse(source, nil)
	if cOld == nil {
		t.Fatal("C old parse returned nil")
	}
	se := d8TestSitterEdit(source, edited, 1, 2, []byte{'('})
	cOld.Edit(&se)
	cIncTree := r.c.Parse(edited, cOld)
	cOld.Close()
	if cIncTree == nil {
		t.Fatal("C incremental parse returned nil")
	}
	defer cIncTree.Close()
	cFreshTree := r.c.Parse(edited, nil)
	if cFreshTree == nil {
		t.Fatal("C fresh parse returned nil")
	}
	defer cFreshTree.Close()
	if reflect.DeepEqual(cgoharness.DumpV1FromC(cIncTree.RootNode()).Nodes, cgoharness.DumpV1FromC(cFreshTree.RootNode()).Nodes) {
		t.Fatal("precondition: C incremental and fresh trees are equal, want a split witness")
	}

	goOld, err := parseGo(r, source)
	if err != nil {
		t.Fatal(err)
	}
	goOld.Edit(cand.inputEdit(source, edited))
	incTree, _, _, err := parseGoIncremental(r, edited, goOld)
	goOld.Release()
	if err != nil || incTree == nil {
		t.Fatalf("Go incremental parse: %v", err)
	}
	defer incTree.Release()
	freshTree, err := parseGo(r, edited)
	if err != nil {
		t.Fatal(err)
	}
	defer freshTree.Release()

	if err := validateD8ErrorHalf(incTree.RootNode(), freshTree.RootNode(), r.goLang, cIncTree.RootNode(), cFreshTree.RootNode(), len(edited)); err != nil {
		t.Fatalf("validateD8ErrorHalf with correct C expectations: %v, want nil", err)
	}
	if err := validateD8ErrorHalf(incTree.RootNode(), freshTree.RootNode(), r.goLang, cFreshTree.RootNode(), cFreshTree.RootNode(), len(edited)); err == nil || !strings.Contains(err.Error(), "(D8 error)") || !strings.Contains(err.Error(), "C incremental") {
		t.Fatalf("validateD8ErrorHalf with tampered C incremental expectation err = %v, want D8 error naming C incremental", err)
	}
	if err := validateD8ErrorHalf(incTree.RootNode(), freshTree.RootNode(), r.goLang, cIncTree.RootNode(), cIncTree.RootNode(), len(edited)); err == nil || !strings.Contains(err.Error(), "(D8 error)") || !strings.Contains(err.Error(), "C fresh") {
		t.Fatalf("validateD8ErrorHalf with tampered C fresh expectation err = %v, want D8 error naming C fresh", err)
	}
}

// TestValidateCleanRejectsRangeOnlyDifference shows the clean half is
// stronger than the old SExpr comparison: trees with the same SExpr but
// different byte ranges must be rejected.
func TestValidateCleanRejectsRangeOnlyDifference(t *testing.T) {
	lang := grammars.GoLanguage()
	parser := gotreesitter.NewParser(lang)
	parse := func(src string) *gotreesitter.Tree {
		tree, err := parser.Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tree.Release() })
		return tree
	}
	a := parse("package p\nfunc f() { return 1 }\n")
	b := parse("package p\nfunc f() { return  1 }\n")
	if a.RootNode().SExpr(lang) != b.RootNode().SExpr(lang) {
		t.Fatal("precondition: SExpr differs, want a range-only difference")
	}
	if reflect.DeepEqual(cgoharness.DumpV1FromGo(a.RootNode(), lang).Nodes, cgoharness.DumpV1FromGo(b.RootNode(), lang).Nodes) {
		t.Fatal("precondition: DumpV1 nodes are equal, want a range-only difference")
	}
	if err := validateCleanIncrementalEqualsFresh(a.RootNode(), a.RootNode(), lang); err != nil {
		t.Fatalf("validateCleanIncrementalEqualsFresh identical trees: %v, want nil", err)
	}
	if err := validateCleanIncrementalEqualsFresh(a.RootNode(), b.RootNode(), lang); err == nil || !strings.Contains(err.Error(), "(D8 clean)") {
		t.Fatalf("validateCleanIncrementalEqualsFresh range-only difference err = %v, want D8 clean error", err)
	}
}
