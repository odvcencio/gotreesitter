//go:build !grammar_subset

package grammarruntime

import (
	"testing"
	"time"

	gotreesitter "github.com/odvcencio/gotreesitter"
)

// C references are src/scanner.c and src/tag.h of the pinned tree-sitter-vue commit.

func vueValidMask(toks ...int) []bool {
	v := make([]bool, vueTokenCount)
	for _, t := range toks {
		v[t] = true
	}
	return v
}

func vueSymOf(tok int) gotreesitter.Symbol { return vueDefaultSymTable[tok] }

func vueWithTimeout(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("scan did not finish within 10s")
	}
}

// TestVueScannerIsRegisteredAndBindsThroughTheCore pins the registration.
func TestVueScannerIsRegisteredAndBindsThroughTheCore(t *testing.T) {
	checkRegisteredScanner(t, "vue", VueExternalScanner{}, true, func(payload any) bool { return payload.(*vueState).On() })
}

// TestVueTemplateTagAndStateFollowC: scan_start_tag_name (scanner.c:244-270) gives the
// template tag its own token, and the saved state is the C layout (scanner.c:43-75) with
// the tag.h numbers.
func TestVueTemplateTagAndStateFollowC(t *testing.T) {
	sc := VueExternalScanner{}
	st := cFaithfulPayload(sc)
	portWantScan(t, "template", portScan(sc, st, "template>", vueValidMask(vueTokStartTagName)), true, vueSymOf(vueTokTemplateStartTagName), 8)
	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := []byte{1, 0, 1, 0, byte(htmlCType("TEMPLATE"))}
	if string(buf[:n]) != string(want) {
		t.Errorf("state %v, want %v", buf[:n], want)
	}
}

// TestVueTextFragmentAndInterpolationFollowC covers scanner.c:307-395 including empty input and
// input without a final newline, each under a timeout.
func TestVueTextFragmentAndInterpolationFollowC(t *testing.T) {
	sc := VueExternalScanner{}
	frag := vueValidMask(vueTokTextFragment)
	cases := []struct {
		name  string
		src   string
		valid []bool
		ok    bool
		sym   int
		end   uint32
	}{
		{"empty input", "", frag, false, 0, 0},
		{"text then tag", "hello <b>", frag, true, vueTokTextFragment, 6},
		{"text without final newline", "hello", frag, false, 0, 0},
		{"text then mustache", "a {{x}}", frag, true, vueTokTextFragment, 2},
		{"lone brace", "a { b <", frag, false, 0, 0},
		{"crlf then tag", "ab\r\n<c>", frag, true, vueTokTextFragment, 3},
		{"interpolation end", "x }}", vueValidMask(vueTokInterpolationText), true, vueTokInterpolationText, 2},
		{"interpolation single brace", "x } y", vueValidMask(vueTokInterpolationText), false, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vueWithTimeout(t, func() {
				got := portScan(sc, cFaithfulPayload(sc), tc.src, tc.valid)
				if tc.ok {
					portWantScan(t, tc.name, got, true, vueSymOf(tc.sym), tc.end)
				} else if got.ok {
					t.Errorf("Scan succeeded, want failure: %+v", got)
				}
			})
		})
	}
}

// TestVueSelfClosingWithNoOpenTagReturnsStartTagNameLikeC: scanner.c:292-304 returns true
// without setting a result symbol on an empty stack, so the lexer's initial symbol 0 stands.
func TestVueSelfClosingWithNoOpenTagReturnsStartTagNameLikeC(t *testing.T) {
	sc := VueExternalScanner{}
	portWantScan(t, "empty stack", portScanAt(sc, cFaithfulPayload(sc), "T/>", 1, vueValidMask(vueTokSelfClosingTagDelim)), true, vueSymOf(vueTokStartTagName), 3)
}

// TestVueSerializeLimitIs1024LikeC: scanner.c:58 and :66 end the list at 1024 bytes and the
// reader pads END_ tags (scanner.c:109-113).
func TestVueSerializeLimitIs1024LikeC(t *testing.T) {
	sc := VueExternalScanner{}
	st := sc.Create().(*vueState)
	st.SetCFaithful(true)
	for i := 0; i < 5; i++ {
		st.ctags = append(st.ctags, htmlCTag{typ: htmlCCustom, name: make([]byte, 255)})
	}
	buf := make([]byte, 4096)
	n := sc.Serialize(st, buf)
	if n != 775 || buf[0] != 3 || buf[2] != 5 {
		t.Errorf("state length %d written %d held %d, want 775, 3, 5", n, buf[0], buf[2])
	}
	if !st.CheckpointIncomplete() {
		t.Fatal("a checkpoint that omitted two tags was reported as complete")
	}
	back := sc.Create().(*vueState)
	back.SetCFaithful(true)
	sc.Deserialize(back, buf[:n])
	if len(back.ctags) != 5 || back.ctags[3].typ != htmlCEnd {
		t.Errorf("deserialized %d tags, want 5 with END_ padding", len(back.ctags))
	}
	st.ctags = []htmlCTag{{typ: htmlCCustom, name: make([]byte, 256)}}
	if n := sc.Serialize(st, buf); n != 261 || !st.CheckpointIncomplete() {
		t.Fatalf("oversized custom name: length=%d incomplete=%v, want 261 and true", n, st.CheckpointIncomplete())
	}
	st.ctags[0].name = st.ctags[0].name[:255]
	if n := sc.Serialize(st, buf); n != 261 || st.CheckpointIncomplete() {
		t.Fatalf("representable custom name: length=%d incomplete=%v, want 261 and false", n, st.CheckpointIncomplete())
	}
}

// TestVueEmptyInputAndNoFinalNewlineTerminate runs every valid-symbol subset of the
// tag-level tokens over empty and unterminated inputs.
func TestVueEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := VueExternalScanner{}
	vueWithTimeout(t, func() {
		for _, src := range []string{"", "<", "</", "<!", "<!-", "<!--", "<!-- x", "<div", "{{", "}}"} {
			for mask := 0; mask < 1<<vueTokenCount; mask += 7 {
				valid := make([]bool, vueTokenCount)
				for i := range valid {
					valid[i] = mask&(1<<i) != 0
				}
				portScan(sc, cFaithfulPayload(sc), src, valid)
			}
		}
	})
}
