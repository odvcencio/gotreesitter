package gotreesitter

import (
	"bytes"
	"testing"
)

func TestTokenInvariantLookaheadGoControl(t *testing.T) {
	testTokenInvariantGoControl(t, "1", "int_literal")
}

func TestTokenInvariantLookaheadGoFloatControl(t *testing.T) {
	testTokenInvariantGoControl(t, "0e1", "float_literal")
}

func testTokenInvariantGoControl(t *testing.T, value, nodeType string) {
	p := NewParser(derivedTablesTestLanguage(t))
	p.SetAdmissionCandidateRoute(false)
	source := []byte("package p\nfunc f() { _ = " + value + " }\n")
	old, err := p.Parse(source)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { old.Release() }()
	root := old.RootNode()
	if old.tokenInvariantReadSpan == 0 {
		t.Fatalf("full parse did not capture lexical coverage: stop=%s stacks=%d recovery=%t deferred=%t", old.rawParseRuntime().StopReason, old.rawParseRuntime().MaxStacksSeen, old.rawParseRuntime().CRecoveryEnteredErrorState, old.hasDeferredResultCompatibility())
	}
	for _, replacement := range []string{"2", "1", "2"} {
		valueStart := bytes.Index(source, []byte("_ = ")) + 4
		offset := valueStart + len(value) - 1
		edited, edit := compactExecutionEdit(source, offset, offset+1, replacement)
		old.Edit(edit)
		next, profile, err := p.ParseIncrementalProfiled(edited, old)
		if err != nil {
			t.Fatal(err)
		}
		old.Release()
		old = next
		if next.RootNode() != root || profile.ReparseNanos != 0 || profile.NewNodesAllocated != 0 {
			t.Fatalf("ordinary literal edit lost its fast path: same_root=%t profile=%+v", next.RootNode() == root, profile)
		}
		if profile.TokenInvariantDependencyChecks != 1 || next.tokenInvariantReadSpan == 0 {
			t.Fatal("ordinary literal reuse did not execute and retain its lexical proof")
		}
		if next.RootNode().HasError() || profile.ReusedBytes != uint64(len(edited)) {
			t.Fatal("ordinary literal edit lost its complete valid tree")
		}
		literal := compactExecutionNode(next.RootNode(), p.language, nodeType, uint32(valueStart))
		if literal == nil || literal.Text(edited) != string(edited[valueStart:offset+1]) {
			t.Fatal("literal text was not updated")
		}
		source = edited
	}
}
