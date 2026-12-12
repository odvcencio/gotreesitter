//go:build !grammar_subset || grammar_subset_d

package grammarruntime

import (
	"strings"
	"testing"
	"time"
)

// dPortScanWithTimeout runs one D scan with a safety ceiling, never as the
// correctness assertion. The -timeout flag on the test command is the backstop.
func dPortScanWithTimeout(t *testing.T, src string, valid []bool) portScanResult {
	t.Helper()
	scanner := DExternalScanner{}
	done := make(chan portScanResult, 1)
	go func() { done <- portScan(scanner, scanner.Create(), src, valid) }()
	select {
	case got := <-done:
		return got
	case <-time.After(10 * time.Second):
		t.Fatalf("D scan of %q did not finish within 10s", src)
		return portScanResult{}
	}
}

func dStringMask() []bool {
	valid := make([]bool, dTokenCount)
	valid[dTokString] = true
	return valid
}

// tree-sitter-d src/scanner.c:58-90 (match_delimited_string) and :545-566
// (dispatch) pin delimited strings, including nested openers, a failed
// closing-candidate retry, and the single c/d/w suffix from :45-56.
func TestDScannerDelimitedStringsCParity(t *testing.T) {
	valid := dStringMask()
	sym := dDefaultSymTable[dTokString]
	for _, tc := range []struct {
		name string
		src  string
		ok   bool
		end  uint32
	}{
		{"slash-delimited", `q"/x/"`, true, 6},
		{"failed-candidate-retry", `q"{x}}"`, true, 7},
		{"empty-paired-parens", `q"()"`, false, 0},
		{"empty-paired-brackets", `q"[]"`, false, 0},
		{"empty-paired-braces", `q"{}"`, false, 0},
		{"empty-paired-angle", `q"<>"`, false, 0},
		{"empty-unpaired-slash", `q"//"`, false, 0},
		{"paren-w-suffix", `q"(x)"w`, true, 7},
		{"bracket-c-suffix", `q"[x]"c`, true, 7},
		{"angle-d-suffix", `q"<x>"d`, true, 7},
		{"nested-braces", `q"{a{b}c}"`, true, 10},
		{"nested-empty-outer-content", `q"((x))"`, true, 8},
		{"unterminated-slash", `q"/x`, false, 0},
		{"suffix-free-paren", `q"(x)"`, true, 6},
		{"unsupported-suffix-not-consumed", `q"(x)"x`, true, 6},
		{"only-one-suffix-consumed", `q"(x)"cw`, true, 7},
		{"candidate-then-content-then-close", `q"{x}y}"`, true, 8},
		{"empty-input", ``, false, 0},
		{"no-final-newline-incomplete-q", `q`, false, 0},
		{"no-final-newline-missing-opener", `q"`, false, 0},
		{"bare-q-quote-quote", `q""`, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dPortScanWithTimeout(t, tc.src, valid)
			portWantScan(t, tc.name, got, tc.ok, sym, tc.end)
		})
	}
	// Invalid masks: no string token, and an empty mask.
	intOnly := make([]bool, dTokenCount)
	intOnly[dTokIntLiteral] = true
	for _, tc := range []struct {
		name  string
		valid []bool
	}{
		{"int-only-mask", intOnly},
		{"empty-mask", make([]bool, dTokenCount)},
		{"zero-length-mask", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dPortScanWithTimeout(t, `q"(x)"`, tc.valid)
			portWantScan(t, tc.name, got, false, sym, 0)
		})
	}
}

