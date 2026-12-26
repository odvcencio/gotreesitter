//go:build !grammar_subset || grammar_subset_hcl

package grammarruntime

import (
	"strings"
	"testing"
)

// TestHclSerializeRefusesAtBufferSizeLikeC pins tree-sitter-hcl src/scanner.c:
// 134-136. C returns 0 (no saved state) when a context would bring the state
// to TREE_SITTER_SERIALIZATION_BUFFER_SIZE (1024) bytes or more, so a state of
// exactly 1024 bytes is refused and one of 1023 bytes is kept. The limit is
// C's constant, not the length of the buffer the caller passes.
func TestHclSerializeRefusesAtBufferSizeLikeC(t *testing.T) {
	scanner := hclExternalScanner{}
	// Eight heredoc contexts: 4 bytes of count, then 8 bytes plus the
	// identifier for each. Seven identifiers have 119 bytes (7*127 = 889);
	// the eighth is sized so that the whole state has the wanted size.
	build := func(total int) *hclState {
		s := &hclState{}
		sum := 4
		for i := 0; i < 7; i++ {
			s.contextStack = append(s.contextStack, hclContext{ctxType: hclCtxHeredocTemplate, heredocIdentifier: []byte(strings.Repeat("a", 119))})
			sum += 8 + 119
		}
		last := total - sum - 8
		if last < 0 || last > 127 {
			t.Fatalf("test setup: identifier of %d bytes", last)
		}
		s.contextStack = append(s.contextStack, hclContext{ctxType: hclCtxHeredocTemplate, heredocIdentifier: []byte(strings.Repeat("a", last))})
		return s
	}
	buf := make([]byte, 4096)
	if n := scanner.Serialize(build(1024), buf); n != 0 {
		t.Fatalf("state of exactly 1024 bytes serialized to %d bytes, want 0", n)
	}
	if n := scanner.Serialize(build(1023), buf); n != 1023 {
		t.Fatalf("state of 1023 bytes serialized to %d bytes, want 1023", n)
	}
}

// TestHclHeredocIdentifierIsAsciiLikeC pins the iswalnum call of the pinned C
// scanner (tree-sitter-hcl src/scanner.c:315). In the C locale only ASCII
// letters and digits are alphanumeric, so the identifier "aé" ends after "a".
func TestHclHeredocIdentifierIsAsciiLikeC(t *testing.T) {
	scanner := hclExternalScanner{}
	valid := make([]bool, hclTokenCount)
	valid[hclTokHeredocIdentifier] = true
	got := portScan(scanner, scanner.Create(), "aé\n", valid)
	portWantScan(t, "identifier", got, true, hclDefaultSymTable[hclTokHeredocIdentifier], 1)
}

// TestHclCharMaxIs127OnEveryTarget. C tests context counts and identifier lengths
// against CHAR_MAX (tree-sitter-hcl src/scanner.c:126 and :137): 127 on every
// target. An identifier of 127 letters is saved, one of 128 gives a zero-length
// state; so are 127 and 128 contexts.
func TestHclCharMaxIs127OnEveryTarget(t *testing.T) {
	scanner := hclExternalScanner{}
	s := &hclState{}
	for _, id := range []int{127, 128} {
		s.contextStack = []hclContext{{ctxType: hclCtxHeredocTemplate, heredocIdentifier: []byte(strings.Repeat("a", id))}}
		n := scanner.Serialize(s, make([]byte, 4096))
		if id == 127 && n != 4+8+id {
			t.Errorf("identifier of %d bytes: serialized %d bytes, want %d", id, n, 4+8+id)
		}
		if id == 128 && n != 0 {
			t.Errorf("identifier of %d bytes: serialized %d bytes, want 0 (CHAR_MAX 127)", id, n)
		}
	}
	s.contextStack = make([]hclContext, 128)
	if n := scanner.Serialize(s, make([]byte, 4096)); n != 0 {
		t.Errorf("128 contexts: serialized %d bytes, want 0 (CHAR_MAX 127)", n)
	}
}

// TestHclWhitespaceIsCLocaleLikeC: the white space skipped before a token is
// iswspace of the C locale (scanner.c:198, :237, :337).
func TestHclWhitespaceIsCLocaleLikeC(t *testing.T) {
	scanner := hclExternalScanner{}
	valid := make([]bool, hclTokenCount)
	valid[hclTokQuotedTemplateStart] = true
	if got := portScan(scanner, &hclState{}, " \"", valid); got.ok {
		t.Errorf("the no-break space was skipped, got %+v", got)
	}
}
