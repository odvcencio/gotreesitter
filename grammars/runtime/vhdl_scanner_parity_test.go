//go:build !grammar_subset || grammar_subset_vhdl

package grammarruntime

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

// TestVhdlScannerParityReproducers pins C/src/scanner.c and C/src/TokenTree.inc
// behavior in C-faithful mode and checks empty and no-final-newline inputs.
func TestVhdlScannerParityReproducers(t *testing.T) {
	sc := vhdlExternalScanner{}

	t.Run("12-byte-c-struct-state-layout", func(t *testing.T) {
		// C/src/scanner.c:31-36, :92-102: 12-byte struct memcpy.
		p := sc.Create()
		want := make([]byte, 12)
		want[0] = 1                                                    // is_in_directive
		want[1] = 1                                                    // is_block_comment
		want[2], want[3] = 0xaa, 0xbb                                  // preserved padding bytes
		binary.LittleEndian.PutUint32(want[4:8], vhdlBASE_SPECIFIER_HEX) // bit_string_base
		binary.LittleEndian.PutUint32(want[8:12], 16)                  // base
		sc.Deserialize(p, want)
		buf := make([]byte, 32)
		got := buf[:sc.Serialize(p, buf)]
		if !bytes.Equal(got, want) {
			t.Fatalf("Serialize() = %x, want %x", got, want)
		}
		// Partial deserialize preserves trailing bytes (C/src/scanner.c:101).
		sc.Deserialize(p, []byte{0})
		got2 := buf[:sc.Serialize(p, buf)]
		want[0] = 0
		if !bytes.Equal(got2, want) {
			t.Fatalf("after 1-byte Deserialize: %x, want %x", got2, want)
		}
	})

	t.Run("underscore-prefix-identifier-expecting-letter", func(t *testing.T) {
		// C/src/TokenTree.inc:102-109 attaches IDENTIFIER_EXPECTING_LETTER on
		// the '_' node itself, so "std_foo" resolves to IDENTIFIER.
		p := sc.Create()
		valid := make([]bool, vhdlTokenCount)
		valid[vhdlIDENTIFIER] = true
		lx := newPortParityLexer([]byte("std_foo "), 0, 0, 0)
		portInstallObserver(lx)
		r := portObserve(lx, sc.Scan(p, lx, valid))
		if !r.ok || r.sym != vhdlDefaultSymTable[vhdlIDENTIFIER] || r.end != 7 {
			t.Fatalf("got %+v, want identifier end=7", r)
		}
	})

	t.Run("words-with-capitals-never-match", func(t *testing.T) {
		// C/src/TokenTree.inc:241-263 compares lower-case text with the words as they were
		// inserted, so it never finds CopyRightNotice (C/src/libraries/ieee/numeric_std.h:19)
		// nor the directive constants (C/src/core.h:135-140).
		for _, tc := range []struct {
			text string
			also int
		}{
			{"CopyRightNotice ", vhdlLIBRARY_CONSTANT},
			{"copyrightnotice ", vhdlLIBRARY_CONSTANT},
			{"tool_edition ", vhdlDIRECTIVE_CONSTANT_BUILTIN},
			{"TOOL_NAME ", vhdlDIRECTIVE_CONSTANT_BUILTIN},
		} {
			p := sc.Create()
			valid := make([]bool, vhdlTokenCount)
			valid[vhdlIDENTIFIER], valid[tc.also] = true, true
			lx := newPortParityLexer([]byte(tc.text), 0, 0, 0)
			portInstallObserver(lx)
			r := portObserve(lx, sc.Scan(p, lx, valid))
			if !r.ok || r.sym != vhdlDefaultSymTable[vhdlIDENTIFIER] || int(r.end) != len(tc.text)-1 {
				t.Errorf("%q: got %+v, want identifier end=%d", tc.text, r, len(tc.text)-1)
			}
		}
	})

	t.Run("nul-inside-comment-not-eof", func(t *testing.T) {
		// C/src/scanner.c:272 uses lexer->eof(lexer) rather than lookahead != 0.
		p := sc.Create()
		valid := make([]bool, vhdlTokenCount)
		valid[vhdlTOKEN_COMMENT_CONTENT] = true
		lx := newPortParityLexer([]byte("a\x00b\n"), 0, 0, 0)
		portInstallObserver(lx)
		r := portObserve(lx, sc.Scan(p, lx, valid))
		if !r.ok || r.sym != vhdlDefaultSymTable[vhdlTOKEN_COMMENT_CONTENT] || r.end != 4 {
			t.Fatalf("got %+v, want comment_content end=4", r)
		}
	})

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, src := range []string{"", "   ", "entity foo is", "16#FF#", "-- line comment", "/* block", `x"FF"`, `'1'`} {
				for _, tok := range []int{vhdlEND_OF_FILE, vhdlIDENTIFIER, vhdlTOKEN_DECIMAL_INTEGER, vhdlTOKEN_COMMENT_CONTENT, vhdlTOKEN_BLOCK_COMMENT_END} {
					p := sc.Create()
					valid := make([]bool, vhdlTokenCount)
					valid[tok] = true
					lx := newPortParityLexer([]byte(src), 0, 0, 0)
					portInstallObserver(lx)
					_ = sc.Scan(p, lx, valid)
				}
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("vhdl scanner timed out on empty or no-final-newline input")
		}
	})
}
