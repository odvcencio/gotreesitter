//go:build !grammar_subset || grammar_subset_wgsl

package grammarruntime

import (
	"testing"
	"time"
)

// TestWgslScannerParityReproducers pins C/src/scanner.c:27-73 behavior in
// C-faithful mode and verifies empty and no-final-newline inputs terminate
// promptly.
func TestWgslScannerParityReproducers(t *testing.T) {
	sc := WgslExternalScanner{}
	sym := wgslDefaultSymTable[wgslTokBlockComment]

	t.Run("ignores-valid-symbols-like-pinned-c", func(t *testing.T) {
		// C/src/scanner.c:27-34 skips whitespace and scans block comments without
		// checking valid_symbols.
		p := cFaithfulPayload(sc)
		lx := newPortParityLexer([]byte("  /* ok */"), 0, 0, 0)
		portInstallObserver(lx)
		ok := sc.Scan(p, lx, []bool{false})
		r := portObserve(lx, ok)
		if !r.ok || r.sym != sym || r.start != 2 || r.end != 10 {
			t.Fatalf("got %+v, want found sym=%d start=2 end=10", r, sym)
		}

		lx2 := newPortParityLexer([]byte("   abc"), 0, 0, 0)
		portInstallObserver(lx2)
		ok2 := sc.Scan(p, lx2, []bool{false})
		r2 := portObserve(lx2, ok2)
		if r2.ok || r2.pos != 3 {
			t.Fatalf("got %+v, want not found at pos=3", r2)
		}
	})

	t.Run("nul-inside-block-comment-is-not-eof", func(t *testing.T) {
		// C/src/scanner.c:67 tests lexer->eof(lexer), so embedded NUL bytes are
		// consumed as comment content rather than ending the scan.
		p := cFaithfulPayload(sc)
		lx := newPortParityLexer([]byte("/* a\x00b */"), 0, 0, 0)
		portInstallObserver(lx)
		ok := sc.Scan(p, lx, []bool{true})
		r := portObserve(lx, ok)
		if !r.ok || r.sym != sym || r.start != 0 || r.end != 9 {
			t.Fatalf("got %+v, want found sym=%d start=0 end=9", r, sym)
		}
	})

	t.Run("nested-and-c-locale-space", func(t *testing.T) {
		p := cFaithfulPayload(sc)
		lx := newPortParityLexer([]byte("\v/* outer /* inner */ outer */"), 0, 0, 0)
		portInstallObserver(lx)
		ok := sc.Scan(p, lx, []bool{true})
		r := portObserve(lx, ok)
		if !r.ok || r.sym != sym || r.start != 1 || r.end != 30 {
			t.Fatalf("got %+v, want found sym=%d start=1 end=30", r, sym)
		}

		// U+00A0 is not C-locale whitespace (C/src/scanner.c:32).
		lx2 := newPortParityLexer([]byte("\u00a0/* x */"), 0, 0, 0)
		portInstallObserver(lx2)
		ok2 := sc.Scan(p, lx2, []bool{true})
		r2 := portObserve(lx2, ok2)
		if r2.ok || r2.pos != 0 {
			t.Fatalf("got %+v, want not found at pos=0", r2)
		}
	})

	t.Run("empty-and-no-final-newline-terminate", func(t *testing.T) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			p := cFaithfulPayload(sc)
			for _, src := range []string{"", "   ", "/", "/*", "/* unterminated", "/* /* nested", "/* a\x00b"} {
				lx := newPortParityLexer([]byte(src), 0, 0, 0)
				portInstallObserver(lx)
				if sc.Scan(p, lx, []bool{true}) {
					t.Errorf("src=%q unexpectedly matched", src)
				}
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("wgsl scanner timed out on empty or no-final-newline input")
		}
	})
}
