//go:build !grammar_subset

package grammarruntime

import (
	"bytes"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

func TestScannerZeroAlloc(t *testing.T) {
	lx := newPortParityLexer(nil, 0, 0, 0)
	raw := scanner.UnwrapHostLexer(lx)

	t.Run("scala", func(t *testing.T) {
		src := []byte("finally")
		var buf [8]byte
		if allocs := testing.AllocsPerRun(100, func() {
			raw.Reset(src, 0, 0, 0)
			if !scaWordIsExpressionTail(lx) {
				t.Fatal("expected finally to be an expression tail")
			}
			raw.Reset(src, 0, 0, 0)
			w, n, _ := scaReadWord(lx, buf[:0])
			if n != 7 || string(w) != "finally" {
				t.Fatalf("scaReadWord = (%q, %d), want (\"finally\", 7)", string(w), n)
			}
		}); allocs != 0 {
			t.Fatalf("scala allocs = %v, want 0", allocs)
		}
	})

	t.Run("xml", func(t *testing.T) {
		const startSym, endSym, errSym = gotreesitter.Symbol(1), gotreesitter.Symbol(2), gotreesitter.Symbol(3)
		src := []byte("element")
		st := &xmlScannerState{tags: [][]byte{make([]byte, 0, 16)}}
		st.tags = st.tags[:0]
		if allocs := testing.AllocsPerRun(100, func() {
			st.tags = st.tags[:0]
			raw.Reset(src, 0, 0, 0)
			if !xmlScanStartTagName(st, lx, startSym) {
				t.Fatal("xmlScanStartTagName returned false")
			}
			raw.Reset(src, 0, 0, 0)
			if !xmlScanEndTagName(st, lx, endSym, errSym) {
				t.Fatal("xmlScanEndTagName returned false")
			}
		}); allocs != 0 {
			t.Fatalf("xml allocs = %v, want 0", allocs)
		}

		// >64-byte tag name must grow cleanly past the stack buffer.
		longName := []byte(strings.Repeat("a", 80))
		stLong := &xmlScannerState{}
		raw.Reset(longName, 0, 0, 0)
		if !xmlScanStartTagName(stLong, lx, startSym) {
			t.Fatal("long xmlScanStartTagName returned false")
		}
		if len(stLong.tags) != 1 || !bytes.Equal(stLong.tags[0], longName) {
			t.Fatalf("long tag = %q, want %d 'a's", stLong.tags, len(longName))
		}
		raw.Reset(longName, 0, 0, 0)
		if !xmlScanEndTagName(stLong, lx, endSym, errSym) {
			t.Fatal("long xmlScanEndTagName returned false")
		}
	})

	t.Run("sql", func(t *testing.T) {
		matchSrc := []byte("tag$rest")
		mismatchSrc := []byte("txg$rest")
		nulSrc := []byte{'t', 0, 'g'}
		tagBytes := []byte("tag")
		if allocs := testing.AllocsPerRun(100, func() {
			raw.Reset(matchSrc, 0, 0, 0)
			if !scanSqlDollarEndTag(lx, tagBytes) {
				t.Fatal("expected match")
			}
			raw.Reset(mismatchSrc, 0, 0, 0)
			if scanSqlDollarEndTag(lx, tagBytes) {
				t.Fatal("expected mismatch")
			}
			raw.Reset(matchSrc, 0, 0, 0)
			if !scanSqlDollarEndTag(lx, nil) {
				t.Fatal("expected empty tag match")
			}
			raw.Reset(nulSrc, 0, 0, 0)
			if scanSqlDollarEndTag(lx, tagBytes) {
				t.Fatal("expected NUL early stop")
			}
		}); allocs != 0 {
			t.Fatalf("sql allocs = %v, want 0", allocs)
		}

		// Verify exact lexer advancement on mismatch, empty, and NUL early stop.
		raw.Reset(mismatchSrc, 0, 0, 0)
		if scanSqlDollarEndTag(lx, tagBytes) {
			t.Fatal("expected mismatch")
		}
		if got := lx.Lookahead(); got != '$' {
			t.Fatalf("after mismatch lookahead = %q, want '$' (advanced all len(tag) chars)", got)
		}
		raw.Reset(matchSrc, 0, 0, 0)
		if !scanSqlDollarEndTag(lx, nil) {
			t.Fatal("expected empty tag match")
		}
		if got := lx.Lookahead(); got != 't' {
			t.Fatalf("after empty tag lookahead = %q, want 't'", got)
		}
		raw.Reset(nulSrc, 0, 0, 0)
		if scanSqlDollarEndTag(lx, tagBytes) {
			t.Fatal("expected NUL early stop")
		}
		if got := lx.Lookahead(); got != 0 {
			t.Fatalf("after NUL early stop lookahead = %d, want 0", got)
		}
	})

	t.Run("kotlin", func(t *testing.T) {
		matchSrc := []byte("private constructor")
		mismatchSrc := []byte("other constructor")
		longSrc := []byte(strings.Repeat("x", 24) + " constructor")
		if allocs := testing.AllocsPerRun(100, func() {
			raw.Reset(matchSrc, 0, 0, 0)
			if !kotlinCheckModifierThenConstructor(lx) {
				t.Fatal("expected modifier+constructor match")
			}
			raw.Reset(mismatchSrc, 0, 0, 0)
			if kotlinCheckModifierThenConstructor(lx) {
				t.Fatal("expected mismatch")
			}
			raw.Reset(longSrc, 0, 0, 0)
			if kotlinCheckModifierThenConstructor(lx) {
				t.Fatal("expected >19-char word mismatch")
			}
		}); allocs != 0 {
			t.Fatalf("kotlin allocs = %v, want 0", allocs)
		}
		// Verify 19-char cap stops without advancing past char 19.
		raw.Reset(longSrc, 0, 0, 0)
		if kotlinCheckModifierThenConstructor(lx) {
			t.Fatal("expected >19-char word mismatch")
		}
		if got := lx.Column(); got != 19 {
			t.Fatalf("after >19-char word column = %d, want 19", got)
		}
	})
}
