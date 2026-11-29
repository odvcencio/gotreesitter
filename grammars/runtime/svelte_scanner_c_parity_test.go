//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C references are src/scanner.c and src/tag.h of the pinned tree-sitter-svelte commit.

func svelteValidMask(toks ...int) []bool {
	v := make([]bool, svelteTokenCount)
	for _, t := range toks {
		v[t] = true
	}
	return v
}

func svelteSymOf(tok int) gotreesitter.Symbol { return svelteDefaultSymTable[tok] }

func svelteWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scan did not finish within 10s")
	}
}

// TestSvelteScannerIsRegisteredAndBindsThroughTheCore pins the registration.
func TestSvelteScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "svelte", SvelteExternalScanner{}, true, func(payload any) bool { return payload.(*svelteState).On() })
}

// TestSvelteTagNamesKeepTheirCaseLikeC: scan_tag_name (scanner.c:107-135) keeps the case and
// accepts '.', and tag.h looks names up in a lowercase table, so <div> is DIV and <DIV> and
// <a.b> are custom tags. The state is the C layout (scanner.c:43-75).
func TestSvelteTagNamesKeepTheirCaseLikeC(t *testing.T) {
	sc := SvelteExternalScanner{}
	valid := svelteValidMask(svelteTokStartTagName)
	for _, tc := range []struct {
		src  string
		want []byte
	}{
		{"div", []byte{1, 0, 1, 0, byte(htmlCType("DIV"))}},
		{"DIV", []byte{1, 0, 1, 0, byte(htmlCCustom), 3, 'D', 'I', 'V'}},
		{"a.b", []byte{1, 0, 1, 0, byte(htmlCCustom), 3, 'a', '.', 'b'}},
	} {
		st := cFaithfulPayload(sc)
		portWantScan(t, tc.src, portScan(sc, st, tc.src, valid), true, svelteSymOf(svelteTokStartTagName), uint32(len(tc.src)))
		buf := make([]byte, 64)
		n := sc.Serialize(st, buf)
		if string(buf[:n]) != string(tc.want) {
			t.Errorf("%s: state %v, want %v", tc.src, buf[:n], tc.want)
		}
	}
}

// TestSvelteRawTextCases covers scanner.c:333-519 including empty input and input without
// a final newline, each under a timeout.
func TestSvelteRawTextCases(t *testing.T) {
	sc := SvelteExternalScanner{}
	raw := svelteValidMask(svelteTokSvelteRawText)
	each := svelteValidMask(svelteTokSvelteRawTextEach)
	snip := svelteValidMask(svelteTokSvelteRawTextSnippetArgs)
	cases := []struct {
		name  string
		src   string
		valid []bool
		ok    bool
		sym   int
		end   uint32
	}{
		{"empty input", "", raw, false, 0, 0},
		{"expression", "a + b}", raw, true, svelteTokSvelteRawText, 5},
		{"nested braces", "{x}}", raw, true, svelteTokSvelteRawText, 3},
		{"no closing brace", "a + b", raw, false, 0, 0},
		{"empty braces", "}", raw, false, 0, 0},
		{"sigil", "@html x}", raw, false, 0, 0},
		{"string with brace", "'}' }", raw, true, svelteTokSvelteRawText, 4},
		{"each stops at as", "items as x}", each, true, svelteTokSvelteRawTextEach, 6},
		{"snippet arguments", "a, (b)) x", snip, true, svelteTokSvelteRawTextSnippetArgs, 6},
		{"snippet without close", "a, b", snip, false, 0, 0},
		{"snippet empty", "", snip, false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svelteWithTimeout(t, func() {
				got := portScan(sc, cFaithfulPayload(sc), tc.src, tc.valid)
				if tc.ok {
					portWantScan(t, tc.name, got, true, svelteSymOf(tc.sym), tc.end)
				} else if got.ok {
					t.Errorf("Scan succeeded, want failure: %+v", got)
				}
			})
		})
	}
}

// TestSvelteRawTextDelimiterCastsToCharLikeC: scanner.c:314 compares (char)towupper(c), so
// U+0153 (low byte 0x53, 'S') matches the S of "</SCRIPT" where the comparison of the other
// scanners in this family would not.
func TestSvelteRawTextDelimiterCastsToCharLikeC(t *testing.T) {
	sc := SvelteExternalScanner{}
	st := cFaithfulPayload(sc).(*svelteState)
	portScan(sc, st, "script", svelteValidMask(svelteTokStartTagName))
	src := "x</œCRIPT>"
	got := portScan(sc, st, src, svelteValidMask(svelteTokRawText))
	portWantScan(t, "raw text", got, true, svelteSymOf(svelteTokRawText), 1)
}

// TestSvelteEmptyInputAndNoFinalNewlineTerminate runs valid-symbol subsets over empty and
// unterminated inputs.
func TestSvelteEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := SvelteExternalScanner{}
	svelteWithTimeout(t, func() {
		for _, src := range []string{"", "<", "</", "<!--", "{", "{#each", "/*", "//", "`${", "'\\", "<div"} {
			for mask := 0; mask < 1<<svelteTokenCount; mask += 13 {
				valid := make([]bool, svelteTokenCount)
				for i := range valid {
					valid[i] = mask&(1<<i) != 0
				}
				portScan(sc, cFaithfulPayload(sc), src, valid)
			}
		}
	})
}
