//go:build !grammar_subset

package grammarruntime

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

// C references are src/scanner.c and src/tag.h of the pinned tree-sitter-blade commit.

func bladeValidMask(toks ...int) []bool {
	v := make([]bool, bladeTokenCount)
	for _, tok := range toks {
		v[tok] = true
	}
	return v
}

func bladeWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("blade scan did not finish within 10s")
	}
}

// TestBladeScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestBladeScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "blade", BladeExternalScanner{}, true, func(payload any) bool {
		return payload.(*bladeState).On()
	})
}

// TestBladeXSlotClassificationAndBareClose: C/src/tag.h:297-314 classifies "X-SLOT"
// and "X-SLOT:<nonempty>" (len > 7) as X_SLOT (127), whereas "X-SLOT:" (len == 7) is
// CUSTOM (126). C/src/tag.h:344-362 lets bare </x-slot> close <x-slot:header>.
func TestBladeXSlotClassificationAndBareClose(t *testing.T) {
	sc := BladeExternalScanner{}

	// "x-slot:" (len 7) must be CUSTOM (126), not X_SLOT (127).
	st := cFaithfulPayload(sc)
	portWantScan(t, "x-slot-colon", portScan(sc, st, "x-slot:", bladeValidMask(bladeTokStartTagName)), true, bladeDefaultSymTable[bladeTokStartTagName], 7)
	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	wantColon := []byte{1, 0, 1, 0, byte(bladeCCustom), 7, 'X', '-', 'S', 'L', 'O', 'T', ':'}
	if !bytes.Equal(buf[:n], wantColon) {
		t.Fatalf("x-slot: state = %v, want %v", buf[:n], wantColon)
	}

	// "x-slot:header" (len > 7) is X_SLOT (127) and bare "x-slot" closes it.
	st = cFaithfulPayload(sc)
	portWantScan(t, "x-slot-named", portScan(sc, st, "x-slot:header", bladeValidMask(bladeTokStartTagName)), true, bladeDefaultSymTable[bladeTokStartTagName], 13)
	n = sc.Serialize(st, buf)
	wantNamed := append([]byte{1, 0, 1, 0, byte(bladeCXSlot), 13}, []byte("X-SLOT:HEADER")...)
	if !bytes.Equal(buf[:n], wantNamed) {
		t.Fatalf("x-slot:header state = %v, want %v", buf[:n], wantNamed)
	}
	portWantScan(t, "x-slot-bare-close", portScan(sc, st, "x-slot", bladeValidMask(bladeTokEndTagName, bladeTokErroneousEndTagName)), true, bladeDefaultSymTable[bladeTokEndTagName], 6)
	n = sc.Serialize(st, buf)
	wantEmpty := []byte{0, 0, 0, 0}
	if !bytes.Equal(buf[:n], wantEmpty) {
		t.Fatalf("after bare close state = %v, want %v", buf[:n], wantEmpty)
	}
}

// TestBladeDotTagNameAndSelfClosingEmptyStack: C/src/scanner.c:127-138 accepts '.'
// in tag names, and C/src/scanner.c:167-214 emits START_TAG_NAME for a self-closing
// custom tag when the tag stack is empty.
func TestBladeDotTagNameAndSelfClosingEmptyStack(t *testing.T) {
	sc := BladeExternalScanner{}
	st := cFaithfulPayload(sc)
	portWantScan(t, "dot-tag", portScan(sc, st, "x-card.body", bladeValidMask(bladeTokStartTagName)), true, bladeDefaultSymTable[bladeTokStartTagName], 11)

	st2 := cFaithfulPayload(sc)
	got := portScan(sc, st2, "/>", bladeValidMask(bladeTokSelfClosingTagDelim))
	portWantScan(t, "self-closing-empty-stack", got, true, bladeDefaultSymTable[bladeTokStartTagName], 2)
}

// TestBladeSerializeTruncatedMarksCheckpointIncomplete verifies that oversized custom
// tag names (>255 bytes) match C truncation and mark CheckpointIncomplete.
func TestBladeSerializeTruncatedMarksCheckpointIncomplete(t *testing.T) {
	sc := BladeExternalScanner{}
	st := cFaithfulPayload(sc).(*bladeState)
	longName := strings.Repeat("a", 300)
	portWantScan(t, "long-tag", portScan(sc, st, longName, bladeValidMask(bladeTokStartTagName)), true, bladeDefaultSymTable[bladeTokStartTagName], 300)
	buf := make([]byte, 1024)
	n := sc.Serialize(st, buf)
	if n == 0 || !st.CheckpointIncomplete() {
		t.Fatalf("Serialize n=%d incomplete=%v, want n>0 and incomplete=true", n, st.CheckpointIncomplete())
	}
}

// TestBladeEmptyInputAndNoFinalNewlineTerminate ensures Scan terminates cleanly on
// empty input and inputs without trailing newlines.
func TestBladeEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := BladeExternalScanner{}
	masks := [][]bool{
		bladeValidMask(bladeTokStartTagName),
		bladeValidMask(bladeTokEndTagName, bladeTokErroneousEndTagName),
		bladeValidMask(bladeTokImplicitEndTag),
		bladeValidMask(bladeTokRawText),
		bladeValidMask(bladeTokSelfClosingTagDelim),
	}
	inputs := []string{"", "div", "x-slot:body", "</div", "plain text without newline"}
	for _, src := range inputs {
		for _, mask := range masks {
			bladeWithTimeout(t, func() {
				st := cFaithfulPayload(sc)
				_ = portScan(sc, st, src, mask)
			})
		}
	}
}
