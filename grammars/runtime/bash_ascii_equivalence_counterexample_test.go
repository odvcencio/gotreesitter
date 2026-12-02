//go:build !grammar_subset || grammar_subset_bash

package grammarruntime

import (
	"bytes"
	"reflect"
	"testing"

	gts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

func TestBashASCIIDigitEquivalenceCounterexamples(t *testing.T) {
	sc := BashExternalScanner{}
	t.Run("variable_name_zero", func(t *testing.T) {
		var valid [bshTokErrorRecovery + 1]bool
		valid[bshTokVariableName] = true
		zeroSource, oneSource := []byte("0:"), []byte("1:")
		zero := scanner.NewHostLexer[*gts.ExternalLexer](zeroSource, 0, 0, 0)
		one := scanner.NewHostLexer[*gts.ExternalLexer](oneSource, 0, 0, 0)
		zeroState, oneState := sc.Create(), sc.Create()
		defer sc.Destroy(zeroState)
		defer sc.Destroy(oneState)
		zeroOK := sc.Scan(zeroState, zero, valid[:])
		oneOK := sc.Scan(oneState, one, valid[:])
		if zeroOK || !oneOK {
			t.Fatalf("variable-name outcomes zero=%t one=%t", zeroOK, oneOK)
		}
		if _, ok := scanner.ResultOf(zero); ok {
			t.Fatal("rejected zero published a token")
		}
		token, ok := scanner.ResultOf(one)
		if !ok || gts.Symbol(token.Symbol) != bshDefaultSymTable[bshTokVariableName] || token.StartByte != 0 || token.EndByte != 1 || token.StartPoint != (scanner.Point{}) || token.EndPoint != (scanner.Point{Column: 1}) {
			t.Fatalf("accepted variable-name token: %+v, present=%t", token, ok)
		}
		if zero.Column() != 1 || one.Column() != 1 || zero.Lookahead() != ':' || one.Lookahead() != ':' {
			t.Fatal("unexpected failure/success cursor")
		}
		// Equalize source storage only after scanning. Every other lexer field
		// remains available to distinguish marks and result publication.
		copy(zeroSource, oneSource)
		if reflect.DeepEqual(zero, one) {
			t.Fatal("different scan outcomes had identical lexer observations")
		}
	})
	t.Run("heredoc_delimiter", func(t *testing.T) {
		var valid [bshTokErrorRecovery + 1]bool
		valid[bshTokHeredocEnd] = true
		zeroState := &bshState{heredocs: []bshHeredoc{{started: true, delimiter: []byte("0")}}}
		oneState := &bshState{heredocs: []bshHeredoc{{started: true, delimiter: []byte("0")}}}
		zeroSource, oneSource := []byte("0\n"), []byte("1\n")
		zero := scanner.NewHostLexer[*gts.ExternalLexer](zeroSource, 0, 0, 0)
		one := scanner.NewHostLexer[*gts.ExternalLexer](oneSource, 0, 0, 0)
		zeroOK := sc.Scan(zeroState, zero, valid[:])
		oneOK := sc.Scan(oneState, one, valid[:])
		if !zeroOK || oneOK {
			t.Fatalf("heredoc outcomes zero=%t one=%t", zeroOK, oneOK)
		}
		token, ok := scanner.ResultOf(zero)
		if !ok || gts.Symbol(token.Symbol) != bshDefaultSymTable[bshTokHeredocEnd] || token.StartByte != 0 || token.EndByte != 1 || token.EndPoint != (scanner.Point{Column: 1}) {
			t.Fatalf("heredoc token: %+v", token)
		}
		if _, ok := scanner.ResultOf(one); ok {
			t.Fatal("mismatched delimiter published a token")
		}
		if zero.Column() != 1 || zero.Lookahead() != '\n' || one.Column() != 0 || one.Lookahead() != '1' {
			t.Fatal("heredoc comparison used unexpected cursor")
		}
		var zeroWire, oneWire [128]byte
		zeroN := sc.Serialize(zeroState, zeroWire[:])
		oneN := sc.Serialize(oneState, oneWire[:])
		if bytes.Equal(zeroWire[:zeroN], oneWire[:oneN]) {
			t.Fatal("heredoc match failed to distinguish final scanner state")
		}
		copy(zeroSource, oneSource)
		if reflect.DeepEqual(zero, one) {
			t.Fatal("heredoc cursor/result observations are identical")
		}
	})
}
