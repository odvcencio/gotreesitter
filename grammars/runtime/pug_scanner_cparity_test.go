//go:build !grammar_subset

package grammarruntime

import "testing"

// Reproducers from the pinned C scanner, tree-sitter-pug
// (13e9195370172c86a8b88184cc358b23b677cc46) src/scanner.c:61-143.
// These pin:
//   - NEWLINE skips '\n' without calling mark_end (:101-108), producing a
//     zero-width token after '\n'.
//   - INDENT/DEDENT only run at column 0 with non-zero lookahead, and a tab
//     adds 8 columns (:110-140).
//   - At EOF, scan returns false without emitting NEWLINE or DEDENT (:110).
func TestPugScannerCParityReproducers(t *testing.T) {
	sc := PugExternalScanner{}
	for _, tc := range []scannerGroup1Case{
		// :101-108 NEWLINE skips '\n' and ends at the skipped cursor [1,1).
		{"newline-zero-width-after-lf", "\n  p", 0, "111", "", true, pugDefaultSymTable[pugTokNewline], 1, 1, 2},
		// :110-133 INDENT at col 0 with tab=8 spaces; zero-width at mark [0,0), frontier advances past '\t'.
		{"indent-tab-is-8", "\tp", 0, "010", "", true, pugDefaultSymTable[pugTokIndent], 0, 0, 2},
		// :134-139 DEDENT at col 0 when indent < stack top.
		{"dedent-to-zero", "p", 0, "001", "\x02", true, pugDefaultSymTable[pugTokDedent], 0, 0, 1},
		// :110 EOF does not emit NEWLINE or DEDENT.
		{"eof-emits-nothing", "", 0, "111", "\x02", false, 0, 0, 0, 1},
		// :110 non-zero column does not scan indent/dedent or consume spaces.
		{"midline-space-ignored", "  p", 1, "111", "", false, 0, 0, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}

	t.Run("tab-indent-serializes-8", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)
		lexer := newPortParityLexer([]byte("\tp"), 0, 0, 0)
		if !sc.Scan(p, lexer, []bool{false, true, false}) {
			t.Fatal("expected INDENT on tab")
		}
		var buf [16]byte
		n := sc.Serialize(p, buf[:])
		if n != 1 || buf[0] != 8 {
			t.Fatalf("serialize = (%d, %x), want (1, 08)", n, buf[:n])
		}
	})
}
