package scanmode

import (
	"reflect"
	"testing"
)

type otherLexer struct{}

func (otherLexer) Lookahead() rune { return 'x' }

func TestRegisterScannerNilPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("RegisterScanner(nil, ...) did not panic")
		}
	}()
	RegisterScanner(nil, nil, func(any) (any, []byte, bool) {
		return nil, nil, true
	})
}

func TestLookupNilConsistentWithBindNil(t *testing.T) {
	reg, ok := Lookup(nil)
	if ok {
		t.Fatal("Lookup(nil) ok = true, want false")
	}
	if !reflect.DeepEqual(reg, Registered{}) {
		t.Fatalf("Lookup(nil) = %#v, want Registered{}", reg)
	}

	bindReg, bindOK := Bind(nil)
	if bindOK {
		t.Fatal("Bind(nil) ok = true, want false")
	}
	if !reflect.DeepEqual(bindReg, Registered{}) {
		t.Fatalf("Bind(nil) = %#v, want Registered{}", bindReg)
	}
	if ok != bindOK || !reflect.DeepEqual(reg, bindReg) {
		t.Fatalf("Lookup(nil) = (%#v, %v), Bind(nil) = (%#v, %v); want consistent",
			reg, ok, bindReg, bindOK)
	}
}

// TestReadsOfAnotherLexerType: a lexer that is not the runtime's own answers with its Lookahead.
func TestReadsOfAnotherLexerType(t *testing.T) {
	lexer := otherLexer{}
	if AtEOF(lexer) {
		t.Error("AtEOF = true at the character x")
	}
	if got := CLookahead(lexer); got != 'x' {
		t.Errorf("CLookahead = %d, want %d", got, 'x')
	}
	if AtRangeStart(lexer) {
		t.Error("AtRangeStart = true, want false: this type has no ranges")
	}
}
