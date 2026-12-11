package lexbuild

import "testing"

// Reference: tree-sitter CLI 0.27.1 `generate --abi 15` on this grammar
// (one rule: RESERVED(global, PREC("undeclared", "a")), empty precedences,
// reserved {"global": []}) accepts it (exit 0), while the same PREC without
// RESERVED fails with "Undeclared precedence 'undeclared' in rule 'source'".
// Go's validatePrecedences likewise does not walk into RReserved, so it
// accepts. Per the parity rule this pins agreement; do not add the walk.
func TestPrepareReservedUndeclaredPrecedenceAccepted(t *testing.T) {
	grammar := []byte(`{"name":"t","precedences":[],"reserved":{"global":[]},"rules":{"source":{"type":"RESERVED","context_name":"global","content":{"type":"PREC","value":"undeclared","content":{"type":"STRING","value":"a"}}}}}`)
	if _, err := Prepare(grammar); err != nil {
		t.Fatalf("Prepare rejected RESERVED-wrapped undeclared precedence (CLI 0.27.1 accepts): %v", err)
	}
	// Control: without RESERVED, both the CLI and Go report the undeclared
	// precedence.
	control := []byte(`{"name":"t","precedences":[],"reserved":{"global":[]},"rules":{"source":{"type":"PREC","value":"undeclared","content":{"type":"STRING","value":"a"}}}}`)
	if _, err := Prepare(control); err == nil {
		t.Fatal("Prepare accepted bare undeclared precedence, want error")
	} else if got, want := err.Error(), "Undeclared precedence 'undeclared' in rule 'source'"; got != want {
		t.Fatalf("control error = %q, want %q", got, want)
	}
}
