//go:build !grammar_subset || grammar_subset_norg

package grammarruntime

import (
	"bytes"
	"testing"
	"time"
)

// TestNorgScannerCParityReproducers pins behavior from tree-sitter-norg d89d95af
// src/scanner.cc that differed in the earlier Go port.
func TestNorgScannerCParityReproducers(t *testing.T) {
	sc := NorgExternalScanner{}
	allValid := make([]bool, norgTokenCount)
	for i := range allValid {
		allValid[i] = true
	}

	t.Run("invalid-utf8-serializes-negative-one", func(t *testing.T) {
		// C/src/scanner.cc:786-791, 1347: advance() stores raw int32 lookahead
		// (-1 = 0xffffffff for invalid UTF-8), not U+FFFD.
		p := cFaithfulPayload(sc)
		got := portScanAt(sc, p, "\n\xff", 1, allValid)
		portWantScan(t, "invalid-utf8", got, true, norgDefaultSymTable[norgWORD], 2)
		var buf [19]byte
		n := sc.Serialize(p, buf[:])
		if n != 19 {
			t.Fatalf("serialize len = %d, want 19", n)
		}
		wantCurrent := []byte{0xff, 0xff, 0xff, 0xff}
		if !bytes.Equal(buf[4:8], wantCurrent) {
			t.Fatalf("serialized current = %x, want %x", buf[4:8], wantCurrent)
		}
	})

	t.Run("tilde-mark-end-preserved-in-parse-text", func(t *testing.T) {
		// C/src/scanner.cc:617-633, 1285-1304: '~' marks end right after '~',
		// and parse_text() does not overwrite that mark.
		p := cFaithfulPayload(sc)
		p.(*norgState).tagContext = norgTagInVerbatimTag
		got := portScanAt(sc, p, "~~ ", 1, allValid)
		portWantScan(t, "tilde-text", got, true, norgDefaultSymTable[norgWORD], 2)
	})

	t.Run("link-target-heading-includes-trailing-spaces", func(t *testing.T) {
		// C/src/scanner.cc:1028-1046: LINK_TARGET_HEADING1 does not call
		// mark_end before consuming trailing whitespace.
		p := cFaithfulPayload(sc)
		state := []byte{
			byte(norgLINK_LOCATION_BEGIN), 0, byte(norgTagNone), 1,
			'{', 0, 0, 0,
			0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
		}
		sc.Deserialize(p, state)
		got := portScanAt(sc, p, "{* ", 1, allValid)
		portWantScan(t, "link-heading", got, true, norgDefaultSymTable[norgLINK_TARGET_HEADING1], 3)
	})

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			p := cFaithfulPayload(sc)
			if r := portScan(sc, p, "", allValid); r.ok {
				t.Errorf("empty input unexpectedly matched %+v", r)
			}
			p2 := cFaithfulPayload(sc)
			if r := portScan(sc, p2, "hello", allValid); !r.ok || r.end != 5 {
				t.Errorf("no-newline input = %+v, want ok with end=5", r)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("norg scanner timed out on empty or no-newline input")
		}
	})

	t.Run("short-deserialize-buffer-safe", func(t *testing.T) {
		p := cFaithfulPayload(sc)
		sc.Deserialize(p, []byte{1, 2, 3})
		var buf [19]byte
		if n := sc.Serialize(p, buf[:]); n != 19 {
			t.Fatalf("serialize len after short deserialize = %d, want 19", n)
		}
	})
}
