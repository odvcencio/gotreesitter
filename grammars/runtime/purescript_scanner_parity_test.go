//go:build !grammar_subset

package grammarruntime

import (
	"encoding/binary"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C references are src/scanner.c and src/unicode.h of the pinned
// tree-sitter-purescript commit (f541f95ffd6852fbbe88636317c613285bc105af).

func psValidMask(toks ...int) []bool {
	v := make([]bool, psTokenCount)
	for _, tok := range toks {
		v[tok] = true
	}
	return v
}

func psSymOf(tok int) gotreesitter.Symbol { return psDefaultSymTable[tok] }

func psWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("purescript parity scan did not finish within 10s")
	}
}

// TestPurescriptScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestPurescriptScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "purescript", PurescriptExternalScanner{}, true, func(payload any) bool {
		return payload.(*psScannerState).On()
	})
}

func TestPurescriptParityEmptyAndNoFinalNewline(t *testing.T) {
	psWithTimeout(t, func() {
		sc := PurescriptExternalScanner{}

		// Empty input at EOF emits EMPTY when valid (C/src/scanner.c:715-719).
		st := cFaithfulPayload(sc)
		portWantScan(t, "empty file", portScan(sc, st, "", psValidMask(psTokEmpty)), true, psSymOf(psTokEmpty), 0)
		if len(st.(*psScannerState).indents) != 0 {
			t.Fatalf("empty file pushed indent: %v", st.(*psScannerState).indents)
		}

		// Module-less input without final newline initializes indent stack at col 0
		// (C/src/scanner.c:733-750).
		st = cFaithfulPayload(sc)
		portWantScan(t, "no-final-newline init", portScan(sc, st, "x = 1", psValidMask(psTokIndent)), true, psSymOf(psTokIndent), 0)
		if got := st.(*psScannerState).indents; len(got) != 1 || got[0] != 0 {
			t.Fatalf("no-final-newline indents = %v, want [0]", got)
		}

		// Inline comment without trailing newline terminates cleanly at EOF
		// (C/src/scanner.c:862-877).
		st = cFaithfulPayload(sc)
		st.(*psScannerState).indents = []uint16{0}
		portWantScan(t, "inline comment no newline", portScan(sc, st, "-- no newline", psValidMask(psTokComment)), true, psSymOf(psTokComment), uint32(len("-- no newline")))

		// Unterminated block comment without trailing newline terminates cleanly
		// without hanging (C/src/scanner.c:967-987).
		st = cFaithfulPayload(sc)
		st.(*psScannerState).indents = []uint16{0}
		portWantScan(t, "unterminated block comment", portScan(sc, st, "{- unterminated", psValidMask(psTokComment)), false, 0, 0)
	})
}

func TestPurescriptParityDeserializePreservesOnShortAndSkipsOddByte(t *testing.T) {
	sc := PurescriptExternalScanner{}
	payload := cFaithfulPayload(sc)
	st := payload.(*psScannerState)

	// Load [2, 6].
	buf := make([]byte, 4)
	binary.LittleEndian.PutUint16(buf[0:2], 2)
	binary.LittleEndian.PutUint16(buf[2:4], 6)
	sc.Deserialize(payload, buf)
	if len(st.indents) != 2 || st.indents[0] != 2 || st.indents[1] != 6 {
		t.Fatalf("deserialize [2,6]: got %v", st.indents)
	}

	// C/src/scanner.c:1388-1393 leaves indents untouched when length/2 == 0.
	sc.Deserialize(payload, nil)
	if len(st.indents) != 2 || st.indents[0] != 2 || st.indents[1] != 6 {
		t.Fatalf("deserialize empty changed indents: got %v", st.indents)
	}
	sc.Deserialize(payload, []byte{0xff})
	if len(st.indents) != 2 || st.indents[0] != 2 || st.indents[1] != 6 {
		t.Fatalf("deserialize len=1 changed indents: got %v", st.indents)
	}

	// Odd length >= 3 reads complete uint16 elements without panic or overrun
	// (C/src/scanner.c:1392 copies length bytes into els*2 capacity).
	sc.Deserialize(payload, []byte{0x04, 0x00, 0xaa})
	if len(st.indents) != 1 || st.indents[0] != 4 {
		t.Fatalf("deserialize len=3: got %v, want [4]", st.indents)
	}
}

func TestPurescriptParitySerializeOverflowSetsIncomplete(t *testing.T) {
	sc := PurescriptExternalScanner{}
	payload := cFaithfulPayload(sc)
	st := payload.(*psScannerState)

	st.indents = make([]uint16, 513) // 1026 bytes > 1024 limit
	buf := make([]byte, 1024)
	n := sc.Serialize(payload, buf)
	if n != 0 {
		t.Fatalf("overflow serialize returned %d, want 0", n)
	}
	if !st.CheckpointIncomplete() {
		t.Fatalf("overflow serialize must mark CheckpointIncomplete() true")
	}

	st.indents = []uint16{0, 4}
	n = sc.Serialize(payload, buf)
	if n != 4 {
		t.Fatalf("normal serialize returned %d, want 4", n)
	}
	if st.CheckpointIncomplete() {
		t.Fatalf("normal serialize must clear CheckpointIncomplete()")
	}
}

func TestPurescriptParityElseQuirkAndUnicodeSymbol(t *testing.T) {
	psWithTimeout(t, func() {
		// C/src/scanner.c:855 evaluates !token("else instance") && token("else")
		// without rewinding: on "else x", token("else instance") consumes "else ",
		// so the second token("else") sees "x" and returns false.
		sc := PurescriptExternalScanner{}
		st := cFaithfulPayload(sc)
		st.(*psScannerState).indents = []uint16{0}
		portWantScan(t, "else x no-rewind", portScan(sc, st, "else x", psValidMask(psTokEnd)), false, 0, 0)

		// Unicode symbol table check against C/src/unicode.h (→ 0x2192 is
		// excluded as a reserved arrow while ↑ 0x2191 and × 0x00d7 are included).
		if !psExactUnicodeSymbol('↑') || !psExactUnicodeSymbol('×') {
			t.Fatalf("expected Unicode symbols ↑ and × to match C/src/unicode.h")
		}
		if psExactUnicodeSymbol('→') || psExactUnicodeSymbol('a') || psExactUnicodeSymbol('|') || psExactUnicodeSymbol(0) {
			t.Fatalf("unexpected match in psExactUnicodeSymbol")
		}
	})
}