// tree-sitter-d src/scanner.c:93-157 (match_heredoc_string) and :34-37
// (is_eol) pin heredoc termination at EOF and all four line endings.
func TestDScannerHeredocTermination(t *testing.T) {
	valid := dStringMask()
	sym := dDefaultSymTable[dTokString]
	eols := []struct{ name, sep string }{
		{"LF", "\n"},
		{"CRLF", "\r\n"},
		{"CR", "\r"},
		{"U+2028", "\u2028"},
		{"U+2029", "\u2029"},
	}
	for _, eol := range eols {
		src := "q\"END" + eol.sep + "x" + eol.sep + "END\""
		t.Run("eof-closer-"+eol.name, func(t *testing.T) {
			got := dPortScanWithTimeout(t, src, valid)
			portWantScan(t, "eof-closer-"+eol.name, got, true, sym, uint32(len(src)))
		})
	}
	for _, tc := range []struct {
		name string
		src  string
		ok   bool
		end  uint32
	}{
		{"lf-exact-eof-12-bytes", "q\"END\nx\nEND\"", true, 12},
		{"closer-followed-by-semicolon", "q\"END\nx\nEND\";", true, 12},
		{"closer-c-suffix", "q\"END\nx\nEND\"c", true, 13},
		{"closer-d-suffix", "q\"END\nx\nEND\"d", true, 13},
		{"closer-w-suffix", "q\"END\nx\nEND\"w", true, 13},
		{"closer-unsupported-suffix", "q\"END\nx\nEND\"x", true, 12},
		{"mismatched-line-then-closer", "q\"END\nENX\"\nEND\"", true, uint32(len("q\"END\nENX\"\nEND\""))},
		{"partial-line-then-closer", "q\"END\nEN\nEND\"", true, uint32(len("q\"END\nEN\nEND\""))},
		{"space-after-opening-identifier", "q\"END x\nEND\"", true, uint32(len("q\"END x\nEND\""))},
		{"digit-start-identifier", "q\"1END\nx\n1END\"", true, uint32(len("q\"1END\nx\n1END\""))},
		{"underscore-start-identifier", "q\"_END\nx\n_END\"", true, uint32(len("q\"_END\nx\n_END\""))},
		{"missing-closing-quote", "q\"END\nx\nEND", false, 0},
		{"missing-closing-identifier", "q\"END\nx\n", false, 0},
		{"missing-newline-after-identifier", "q\"END", false, 0},
		{"empty-input", "", false, 0},
		{"just-q", "q", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dPortScanWithTimeout(t, tc.src, valid)
			portWantScan(t, tc.name, got, tc.ok, sym, tc.end)
		})
	}
	for _, n := range []int{255, 256, 257} {
		ident := strings.Repeat("A", n)
		src := "q\"" + ident + "\nx\n" + ident + "\""
		ok := n <= 256
		var end uint32
		if ok {
			end = uint32(len(src))
		}
		t.Run("identifier-length", func(t *testing.T) {
			got := dPortScanWithTimeout(t, src, valid)
			if got.ok != ok {
				t.Fatalf("identifier length %d: Scan = %v, want %v (got %+v)", n, got.ok, ok, got)
			}
			portWantScan(t, "identifier-length", got, ok, sym, end)
		})
	}
	t.Run("invalid-mask", func(t *testing.T) {
		v := make([]bool, dTokenCount)
		got := dPortScanWithTimeout(t, "q\"END\nx\nEND\"", v)
		portWantScan(t, "invalid-mask", got, false, sym, 0)
	})
}

// tree-sitter-d src/scanner.c:466-473 checks the decoded lookahead after
// !in/!is. A malformed byte decodes to -1 in C (TS_DECODE_ERROR), distinct
// from a valid U+FFFD, so it does not satisfy the non-ASCII rejection.
// See also TestDExternalScannerNumberDecoderError for the same distinction.
func TestDExternalScannerOperatorDecoderError(t *testing.T) {
	ops := []struct {
		name   string
		prefix string
		token  int
	}{
		{"not_in", "!in", dTokNotIn},
		{"not_is", "!is", dTokNotIs},
	}
	cases := []struct {
		name   string
		suffix string
		ok     bool
	}{
		{"malformed-byte-ff", "\xff", true},
		{"valid-replacement-char", "\ufffd", false},
		{"ascii-letter", "a", false},
		{"ascii-digit", "9", false},
		{"underscore", "_", true},
		{"u2028", "\u2028", true},
		{"u2029", "\u2029", true},
		{"eof", "", true},
		{"valid-non-ascii-letter", "\u00e9", false},
		{"nbsp", "\u00a0", false},
	}
	for _, op := range ops {
		sym := dDefaultSymTable[op.token]
		for _, tc := range cases {
			t.Run(op.name+"/"+tc.name, func(t *testing.T) {
				valid := make([]bool, dTokenCount)
				valid[op.token] = true
				src := op.prefix + tc.suffix
				got := dPortScanWithTimeout(t, src, valid)
				var end uint32
				if tc.ok {
					end = 3
				}
				portWantScan(t, op.name+"/"+tc.name, got, tc.ok, sym, end)
			})
		}
		other := dTokNotIn
		if op.token == dTokNotIn {
			other = dTokNotIs
		}
		t.Run(op.name+"/cross-operator-mask", func(t *testing.T) {
			valid := make([]bool, dTokenCount)
			valid[other] = true
			got := dPortScanWithTimeout(t, op.prefix+"\xff", valid)
			portWantScan(t, op.name+"/cross-operator-mask", got, false, sym, 0)
		})
		t.Run(op.name+"/empty-mask", func(t *testing.T) {
			valid := make([]bool, dTokenCount)
			got := dPortScanWithTimeout(t, op.prefix+"\xff", valid)
			portWantScan(t, op.name+"/empty-mask", got, false, sym, 0)
		})
		t.Run(op.name+"/zero-length-mask", func(t *testing.T) {
			got := dPortScanWithTimeout(t, op.prefix, nil)
			portWantScan(t, op.name+"/zero-length-mask", got, false, sym, 0)
		})
	}
	t.Run("whitespace-then-malformed-byte", func(t *testing.T) {
		valid := make([]bool, dTokenCount)
		valid[dTokNotIn] = true
		got := dPortScanWithTimeout(t, "! in\xff", valid)
		portWantScan(t, "whitespace-then-malformed-byte", got, true, dDefaultSymTable[dTokNotIn], 4)
	})
	t.Run("empty-input", func(t *testing.T) {
		valid := make([]bool, dTokenCount)
		valid[dTokNotIn], valid[dTokNotIs] = true, true
		got := dPortScanWithTimeout(t, "", valid)
		if got.ok {
			t.Fatalf("empty input: Scan = true, want false")
		}
	})
}

