//go:build !grammar_subset || grammar_subset_cmake

package grammarruntime

import (
	"testing"
	"time"
)

func cmakeMask(idx ...int) []bool {
	v := make([]bool, cmakeTokenCount)
	for _, i := range idx {
		v[i] = true
	}
	return v
}

func TestCmakeScannerEmptyCheckpointResetsPayload(t *testing.T) {
	sc := CmakeExternalScanner{}
	p := sc.Create()
	r := portScan(sc, p, "#[=[", cmakeMask(cmakeTokBracketComOpen))
	portWantScan(t, "before reset", r, true, cmakeDefaultSymTable[cmakeTokBracketComOpen], 4)
	sc.Deserialize(p, nil)
	r = portScan(sc, p, "abc]]", cmakeMask(cmakeTokBracketArgContent))
	portWantScan(t, "after reset", r, true, cmakeDefaultSymTable[cmakeTokBracketArgContent], 3)
}

func TestCmakeScannerWhitespaceBeforeLineCommentByMode(t *testing.T) {
	sc := CmakeExternalScanner{}
	for _, tc := range []struct {
		name  string
		core  bool
		src   string
		found bool
	}{
		{name: "public Unicode whitespace", src: "\u00a0# hi", found: true},
		{name: "core ASCII whitespace", core: true, src: "\t# hi", found: true},
		{name: "core Unicode whitespace", core: true, src: "\u00a0# hi"},
		{name: "public empty"},
		{name: "core empty", core: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := sc.Create().(*cmakeState)
			p.SetCFaithful(tc.core)
			r := portScan(sc, p, tc.src, cmakeMask(cmakeTokLineComment))
			if r.ok != tc.found {
				t.Fatalf("found = %v, want %v", r.ok, tc.found)
			}
			if tc.found {
				portWantScan(t, tc.name, r, true, cmakeDefaultSymTable[cmakeTokLineComment], uint32(len(tc.src)))
			}
		})
	}
}

// Reproducers from the pinned C scanner (uyha/tree-sitter-cmake 58993af7,
// src/scanner.c). The expected results follow the C code.
func TestCmakeScannerCParityReproducers(t *testing.T) {
	sc := CmakeExternalScanner{}

	t.Run("state-is-eight-bytes", func(t *testing.T) {
		// scanner.c:16-21, 116-120: STATE_SIZE is sizeof(unsigned) + sizeof(enum).
		p := sc.Create().(*cmakeState)
		p.level, p.token = 0x01020304, cmakeTokBracketComOpen
		buf := make([]byte, 16)
		if n := sc.Serialize(p, buf); n != 8 {
			t.Fatalf("Serialize length = %d, want 8", n)
		}
		want := []byte{4, 3, 2, 1, cmakeTokBracketComOpen, 0, 0, 0}
		if string(buf[:8]) != string(want) {
			t.Fatalf("Serialize bytes = %v, want %v", buf[:8], want)
		}
		q := sc.Create().(*cmakeState)
		sc.Deserialize(q, buf[:8])
		if *q != *p {
			t.Fatalf("round trip = %+v, want %+v", *q, *p)
		}
	})

	t.Run("deserialize-other-length-keeps-token", func(t *testing.T) {
		// scanner.c:125-130: a length other than STATE_SIZE resets only the level.
		p := &cmakeState{level: 3, token: cmakeTokBracketArgContent}
		p.SetCFaithful(true)
		sc.Deserialize(p, []byte{1, 2, 3, 4, 5})
		if p.level != 0 || p.token != cmakeTokBracketArgContent {
			t.Fatalf("state = %+v, want level 0 and token kept", *p)
		}
	})

	t.Run("nul-byte-inside-content", func(t *testing.T) {
		// scanner.c:61: the content loop ends at eof(), not at a NUL byte.
		const src = "a\x00b]]"
		done := make(chan portScanResult, 1)
		go func() {
			p := &cmakeState{level: 0, token: cmakeTokBracketArgOpen}
			done <- portScan(sc, p, src, cmakeMask(cmakeTokBracketArgContent))
		}()
		select {
		case r := <-done:
			if !r.ok || r.end != 3 {
				t.Fatalf("found=%v end=%d, want found with end 3 (content a, NUL, b)", r.ok, r.end)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("scan did not finish")
		}
	})

	t.Run("empty-and-unterminated-input", func(t *testing.T) {
		for _, src := range []string{"", "#", "#[[", "[[abc", "# no newline"} {
			done := make(chan struct{})
			go func() {
				defer close(done)
				p := sc.Create()
				portScan(sc, p, src, cmakeMask(0, 3, 6))
				portScan(sc, &cmakeState{token: cmakeTokBracketComOpen}, src, cmakeMask(cmakeTokBracketComContent))
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("scan of %q did not finish", src)
			}
		}
	})

	t.Run("line-comment-without-final-newline", func(t *testing.T) {
		// scanner.c:159-178.
		r := portScan(sc, sc.Create(), "# hi", cmakeMask(cmakeTokLineComment))
		if !r.ok || r.end != 4 {
			t.Fatalf("found=%v end=%d, want found with end 4", r.ok, r.end)
		}
	})
}
