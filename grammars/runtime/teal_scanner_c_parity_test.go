//go:build !grammar_subset || grammar_subset_teal

package grammarruntime

import (
	"bytes"
	"testing"
)

// TestTealStateBytesMatchPinnedC pins the state bytes of the pinned C scanner
// (tree-sitter-teal src/scanner.c:6-10, :93-102): serialize copies the whole
// 8-byte struct (32-bit count, in_str, opening_quote, two padding bytes) and
// deserialize returns without touching the payload when fewer than 8 bytes are
// given.
func TestTealStateBytesMatchPinnedC(t *testing.T) {
	scanner := TealExternalScanner{}
	state := scanner.Create().(*tealState)
	state.openingEqs, state.inStr, state.openingQuote = 0x01020304, true, '"'
	buf := make([]byte, 1024)
	n := scanner.Serialize(state, buf)
	want := []byte{4, 3, 2, 1, 1, '"', 0, 0}
	if !bytes.Equal(buf[:n], want) {
		t.Fatalf("bytes = %v, want %v", buf[:n], want)
	}

	back := scanner.Create().(*tealState)
	scanner.Deserialize(back, buf[:n])
	if back.openingEqs != state.openingEqs || back.inStr != state.inStr || back.openingQuote != state.openingQuote {
		t.Fatalf("round trip = %+v, want %+v", back, state)
	}

	// A short saved state leaves the payload as it was (scanner.c:99-100).
	kept := scanner.Create().(*tealState)
	kept.openingEqs, kept.inStr, kept.openingQuote = 2, true, '\''
	scanner.Deserialize(kept, nil)
	scanner.Deserialize(kept, buf[:7])
	if kept.openingEqs != 2 || !kept.inStr || kept.openingQuote != '\'' {
		t.Fatalf("short state changed the payload: %+v", kept)
	}
}

// TestTealCopiesPaddingAndSignedQuoteLikeC: C copies
// the whole struct, so the two padding bytes survive a restore and a save, and
// opening_quote is a char, read as signed on every target, so 0xff reads back as -1.
func TestTealCopiesPaddingAndSignedQuoteLikeC(t *testing.T) {
	scanner := TealExternalScanner{}
	st := scanner.Create().(*tealState)
	scanner.Deserialize(st, []byte{0, 0, 0, 0, 0, 0xff, 7, 9})
	out := make([]byte, 16)
	n := scanner.Serialize(st, out)
	if !bytes.Equal(out[:n], []byte{0, 0, 0, 0, 0, 0xff, 7, 9}) {
		t.Fatalf("saved %v, want the padding 7 9 preserved", out[:n])
	}
	if st.openingQuote != -1 {
		t.Fatalf("opening quote = %d, want -1 (signed char)", st.openingQuote)
	}
}

// TestTealEmptySnapshotLeavesPayloadUntouched: C returns without touching the
// payload on an empty snapshot (scanner.c:98-100).
func TestTealEmptySnapshotLeavesPayloadUntouched(t *testing.T) {
	scanner := TealExternalScanner{}
	st := scanner.Create()
	vs := make([]bool, tealTokenCount)
	vs[tealTokShortStrStart] = true
	portScan(scanner, st, "\"x", vs)
	scanner.Deserialize(st, nil)
	valid := make([]bool, tealTokenCount)
	valid[tealTokShortStrChar] = true
	if got := portScan(scanner, st, "x", valid); !got.ok {
		t.Fatalf("payload should stay inside the string (C returns without touching it), got %+v", got)
	}
}

// TestTealCommentRunsPastNUL: scan_comment tests the end of the input with lexer->eof
// (scanner.c:41, :66-67, :77), so a NUL byte is a comment character. The comment ends
// at the end of the line or at its closing bracket; an unterminated long comment fails
// at EXPECT(']') (scanner.c:69).
func TestTealCommentRunsPastNUL(t *testing.T) {
	scanner := TealExternalScanner{}
	valid := make([]bool, tealTokenCount)
	valid[tealTokComment] = true
	sym := tealDefaultSymTable[tealTokComment]
	cases := []struct {
		name string
		src  string
		ok   bool
		end  uint32
	}{
		{"NUL in a line comment", "--\x00x", true, 4},
		{"NUL in a long comment", "--[[\x00x]]", true, 8},
		{"NUL after the opening bracket of a line comment", "--[\x00x\ny", true, 5},
		{"unterminated long comment", "--[[abc", false, 0},
		{"NUL then the end of the input in a long comment", "--[[a\x00", false, 0},
	}
	for _, c := range cases {
		portWantScan(t, c.name, portScan(scanner, scanner.Create(), c.src, valid), c.ok, sym, c.end)
	}
}

// TestTealFailedLongStringOpenerFallsThroughToCommentLikeC: scan() tries the long-string opener and,
// when it fails, goes on to the comment (tree-sitter-teal src/scanner.c:152-160 and :205:
// `return valid_symbols[COMMENT] && scan_comment(lexer)`); the opener has consumed its characters and
// reset the state by then. So with COMMENT and LONG_STRING_START valid, "[--" is a comment over bytes 0 to 3.
func TestTealFailedLongStringOpenerFallsThroughToCommentLikeC(t *testing.T) {
	scanner := TealExternalScanner{}
	valid := make([]bool, tealTokenCount)
	valid[tealTokComment], valid[tealTokLongStringStart] = true, true
	sym := tealDefaultSymTable[tealTokComment]
	portWantScan(t, "[--", portScan(scanner, scanner.Create(), "[--", valid), true, sym, 3)
	portWantScan(t, "[=- (the comment then fails at its first dash)", portScan(scanner, scanner.Create(), "[=-", valid), false, sym, 0)
	portWantScan(t, "[[", portScan(scanner, scanner.Create(), "[[x", valid), true, tealDefaultSymTable[tealTokLongStringStart], 2)
}
