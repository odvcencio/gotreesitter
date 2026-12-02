//go:build !grammar_subset || grammar_subset_perl

package grammarruntime

import (
	"bytes"
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/internal/scanmode"
	"github.com/odvcencio/gotreesitter/internal/scanner"
)

func newPerlExternalLexer(source []byte, pos int, row, col uint32) *gotreesitter.ExternalLexer {
	return scanner.NewHostLexer[*gotreesitter.ExternalLexer](source, pos, row, col)
}

// The pinned C scanner (tree-sitter-perl 8917c6e94b30, src/scanner.c) finds a
// character class with tsp_strchr, which also matches the terminating NUL
// (scanner.c:6-13). So lookahead 0, the end of the input or a NUL byte, is in
// every set: is_interpolation_escape(0) is true, and `${` accepts it. The port used
// strings.ContainsRune, which is false for 0. The scanner differential test found
// 4,195 differing calls in 49,444 on the earlier port.
func TestPerlScannerStrchrMatchesNul(t *testing.T) {
	if !plInterpolationEscape(0) {
		t.Fatal("is_interpolation_escape(0) is false; C's tsp_strchr finds the NUL terminator")
	}
	if plInterpolationEscape(-1) || plInterpolationEscape('a') || !plInterpolationEscape('$') {
		t.Fatal("is_interpolation_escape is wrong for -1, 'a' or '$'")
	}
	if !plStrchr("${", 0) || plStrchr("${", 'x') || !plStrchr("${", '{') {
		t.Fatal("tsp_strchr is wrong")
	}
}

// The identifier and whitespace classes are the tables of src/tsp_unicode.h, not Go's
// unicode package. U+00AA (feminine ordinal) is a letter to Go but not in the pinned
// id_start table; U+0085 and U+00A0 are whitespace; U+200B is not.
func TestPerlScannerUsesPinnedUnicodeTables(t *testing.T) {
	for _, c := range []int32{'a', '_', 0xc0, 0x3b1} {
		if !plIsIDFirstC(c) {
			t.Errorf("U+%04X should start an identifier", c)
		}
	}
	if plIsIDFirstC(0xaa) {
		t.Error("U+00AA must not start an identifier in the pinned table")
	}
	for _, c := range []int32{'0', 0x300} {
		if plIsIDFirstC(c) || !plIsIDContC(c) {
			t.Errorf("U+%04X should continue but not start an identifier", c)
		}
	}
	for _, c := range []int32{' ', '\n', 0x85, 0xa0, 0x3000} {
		if !plIsTSPWhitespace(c) {
			t.Errorf("U+%04X should be whitespace", c)
		}
	}
	for _, c := range []int32{0, 'a', 0x200b, -1} {
		if plIsTSPWhitespace(c) {
			t.Errorf("U+%04X should not be whitespace", c)
		}
	}
}

// The saved state is the raw C struct layout (scanner.c:311-335): the quote count, the
// quotes (open, close, count as int32), three heredoc bytes, then the TSPString
// (int length and eight int32).
func TestPerlScannerSerializeMatchesCLayout(t *testing.T) {
	st := &plState{
		quotes:              []plQuote{{open: '(', close: ')', count: 2}},
		heredocInterpolates: true,
		heredocState:        plHeredocContinue,
	}
	st.heredocDelim.push('E')
	st.heredocDelim.push('O')
	buf := make([]byte, 4096)
	n := (PerlExternalScanner{}).Serialize(st, buf)
	if want := 1 + 12 + 3 + 36; n != want {
		t.Fatalf("saved state = %d bytes, want %d", n, want)
	}
	want := []byte{1, '(', 0, 0, 0, ')', 0, 0, 0, 2, 0, 0, 0, 1, 0, byte(plHeredocContinue), 2, 0, 0, 0, 'E', 0, 0, 0, 'O', 0, 0, 0}
	if !bytes.Equal(buf[:len(want)], want) {
		t.Fatalf("saved state starts %v, want %v", buf[:len(want)], want)
	}
	var back plState
	(PerlExternalScanner{}).Deserialize(&back, buf[:n])
	again := make([]byte, 4096)
	if m := (PerlExternalScanner{}).Serialize(&back, again); m != n || !bytes.Equal(again[:m], buf[:n]) {
		t.Fatal("a restored state does not save the same bytes")
	}
}

func TestPerlScannerReportsIncompleteCheckpoint(t *testing.T) {
	scanner := PerlExternalScanner{}
	state := scanner.Create().(*plState)
	checkpoint, ok := any(state).(interface{ CheckpointIncomplete() bool })
	if !ok {
		t.Fatal("scanner does not report incomplete checkpoints")
	}
	for _, tc := range []struct {
		name       string
		quotes     int
		capacity   int
		written    int
		incomplete bool
	}{
		{name: "fits core buffer", quotes: 82, capacity: 1024, written: 1024},
		{name: "exceeds core buffer", quotes: 83, capacity: 1024, incomplete: true},
		{name: "fits legacy buffer", quotes: 83, capacity: 4096, written: 1036},
		{name: "exceeds count field", quotes: 256, capacity: 4096, written: 3100, incomplete: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state.quotes = make([]plQuote, tc.quotes)
			if n := scanner.Serialize(state, make([]byte, tc.capacity)); n != tc.written || checkpoint.CheckpointIncomplete() != tc.incomplete {
				t.Fatalf("bytes = %d, incomplete = %t, want %d and %t", n, checkpoint.CheckpointIncomplete(), tc.written, tc.incomplete)
			}
		})
	}
}

// C's deserialize of an empty buffer clears the quote stack and keeps the heredoc
// fields (scanner.c:339-342).
func TestPerlScannerEmptyDeserializeClearsOnlyQuotes(t *testing.T) {
	st := &plState{quotes: []plQuote{{open: '(', close: ')'}}, heredocInterpolates: true, heredocState: plHeredocEnd}
	(PerlExternalScanner{}).Deserialize(st, nil)
	if len(st.quotes) != 0 || !st.heredocInterpolates || st.heredocState != plHeredocEnd {
		t.Fatalf("state after an empty restore = %+v", st)
	}
}

func TestPerlScannerEmptyAndUnterminatedInputTerminate(t *testing.T) {
	inputs := []string{"", "x", "my $x = 1;", "q(abc", "\"abc", "<<EOT\nabc", "=pod\nabc", "$x{", "-", "sub f(", "s/a/b"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := PerlExternalScanner{}
		for _, input := range inputs {
			for sym := -1; sym < plTokenCount; sym++ {
				valid := make([]bool, plTokenCount)
				for i := range valid {
					valid[i] = sym < 0
				}
				if sym >= 0 {
					valid[sym] = true
				}
				state := scanner.Create().(*plState)
				state.pushQuote('(')
				scanner.Scan(state, newPerlExternalLexer([]byte(input), 0, 0, 0), valid)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("a scan did not finish within 30 seconds")
	}
}

func TestPerlScannerIsRegisteredForTheCore(t *testing.T) {
	if _, ok := scanmode.Lookup(PerlExternalScanner{}); !ok {
		t.Fatal("PerlExternalScanner is not registered with scanmode")
	}
}
