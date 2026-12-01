//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C references are src/scanner.c and src/tag.h of the pinned tree-sitter-astro commit.

func astroValidMask(toks ...int) []bool {
	v := make([]bool, astroTokenCount)
	for _, t := range toks {
		v[t] = true
	}
	return v
}

func astroSymOf(tok int) gotreesitter.Symbol { return astroDefaultSymTable[tok] }

func astroWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scan did not finish within 10s")
	}
}

// TestAstroScannerIsRegisteredAndBindsThroughTheCore pins the scanmode registration.
func TestAstroScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "astro", AstroExternalScanner{}, true, func(payload any) bool { return payload.(*astroState).On() })
}

// TestAstroTagNumbersAndStateFollowC verifies astro's lowercase tag table (C/src/tag.h:6-284)
// and C wire layout (C/src/scanner.c:37-110), including FRAGMENT and INTERPOLATION.
func TestAstroTagNumbersAndStateFollowC(t *testing.T) {
	sc := AstroExternalScanner{}
	st := cFaithfulPayload(sc)

	portWantScan(t, "lowercase script", portScan(sc, st, "script>", astroValidMask(astroTokStartTagName)), true, astroSymOf(astroTokScriptStartTagName), 6)
	portWantScan(t, "fragment open", portScan(sc, st, ">", astroValidMask(astroTokStartTagName)), true, astroSymOf(astroTokFragmentTagDelim), 1)
	portWantScan(t, "interpolation open", portScan(sc, st, "{", astroValidMask(astroTokInterpolationStart)), true, astroSymOf(astroTokInterpolationStart), 1)

	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := []byte{3, 0, 3, 0, byte(astroExactScript), byte(astroExactFragment), byte(astroExactInterpolation)}
	if string(buf[:n]) != string(want) {
		t.Fatalf("state %v, want %v", buf[:n], want)
	}

	back := cFaithfulPayload(sc)
	sc.Deserialize(back, buf[:n])
	portWantScan(t, "interpolation close", portScan(sc, back, "}", astroValidMask(astroTokInterpolationEnd)), true, astroSymOf(astroTokInterpolationEnd), 1)
	portWantScan(t, "fragment close", portScan(sc, back, ">", astroValidMask(astroTokEndTagName)), true, astroSymOf(astroTokFragmentTagDelim), 1)
	portWantScan(t, "script close", portScan(sc, back, "script>", astroValidMask(astroTokEndTagName)), true, astroSymOf(astroTokEndTagName), 6)
}

// TestAstroSelfClosingWithNoOpenTagReturnsStartTagNameLikeC verifies C/src/scanner.c:463-474:
// with an empty stack C returns true leaving result_symbol at 0 (START_TAG_NAME).
func TestAstroSelfClosingWithNoOpenTagReturnsStartTagNameLikeC(t *testing.T) {
	sc := AstroExternalScanner{}
	portWantScan(t, "empty stack", portScanAt(sc, cFaithfulPayload(sc), "T/>", 1, astroValidMask(astroTokSelfClosingTagDelim)), true, astroSymOf(astroTokStartTagName), 3)
}

// TestAstroSerializeLimitAndStrncpyFollowC verifies C/src/scanner.c:37-110 truncation at 1024 bytes
// and CheckpointIncomplete reporting.
func TestAstroSerializeLimitAndStrncpyFollowC(t *testing.T) {
	sc := AstroExternalScanner{}
	st := sc.Create().(*astroState)
	st.SetCFaithful(true)
	for i := 0; i < 5; i++ {
		st.exactTags = append(st.exactTags, astroExactTag{typ: astroExactCustom, name: bytesRepeat('a', 255)})
	}
	buf := make([]byte, 4096)
	n := sc.Serialize(st, buf)
	if n != 775 || buf[0] != 3 || buf[2] != 5 {
		t.Fatalf("state length %d written %d held %d, want 775, 3, 5", n, buf[0], buf[2])
	}
	if !st.CheckpointIncomplete() {
		t.Fatal("truncated tag stack reported complete checkpoint")
	}
	back := sc.Create().(*astroState)
	back.SetCFaithful(true)
	sc.Deserialize(back, buf[:n])
	if len(back.exactTags) != 5 || back.exactTags[3].typ != astroExactEnd {
		t.Fatalf("deserialized %d tags, want 5 with END_ padding", len(back.exactTags))
	}
	st.exactTags = []astroExactTag{{typ: astroExactCustom, name: bytesRepeat('b', 256)}}
	if n := sc.Serialize(st, buf); n != 261 || !st.CheckpointIncomplete() {
		t.Fatalf("oversized custom name: length=%d incomplete=%v, want 261 and true", n, st.CheckpointIncomplete())
	}
	st.exactTags[0].name = st.exactTags[0].name[:255]
	if n := sc.Serialize(st, buf); n != 261 || st.CheckpointIncomplete() {
		t.Fatalf("representable custom name: length=%d incomplete=%v, want 261 and false", n, st.CheckpointIncomplete())
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

// TestAstroRawTextEmptyStackDoesNotPanic records the upstream C fault at
// C/src/scanner.c:315 (array_back on an empty tag stack when RAW_TEXT is valid)
// and verifies the Go port fails closed without panicking.
func TestAstroRawTextEmptyStackDoesNotPanic(t *testing.T) {
	sc := AstroExternalScanner{}
	got := portScan(sc, cFaithfulPayload(sc), "hello</script>", astroValidMask(astroTokRawText))
	if got.ok {
		t.Fatalf("empty-stack RAW_TEXT succeeded, want false: %+v", got)
	}
}

// TestAstroEmptyInputAndNoFinalNewlineTerminate exercises every token path on empty
// and unterminated inputs under a timeout.
func TestAstroEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := AstroExternalScanner{}
	astroWithTimeout(t, func() {
		inputs := []string{
			"",
			"<",
			"</",
			"<!",
			"<!--",
			"<!-- x",
			"<div",
			"---",
			"const x = 1",
			"const x = `hi ${a}`",
			"a + b",
			"`hello",
			"{",
			"}",
			"/*",
			"// comment",
		}
		for _, src := range inputs {
			for mask := 0; mask < 1<<astroTokenCount; mask += 137 {
				valid := make([]bool, astroTokenCount)
				for i := range valid {
					valid[i] = mask&(1<<i) != 0
				}
				portScan(sc, cFaithfulPayload(sc), src, valid)
			}
		}
	})
}
