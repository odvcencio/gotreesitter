//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// TestDoxygenScannerPinnedCParity pins edge cases from pinned C/src/scanner.c
// without cgo, including empty input, input without a final newline, NUL bytes,
// signed-char deserialization, backtick fences, @endcode, and multiline brief_text.
func TestDoxygenScannerPinnedCParity(t *testing.T) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDoxygenScannerParityChecks(t)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("doxygen scanner parity checks timed out")
	}
}

func runDoxygenScannerParityChecks(t *testing.T) {
	sc := DoxygenExternalScanner{}
	syms := sc.symbolTable()

	// Empty input, input without a final newline, and C parity edge cases.
	for _, tc := range []struct {
		name  string
		input string
		state []byte
		valid []bool
		want  bool
		sym   gotreesitter.Symbol
	}{
		{"empty_brief", "", nil, []bool{true, false, false, false, false}, false, 0},
		{"empty_code_start", "", nil, []bool{false, true, false, false, false}, false, 0},
		{"empty_code_lang", "", nil, []bool{false, false, true, false, false}, false, 0},
		{"empty_code_content", "", nil, []bool{false, false, false, true, false}, false, 0},
		{"empty_code_end", "", nil, []bool{false, false, false, false, true}, false, 0},
		// C/src/scanner.c:84-86: brief_text reaching EOF without newline or */ returns false.
		{"brief_no_final_newline", "hello world", nil, []bool{true, false, false, false, false}, false, 0},
		// C/src/scanner.c:72-78: brief_text stops before */ without needing a trailing newline.
		{"brief_closes_with_star_slash", "hello world*/", nil, []bool{true, false, false, false, false}, true, syms[doxygenTokBriefText]},
		// C/src/scanner.c:54: BRIEF_TEXT skipped when CODE_BLOCK_LANGUAGE is also valid.
		{"brief_skipped_when_lang_valid", "hello\n", nil, []bool{true, false, true, false, false}, true, syms[doxygenTokCodeBlockLanguage]},
		// C/src/scanner.c:116-129: backtick fence followed by alpha produces CODE_BLOCK_START.
		{"code_block_start_backticks", "```cpp\n", nil, []bool{false, true, false, false, false}, true, syms[doxygenTokCodeBlockStart]},
		// C/src/scanner.c:125: backtick fence not followed by alpha fails.
		{"code_block_start_no_alpha", "```123\n", nil, []bool{false, true, false, false, false}, false, 0},
		// C/src/scanner.c:135-147: code_block_language accepts alnum followed by spaces and \n or }.
		{"code_block_lang_brace", "cpp }", nil, []bool{false, false, true, false, false}, true, syms[doxygenTokCodeBlockLanguage]},
		{"code_block_lang_no_final_newline", "cpp", nil, []bool{false, false, true, false, false}, false, 0},
		// C/src/scanner.c:188-203: code_block_content stops at @endcode even without trailing newline.
		{"code_block_content_at_endcode", "int x = 1;@endcode", nil, []bool{false, false, false, true, false}, true, syms[doxygenTokCodeBlockContent]},
		// C/src/scanner.c:164-170: code_block_content skips NUL bytes until @endcode.
		{"code_block_content_nul_byte", "a\x00b@endcode", nil, []bool{false, false, false, true, false}, true, syms[doxygenTokCodeBlockContent]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := sc.Create()
			defer sc.Destroy(p)
			if tc.state != nil {
				sc.Deserialize(p, tc.state)
			}
			lx := newPortParityLexer([]byte(tc.input), 0, 0, 0)
			portInstallObserver(lx)
			ok := sc.Scan(p, lx, tc.valid)
			res := portObserve(lx, ok)
			if res.ok != tc.want {
				t.Fatalf("Scan(%q) = %v, want %v", tc.input, res.ok, tc.want)
			}
			if tc.want && res.sym != tc.sym {
				t.Fatalf("Scan(%q) sym = %d, want %d", tc.input, res.sym, tc.sym)
			}
		})
	}

	// C/src/scanner.c:24-49: Serialize/Deserialize round-trip, signed-char sign
	// extension, and length==0 preserving prior state.
	t.Run("serialize_deserialize_signed_char_and_zero_len", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)
		var buf [8]byte

		// Normal 2-byte state round-trip.
		sc.Deserialize(p, []byte{3, 4})
		if n := sc.Serialize(p, buf[:]); n != 2 || buf[0] != 3 || buf[1] != 4 {
			t.Fatalf("Serialize after [3,4] = (%d, %v), want (2, [3 4])", n, buf[:n])
		}

		// Length 0 leaves existing state untouched (C/src/scanner.c:39-48).
		sc.Deserialize(p, nil)
		if n := sc.Serialize(p, buf[:]); n != 2 || buf[0] != 3 || buf[1] != 4 {
			t.Fatalf("Serialize after nil = (%d, %v), want (2, [3 4])", n, buf[:n])
		}

		// High-bit byte sign-extends via (uint32_t)(signed char)buffer[i] > 255,
		// so Serialize returns 0 (C/src/scanner.c:27-29, 40-41).
		sc.Deserialize(p, []byte{0x80, 0})
		if n := sc.Serialize(p, buf[:]); n != 0 {
			t.Fatalf("Serialize after [0x80, 0] = %d, want 0", n)
		}
	})

	// C/src/scanner.c:107-133, 172-186, 208-225: backtick fence start -> content -> end.
	t.Run("backtick_fence_lifecycle", func(t *testing.T) {
		p := sc.Create()
		defer sc.Destroy(p)

		lxStart := newPortParityLexer([]byte("  ```cpp\n"), 0, 0, 0)
		portInstallObserver(lxStart)
		resStart := portObserve(lxStart, sc.Scan(p, lxStart, []bool{false, true, false, false, false}))
		if !resStart.ok || resStart.sym != syms[doxygenTokCodeBlockStart] || resStart.start != 2 || resStart.end != 5 {
			t.Fatalf("code_block_start = %+v, want ok=true sym=%d [2,5)", resStart, syms[doxygenTokCodeBlockStart])
		}
		var state [4]byte
		if n := sc.Serialize(p, state[:]); n != 2 || state[0] != 3 || state[1] != 2 {
			t.Fatalf("state after start = (%d, %v), want (2, [3 2])", n, state[:n])
		}

		lxContent := newPortParityLexer([]byte("int x;\n  ```\n"), 0, 0, 0)
		portInstallObserver(lxContent)
		resContent := portObserve(lxContent, sc.Scan(p, lxContent, []bool{false, false, false, true, false}))
		if !resContent.ok || resContent.sym != syms[doxygenTokCodeBlockContent] || resContent.start != 0 || resContent.end != 9 {
			t.Fatalf("code_block_content = %+v, want ok=true sym=%d [0,9)", resContent, syms[doxygenTokCodeBlockContent])
		}

		lxEnd := newPortParityLexer([]byte("```\n"), 0, 0, 0)
		portInstallObserver(lxEnd)
		resEnd := portObserve(lxEnd, sc.Scan(p, lxEnd, []bool{false, false, false, false, true}))
		if !resEnd.ok || resEnd.sym != syms[doxygenTokCodeBlockEnd] || resEnd.start != 0 || resEnd.end != 3 {
			t.Fatalf("code_block_end = %+v, want ok=true sym=%d [0,3)", resEnd, syms[doxygenTokCodeBlockEnd])
		}
	})
}
