//go:build !grammar_subset || grammar_subset_scala

package grammarruntime

import (
	"bytes"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter/internal/scanmode"
)

// The pinned C scanner (tree-sitter-scala db390f312a54, src/scanner.c) tells the
// end of the input from a NUL byte with lexer->eof (scanner.c:385 and 18 more
// sites). The port took lookahead 0 for the end, so a NUL byte in a string, a
// comment or a layout run ended the scan early. The scanner differential test
// found 54 ordinary and 17 mask calls that differed on inputs with a NUL byte.
func TestScalaScannerNulByteIsNotTheEndOfInput(t *testing.T) {
	nul := newScalaExternalLexer([]byte("\x00x"), 0, 0, 0)
	if scaIsEOF(nul) {
		t.Fatal("a NUL byte before more input was read as the end of the input")
	}
	nul.Advance(false)
	nul.Advance(false)
	if !scaIsEOF(nul) {
		t.Fatal("the end of the input was not read as the end of the input")
	}
	if !scaIsEOF(newScalaExternalLexer(nil, 0, 0, 0)) {
		t.Fatal("empty input was not the end of the input")
	}
}

func TestScalaScannerModifierNeedsDecodedLookahead(t *testing.T) {
	for _, tc := range []struct {
		source string
		token  int
		found  bool
	}{
		{"", scaTokErasedModifier, false},
		{"erased\xff", scaTokErasedModifier, false},
		{"inline\xc3", scaTokInlineModifier, false},
		{"tracked\xef\xbf\xbd", scaTokTrackedModifier, true},
	} {
		valid := make([]bool, scaTokenCount)
		valid[tc.token] = true
		scanner := ScalaExternalScanner{}
		lexer := newScalaExternalLexer([]byte(tc.source), 0, 0, 0)
		if found := scanner.Scan(scanner.Create(), lexer, valid); found != tc.found {
			t.Errorf("scan %q: found=%v, want %v", tc.source, found, tc.found)
		}
	}
}

// The saved state has the C layout (scanner.c:163-188): five little-endian int16
// fields, then the indents, with no frame and no count.
func TestScalaScannerSerializeMatchesCLayout(t *testing.T) {
	state := scalaState{
		indents:             []int16{2, 4},
		lastIndentationSize: 3,
		lastNewlineCount:    1,
		lastColumn:          7,
		lastChar:            10,
		afterColonEol:       1,
	}
	buf := make([]byte, 4096)
	size := (ScalaExternalScanner{}).Serialize(&state, buf)
	want := []byte{3, 0, 1, 0, 7, 0, 10, 0, 1, 0, 2, 0, 4, 0}
	if !bytes.Equal(buf[:size], want) {
		t.Fatalf("saved state = %v, want %v", buf[:size], want)
	}

	// C refuses a state that does not fit its 1024-byte buffer (scanner.c:166).
	full := scalaState{indents: make([]int16, (1024-10)/2)}
	if n := (ScalaExternalScanner{}).Serialize(&full, buf); n != 1024 {
		t.Fatalf("largest state = %d bytes, want 1024", n)
	}
	full.indents = append(full.indents, 0)
	if n := (ScalaExternalScanner{}).Serialize(&full, buf); n != 0 {
		t.Fatalf("a state over the C buffer saved %d bytes, want 0", n)
	}

	// The default state has a non-empty save, so it differs from an absent one.
	def := (ScalaExternalScanner{}).Create().(*scalaState)
	if n := (ScalaExternalScanner{}).Serialize(def, buf); n != scalaScannerCheckpointHeader {
		t.Fatalf("default state = %d bytes, want %d", n, scalaScannerCheckpointHeader)
	}
}

// Empty input and input without a final newline end every scan within a bound,
// for every single valid symbol and for the all-valid error mask.
func TestScalaScannerEmptyAndUnterminatedInputTerminate(t *testing.T) {
	inputs := []string{"", "x", "val x = 1", "\"abc", "/* open", "def f =\n  x", "s\"a${b"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := ScalaExternalScanner{}
		for _, input := range inputs {
			for sym := -1; sym < scaTokenCount; sym++ {
				valid := make([]bool, scaTokenCount)
				for i := range valid {
					valid[i] = sym < 0 // sym == -1 is the error mask
				}
				if sym >= 0 {
					valid[sym] = true
				}
				state := scanner.Create().(*scalaState)
				scanner.Scan(state, newScalaExternalLexer([]byte(input), 0, 0, 0), valid)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("a scan did not finish within 30 seconds")
	}
}

func TestScalaScannerIsRegisteredForTheCore(t *testing.T) {
	for _, scanner := range []any{ScalaExternalScanner{}, scalaCertifiedExternalScanner{}} {
		if _, ok := scanmode.Lookup(scanner); !ok {
			t.Fatalf("%T is not registered with scanmode", scanner)
		}
	}
}
