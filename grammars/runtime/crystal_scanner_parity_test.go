//go:build !grammar_subset

package grammarruntime

import (
	"context"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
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
	checkRegisteredScanner(t, "crystal", CrystalExternalScanner{})
}

// TestCrystalSerializeMatchesPinnedC verifies C/src/scanner.c:2108-2205 wire layout
// (2 flags, literals count + 4-byte records, heredocs count + entries; no placeholder bytes).
func TestCrystalSerializeMatchesPinnedC(t *testing.T) {
	sc := CrystalExternalScanner{}
	st := sc.Create()

	portWantScan(t, "string start", portScan(sc, st, `"hi"`, cryValidMask(cryExactStringLiteralStart)), true, crySymOf(cryExactStringLiteralStart), 1)
	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := []byte{0, 0, 1, '"', '"', 0, cryLitString, 0}
	if string(buf[:n]) != string(want) {
		t.Fatalf("state %v, want %v", buf[:n], want)
	}

	back := sc.Create()
	sc.Deserialize(back, buf[:n])
	portWantScan(t, "string content", portScanAt(sc, back, `"hi"`, 1, cryValidMask(cryExactDelimitedStringContents)), true, crySymOf(cryExactDelimitedStringContents), 3)
	portWantScan(t, "string end", portScanAt(sc, back, `"hi"`, 3, cryValidMask(cryExactStringLiteralEnd)), true, crySymOf(cryExactStringLiteralEnd), 4)
}

// TestCrystalBinaryStarAndWhitespaceFollowC covers C/src/scanner.c:297-357 and :1439-1485.
func TestCrystalBinaryStarAndWhitespaceFollowC(t *testing.T) {
	sc := CrystalExternalScanner{}
	portWantScan(t, "binary star", portScan(sc, sc.Create(), "* b", cryValidMask(cryExactUnaryStar, cryExactBinaryStar)), true, crySymOf(cryExactBinaryStar), 1)
	portWantScan(t, "unary star", portScan(sc, sc.Create(), " *b", cryValidMask(cryExactUnaryStar, cryExactBinaryStar)), true, crySymOf(cryExactUnaryStar), 2)
	portWantScan(t, "line break before range", portScan(sc, sc.Create(), "\n..b", cryValidMask(cryExactLineBreak)), true, crySymOf(cryExactLineBreak), 1)
	got := portScan(sc, sc.Create(), "\n.foo", cryValidMask(cryExactLineBreak))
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
		st := sc.Create()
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
				portScan(sc, sc.Create(), src, m)
			}
		}
	})
}

// TestCrystalSplatLookaheadBoundedStack pins C/src/scanner.c:912-1049,1163-1193:
// a splat lookahead must not grow the Go stack with the number of splat/paren
// units. The deep case runs in a child process capped at a 256 KiB stack so a
// fatal stack overflow cannot take down this process.
func TestCrystalSplatLookaheadBoundedStack(t *testing.T) {
	if os.Getenv("GOTREESITTER_CRYSTAL_BOUNDED_STACK_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCrystalSplatLookaheadBoundedStack$", "-test.count=1", "-test.timeout=60s", "-test.v")
		cmd.Env = append(os.Environ(), "GOTREESITTER_CRYSTAL_BOUNDED_STACK_CHILD=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bounded-stack child: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "--- PASS: TestCrystalSplatLookaheadBoundedStack") {
			t.Fatalf("bounded-stack child did not pass:\n%s", out)
		}
		return
	}
	debug.SetMaxStack(256 << 10)

	sc := CrystalExternalScanner{}
	braceMask := cryValidMask(cryExactStartOfBraceBlock, cryExactStartOfTupleType)
	hashMask := cryValidMask(cryExactStartOfHashOrTuple, cryExactStartOfTupleType)
	cases := []struct {
		name    string
		input   string
		valid   []bool
		wantOK  bool
		wantSym gotreesitter.Symbol
		wantEnd uint32
		wantPos int
	}{
		{"empty_input", "", braceMask, false, 0, 0, 0},
		{"brace_without_final_newline", "{", braceMask, true, crySymOf(cryExactStartOfBraceBlock), 1, 1},
		{"type_without_final_newline", "{A", braceMask, true, crySymOf(cryExactStartOfTupleType), 1, len("{A")},
		{"splat_type", "{*A", braceMask, true, crySymOf(cryExactStartOfTupleType), 1, len("{*A")},
		{"splat_paren_type", "{*(A", braceMask, true, crySymOf(cryExactStartOfTupleType), 1, len("{*(A")},
		{"paren_type", "{(A", braceMask, true, crySymOf(cryExactStartOfTupleType), 1, len("{(A")},
		{"splat_named_tuple_brace_mask", "{*a:}", braceMask, true, crySymOf(cryExactStartOfBraceBlock), 1, len("{*a:")},
		{"splat_named_tuple_is_not_named_beneath_splat", "{*a:}", hashMask, true, crySymOf(cryExactStartOfHashOrTuple), 1, len("{*a:")},
		{"named_tuple_without_splat", "{a:}", hashMask, true, crySymOf(cryExactStartOfNamedTuple), 1, len("{a:")},
		{"splat_without_colon", "{*a", braceMask, true, crySymOf(cryExactStartOfBraceBlock), 1, len("{*a")},
		{"double_splat_rejected", "{**A", braceMask, true, crySymOf(cryExactStartOfBraceBlock), 1, len("{*")},
		{"splat_at_eof", "{*", braceMask, true, crySymOf(cryExactStartOfBraceBlock), 1, len("{*")},
	}
	for _, tc := range cases {
		got := portScan(sc, sc.Create(), tc.input, tc.valid)
		if got.ok != tc.wantOK || got.pos != tc.wantPos {
			t.Fatalf("%s: got ok=%v pos=%d, want ok=%v pos=%d", tc.name, got.ok, got.pos, tc.wantOK, tc.wantPos)
		}
		if tc.wantOK && (!got.hasTok || got.sym != tc.wantSym || got.start != 0 || got.end != tc.wantEnd) {
			t.Fatalf("%s: got hasTok=%v sym=%d [%d,%d), want sym=%d [0,%d)", tc.name, got.hasTok, got.sym, got.start, got.end, tc.wantSym, tc.wantEnd)
		}
	}

	deep := "{" + strings.Repeat("*(", 32768) + "A"
	got := portScan(sc, sc.Create(), deep, braceMask)
	wantSym := crySymOf(cryExactStartOfTupleType)
	if !got.ok || !got.hasTok || got.sym != wantSym || got.start != 0 || got.end != 1 || got.pos != len(deep) {
		t.Fatalf("deep splat lookahead: got ok=%v hasTok=%v sym=%d [%d,%d) pos=%d, want ok=true sym=%d [0,1) pos=%d", got.ok, got.hasTok, got.sym, got.start, got.end, got.pos, wantSym, len(deep))
	}
}
