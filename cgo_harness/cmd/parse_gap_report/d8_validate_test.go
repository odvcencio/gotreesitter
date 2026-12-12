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
	cand := editCandidate{start: 1, oldEnd: 2, replacement: []byte{'('}}
	resolved := resolvedEdit{
		EditedSource: edited,
		Candidate:    cand,
		InputEdit:    cand.inputEdit(source, edited),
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

// d8ErrorBody is the edited text of the committed JavaScript split witness.
// Its fresh parse has an error, and TestValidateResolvedEditD8ErrorSplit
// already requires Go's fresh tree of it to equal pinned C's.
const d8ErrorBody = "f(nction f() { while(true) { do x++; while(false); } return 1; }\n"

// TestValidateD8ErrorHalfRootStartsAfterLeadingPadding pins the coverage rule
// of the error half against pinned C: the root starts after its leading
// padding (C/tree.c:55-56), and leading whitespace and a UTF-8 byte order
// mark at byte 0 are padding (C/lexer.c:438-441). A Go root that equals C's
// root must pass; a root whose start or end differs from C's must fail.
func TestValidateD8ErrorHalfRootStartsAfterLeadingPadding(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("javascript", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(javascript): %v", err)
	}
	defer r.close()

	parse := func(t *testing.T, src []byte) (*gotreesitter.Node, *sitter.Node) {
		t.Helper()
		goTree, err := parseGo(r, src)
		if err != nil || goTree == nil || goTree.RootNode() == nil {
			t.Fatalf("precondition: Go fresh parse of %q failed: %v", src, err)
		}
		t.Cleanup(func() { goTree.Release() })
		cTree := r.c.Parse(src, nil)
		if cTree == nil || cTree.RootNode() == nil {
			t.Fatalf("precondition: C fresh parse of %q returned nil", src)
		}
		t.Cleanup(func() { cTree.Close() })
		return goTree.RootNode(), cTree.RootNode()
	}

	cases := []struct {
		name      string
		prefix    string
		wantStart uint32
	}{
		{"leading newline", "\n", 1},
		{"byte order mark", "\xef\xbb\xbf", 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			padded := []byte(tc.prefix + d8ErrorBody)
			bare := []byte(d8ErrorBody)
			goRoot, cRoot := parse(t, padded)
			goBare, cBare := parse(t, bare)

			// Preconditions: the case must exercise leading padding on an error tree.
			if uint32(cRoot.StartByte()) != tc.wantStart {
				t.Fatalf("precondition: C root starts at byte %d, want %d", cRoot.StartByte(), tc.wantStart)
			}
			if goRoot.StartByte() != tc.wantStart {
				t.Fatalf("precondition: Go root starts at byte %d, want %d", goRoot.StartByte(), tc.wantStart)
			}
			if int(goRoot.EndByte()) != len(padded) {
				t.Fatalf("precondition: Go root ends at byte %d, want %d", goRoot.EndByte(), len(padded))
			}
			if !goRoot.HasError() || !cRoot.HasError() {
				t.Fatalf("precondition: want an error tree, go=%v c=%v", goRoot.HasError(), cRoot.HasError())
			}
			if diff := cgoharness.FirstDivergenceDumpV1(goRoot, r.goLang, cRoot); diff != nil {
				t.Fatalf("precondition: Go fresh != C fresh: %+v", diff)
			}
			if goBare.StartByte() != 0 || cBare.StartByte() != 0 {
				t.Fatalf("precondition: unpadded roots start at go=%d c=%d, want 0", goBare.StartByte(), cBare.StartByte())
			}

			// Passing case: the Go root equals C's root, which starts after the padding.
			if err := validateD8ErrorHalf(goRoot, goRoot, r.goLang, cRoot, cRoot, len(padded)); err != nil {
				t.Fatalf("validateD8ErrorHalf on a root that equals C's: %v, want nil", err)
			}

			// Failing case: C's root starts at byte 0, the Go root does not.
			if err := validateD8ErrorHalf(goRoot, goRoot, r.goLang, cBare, cRoot, len(padded)); err == nil || !strings.Contains(err.Error(), "(D8 error)") || !strings.Contains(err.Error(), "does not cover") {
				t.Fatalf("root start differs from C's: err = %v, want a D8 error that says the root does not cover", err)
			}
			// Failing case: the root ends before the stated input length.
			if err := validateD8ErrorHalf(goRoot, goRoot, r.goLang, cRoot, cRoot, len(padded)+1); err == nil || !strings.Contains(err.Error(), "(D8 error)") || !strings.Contains(err.Error(), "does not cover") {
				t.Fatalf("root end differs from the input length: err = %v, want a D8 error that says the root does not cover", err)
			}
			// Failing case: the Go root starts at byte 0, C's root starts after the padding.
			if err := validateD8ErrorHalf(goBare, goBare, r.goLang, cRoot, cRoot, len(bare)); err == nil || !strings.Contains(err.Error(), "(D8 error)") {
				t.Fatalf("Go root at byte 0 against a padded C root: err = %v, want a D8 error", err)
			}
		})
	}
}

