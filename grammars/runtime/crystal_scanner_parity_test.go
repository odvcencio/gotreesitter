//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C references are src/scanner.c and src/unicode.c of the pinned tree-sitter-crystal commit.

func cryValidMask(toks ...int) []bool {
	v := make([]bool, cryTokenCount)
	for _, t := range toks {
		v[t] = true
	}
	return v
}

func crySymOf(tok int) gotreesitter.Symbol { return cryDefaultSymTable[tok] }

func cryWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scan did not finish within 10s")
	}
}

// TestCrystalScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestCrystalScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "crystal", CrystalExternalScanner{}, true, func(payload any) bool { return payload.(*cryScannerState).On() })
}

// TestCrystalSerializeMatchesPinnedC verifies C/src/scanner.c:2108-2205 wire layout
// (2 flags, literals count + 4-byte records, heredocs count + entries; no placeholder bytes).
func TestCrystalSerializeMatchesPinnedC(t *testing.T) {
	sc := CrystalExternalScanner{}
	st := cFaithfulPayload(sc)

	portWantScan(t, "string start", portScan(sc, st, `"hi"`, cryValidMask(cryExactStringLiteralStart)), true, crySymOf(cryExactStringLiteralStart), 1)
	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := []byte{0, 0, 1, '"', '"', 0, cryLitString, 0}
	if string(buf[:n]) != string(want) {
		t.Fatalf("state %v, want %v", buf[:n], want)
	}

	back := cFaithfulPayload(sc)
	sc.Deserialize(back, buf[:n])
	portWantScan(t, "string content", portScanAt(sc, back, `"hi"`, 1, cryValidMask(cryExactDelimitedStringContents)), true, crySymOf(cryExactDelimitedStringContents), 3)
	portWantScan(t, "string end", portScanAt(sc, back, `"hi"`, 3, cryValidMask(cryExactStringLiteralEnd)), true, crySymOf(cryExactStringLiteralEnd), 4)
}

// TestCrystalBinaryStarAndWhitespaceFollowC covers C/src/scanner.c:297-357 and :1439-1485.
func TestCrystalBinaryStarAndWhitespaceFollowC(t *testing.T) {
	sc := CrystalExternalScanner{}
	portWantScan(t, "binary star", portScan(sc, cFaithfulPayload(sc), "* b", cryValidMask(cryExactUnaryStar, cryExactBinaryStar)), true, crySymOf(cryExactBinaryStar), 1)
	portWantScan(t, "unary star", portScan(sc, cFaithfulPayload(sc), " *b", cryValidMask(cryExactUnaryStar, cryExactBinaryStar)), true, crySymOf(cryExactUnaryStar), 2)
	portWantScan(t, "line break before range", portScan(sc, cFaithfulPayload(sc), "\n..b", cryValidMask(cryExactLineBreak)), true, crySymOf(cryExactLineBreak), 1)
	got := portScan(sc, cFaithfulPayload(sc), "\n.foo", cryValidMask(cryExactLineBreak))
	if got.ok {
		t.Fatalf("method continuation after newline matched LINE_BREAK: %+v", got)
	}
}

// TestCrystalTruncatedDeserializeDoesNotPanic records the upstream C fault at
// C/src/scanner.c:2204 (assert(offset == length) on truncated/forged buffers)
// and verifies the Go port stops cleanly at len(buf).
func TestCrystalTruncatedDeserializeDoesNotPanic(t *testing.T) {
	sc := CrystalExternalScanner{}
	for _, buf := range [][]byte{{1}, {0, 0, 5, 1}, {0, 0, 0, 2, 1, 0, 9, 'a'}} {
		st := cFaithfulPayload(sc)
		sc.Deserialize(st, buf)
	}
}

// TestCrystalEmptyInputAndNoFinalNewlineTerminate exercises empty and unterminated inputs under a timeout.
func TestCrystalEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := CrystalExternalScanner{}
	cryWithTimeout(t, func() {
		inputs := []string{"", " ", "\n", "{", "[", "<<-EOF", "+", "-", "*", "&", "/", "%", `"`, `\`, ".", "if", "unless", "rescue", "ensure", "yield"}
		masks := [][]bool{
			cryValidMask(cryExactLineBreak, cryExactLineContinuation),
			cryValidMask(cryExactStartOfBraceBlock, cryExactStartOfHashOrTuple, cryExactStartOfNamedTuple),
			cryValidMask(cryExactUnaryStar, cryExactBinaryStar, cryExactUnaryDoubleStar, cryExactBinaryDoubleStar),
			cryValidMask(cryExactHeredocStart, cryExactHeredocBodyStart, cryExactHeredocContent, cryExactHeredocEnd),
			cryValidMask(cryExactStringLiteralStart, cryExactDelimitedStringContents, cryExactStringLiteralEnd),
			cryValidMask(cryExactRegexStart, cryExactBinarySlash, cryExactBinaryDoubleSlash, cryExactStartOfParenlessArgs),
		}
		for _, src := range inputs {
			for _, m := range masks {
				portScan(sc, cFaithfulPayload(sc), src, m)
			}
		}
	})
}
