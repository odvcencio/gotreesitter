//go:build !grammar_subset || grammar_subset_gleam

package grammarruntime

import "testing"

// Reproduction of the pinned C scanner, scanner.c:30-43: the doc comment
// branch tests lexer->eof, so a NUL byte inside a comment is content.
func TestGleamScannerCParityReproducers(t *testing.T) {
	sc := GleamExternalScanner{}
	doc := gleamDefaultSymTable[gleamTokDocCommentContent]
	for _, tc := range []scannerGroup1Case{
		{"doc-comment-nul-is-content", "a\x00b\nc", 0, "01", "", true, doc, 0, 4, 5},
		{"doc-comment-ends-at-input-end", "a\x00b", 0, "01", "", true, doc, 0, 3, 4},
	} {
		t.Run(tc.name, func(t *testing.T) { checkScannerGroup1(t, sc, tc) })
	}
}