// TestValidateResolvedEditD8ErrorStepLeadingNewline runs the D8 error half
// end to end on an error step whose source starts with a newline. Pinned C
// starts the root after leading padding (C/tree.c:55-56), so both roots start
// at byte 1 and the step must validate.
func TestValidateResolvedEditD8ErrorStepLeadingNewline(t *testing.T) {
	t.Chdir("../..")
	r, err := runnerForLanguage("javascript", registryEntries(), map[string]*runner{}, 0)
	if err != nil {
		t.Fatalf("runnerForLanguage(javascript): %v", err)
	}
	defer r.close()
	if !errReuseCertifiedForTest(r) {
		t.Fatalf("precondition: javascript grammar certificate does not carry ErrReuse")
	}

	source := []byte("\nfunction f() { while(true) { do x++; while(false); } return 1; }\n")
	edited := []byte("\nf(nction f() { while(true) { do x++; while(false); } return 1; }\n")
	cand := editCandidate{start: 2, oldEnd: 3, replacement: []byte{'('}}
	resolved := resolvedEdit{EditedSource: edited, Candidate: cand, InputEdit: cand.inputEdit(source, edited)}
	if got := applyEdit(source, cand); string(got) != string(edited) {
		t.Fatalf("precondition: applyEdit = %q, want %q", got, edited)
	}

	cOld := r.c.Parse(source, nil)
	if cOld == nil {
		t.Fatal("precondition: C old parse returned nil")
	}
	se := d8TestSitterEdit(source, edited, 2, 3, []byte{'('})
	cOld.Edit(&se)
	cIncTree := r.c.Parse(edited, cOld)
	cOld.Close()
	if cIncTree == nil || cIncTree.RootNode() == nil {
		t.Fatal("precondition: C incremental parse returned nil")
	}
	defer cIncTree.Close()
	cFreshTree := r.c.Parse(edited, nil)
	if cFreshTree == nil || cFreshTree.RootNode() == nil {
		t.Fatal("precondition: C fresh parse returned nil")
	}
	defer cFreshTree.Close()

	goOld, err := parseGo(r, source)
	if err != nil || goOld == nil || goOld.RootNode() == nil {
		t.Fatalf("precondition: Go old parse: %v", err)
	}
	goOld.Edit(cand.inputEdit(source, edited))
	incTree, _, _, err := parseGoIncremental(r, edited, goOld)
	goOld.Release()
	if err != nil || incTree == nil || incTree.RootNode() == nil {
		t.Fatalf("precondition: Go incremental parse: %v", err)
	}
	defer incTree.Release()
	freshTree, err := parseGo(r, edited)
	if err != nil || freshTree == nil || freshTree.RootNode() == nil {
		t.Fatalf("precondition: Go fresh parse: %v", err)
	}
	defer freshTree.Release()

	// Preconditions, computed independently of validateResolvedEdit.
	if got := cIncTree.RootNode().StartByte(); got != 1 {
		t.Fatalf("precondition: C incremental root starts at byte %d, want 1", got)
	}
	if got := incTree.RootNode().StartByte(); got != 1 {
		t.Fatalf("precondition: Go incremental root starts at byte %d, want 1", got)
	}
	if !incTree.RootNode().HasError() {
		t.Fatal("precondition: Go incremental tree has no error, want an error step")
	}
	if diff := cgoharness.FirstDivergenceDumpV1(incTree.RootNode(), r.goLang, cIncTree.RootNode()); diff != nil {
		t.Fatalf("precondition: Go incremental != C incremental: %+v", diff)
	}
	if diff := cgoharness.FirstDivergenceDumpV1(freshTree.RootNode(), r.goLang, cFreshTree.RootNode()); diff != nil {
		t.Fatalf("precondition: Go fresh != C fresh: %+v", diff)
	}
	t.Logf("C incremental equals C fresh: %v", reflect.DeepEqual(cgoharness.DumpV1FromC(cIncTree.RootNode()).Nodes, cgoharness.DumpV1FromC(cFreshTree.RootNode()).Nodes))

	if err := validateResolvedEdit(r, source, resolved); err != nil {
		t.Fatalf("validateResolvedEdit on a leading-newline error step: %v, want nil", err)
	}
}