func TestDExternalScannerMaskAndBoundary(t *testing.T) {
	scanner := DExternalScanner{}
	valid := make([]bool, dTokenCount)
	valid[dTokNotIn] = true

	// tree-sitter-d src/scanner.c:463-469 leaves a masked token at its
	// final letter and allows an ASCII underscore after a valid operator.
	for _, tc := range []struct {
		name, text string
		ok         bool
		end, col   uint32
	}{
		{"masked operator", "!is ", false, 0, 2},
		{"underscore after operator", "!in_", true, 3, 3},
		{"nonbreaking space before operator", "\u00a0!in", false, 0, 0},
		{"nonbreaking space inside operator", "!\u00a0in", false, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := scanner.Create()
			got := portScan(scanner, payload, tc.text, valid)
			portWantScan(t, tc.name, got, tc.ok, dDefaultSymTable[dTokNotIn], tc.end)
			if got.col != tc.col {
				t.Errorf("scanner cursor column = %d, want %d", got.col, tc.col)
			}
		})
	}
}

func TestDExternalScannerNumberDecoderError(t *testing.T) {
	scanner := DExternalScanner{}
	valid := make([]bool, dTokenCount)
	valid[dTokIntLiteral], valid[dTokFloatLiteral] = true, true
	payload := scanner.Create()
	// tree-sitter-d src/scanner.c:380-391 tests the decoded value after
	// the period. A decoder error is -1, whereas U+FFFD is above 0x7f.
	portWantScan(t, "decoder error", portScan(scanner, payload, "1.\xff", valid),
		true, dDefaultSymTable[dTokFloatLiteral], 2)
	portWantScan(t, "replacement character", portScan(scanner, payload, "1.\ufffd", valid),
		true, dDefaultSymTable[dTokIntLiteral], 1)
}

// tree-sitter-d src/scanner.c:551,565 reads the opener into the C
// lookahead and :65,70 compares it against lexer->lookahead in
// match_delimited_string. A malformed byte decodes to -1
// (TS_DECODE_ERROR) in C, distinct from a genuine U+FFFD (0xFFFD), so
// neither can close a string delimited by the other.
func TestDScannerDelimitedStringDecoderError(t *testing.T) {
	valid := dStringMask()
	sym := dDefaultSymTable[dTokString]
	for _, tc := range []struct {
		name string
		src  string
		ok   bool
		end  uint32
	}{
		// Genuine U+FFFD opener: the malformed 0xff candidate is
		// content, and the string ends at the later genuine closer.
		{"genuine-opener-malformed-candidate", "q\"\ufffdx\xff\"\ufffd\"", true, uint32(len("q\"\ufffdx\xff\"\ufffd\""))},
		{"genuine-opener-malformed-candidate-only", "q\"\ufffdx\xff\"", false, 0},
		// Malformed 0xff opener: the genuine U+FFFD candidate is
		// content, and the string ends at the later 0xff closer.
		{"malformed-opener-genuine-candidate", "q\"\xffx\ufffd\"\xff\"", true, uint32(len("q\"\xffx\ufffd\"\xff\""))},
		{"malformed-opener-genuine-candidate-only", "q\"\xffx\ufffd\"", false, 0},
		{"empty-input", ``, false, 0},
		{"no-final-newline-genuine-opener", "q\"\ufffdx\xff", false, 0},
		{"no-final-newline-malformed-opener", "q\"\xffx\ufffd", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dPortScanWithTimeout(t, tc.src, valid)
			portWantScan(t, tc.name, got, tc.ok, sym, tc.end)
		})
	}
}
