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
	checkRegisteredScanner(t, "astro", astroExternalScanner{})
}

// TestAstroTagNumbersAndStateFollowC verifies astro's lowercase tag table (C/src/tag.h:6-284)
// and C wire layout (C/src/scanner.c:37-110), including FRAGMENT and INTERPOLATION.
func TestAstroTagNumbersAndStateFollowC(t *testing.T) {
	sc := astroExternalScanner{}
	st := sc.Create()

	portWantScan(t, "lowercase script", portScan(sc, st, "script>", astroValidMask(astroTokStartTagName)), true, astroSymOf(astroTokScriptStartTagName), 6)
	portWantScan(t, "fragment open", portScan(sc, st, ">", astroValidMask(astroTokStartTagName)), true, astroSymOf(astroTokFragmentTagDelim), 1)
	portWantScan(t, "interpolation open", portScan(sc, st, "{", astroValidMask(astroTokInterpolationStart)), true, astroSymOf(astroTokInterpolationStart), 1)

	buf := make([]byte, 64)
	n := sc.Serialize(st, buf)
	want := []byte{3, 0, 3, 0, byte(astroExactScript), byte(astroExactFragment), byte(astroExactInterpolation)}
	if string(buf[:n]) != string(want) {
		t.Fatalf("state %v, want %v", buf[:n], want)
	}

	back := sc.Create()
	sc.Deserialize(back, buf[:n])
	portWantScan(t, "interpolation close", portScan(sc, back, "}", astroValidMask(astroTokInterpolationEnd)), true, astroSymOf(astroTokInterpolationEnd), 1)
	portWantScan(t, "fragment close", portScan(sc, back, ">", astroValidMask(astroTokEndTagName)), true, astroSymOf(astroTokFragmentTagDelim), 1)
	portWantScan(t, "script close", portScan(sc, back, "script>", astroValidMask(astroTokEndTagName)), true, astroSymOf(astroTokEndTagName), 6)
}

// TestAstroSelfClosingWithNoOpenTagReturnsStartTagNameLikeC verifies C/src/scanner.c:463-474:
// with an empty stack C returns true leaving result_symbol at 0 (START_TAG_NAME).
func TestAstroSelfClosingWithNoOpenTagReturnsStartTagNameLikeC(t *testing.T) {
	sc := astroExternalScanner{}
	portWantScan(t, "empty stack", portScanAt(sc, sc.Create(), "T/>", 1, astroValidMask(astroTokSelfClosingTagDelim)), true, astroSymOf(astroTokStartTagName), 3)
}

// TestAstroSerializeLimitAndStrncpyFollowC verifies C/src/scanner.c:37-110 truncation at 1024 bytes
// and CheckpointIncomplete reporting.
func TestAstroSerializeLimitAndStrncpyFollowC(t *testing.T) {
	sc := astroExternalScanner{}
	st := sc.Create().(*astroState)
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
	sc := astroExternalScanner{}
	got := portScan(sc, sc.Create(), "hello</script>", astroValidMask(astroTokRawText))
	if got.ok {
		t.Fatalf("empty-stack RAW_TEXT succeeded, want false: %+v", got)
	}
}

// TestAstroEmptyInputAndNoFinalNewlineTerminate exercises every token path on empty
// and unterminated inputs under a timeout.
func TestAstroEmptyInputAndNoFinalNewlineTerminate(t *testing.T) {
	sc := astroExternalScanner{}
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
				portScan(sc, sc.Create(), src, valid)
			}
		}
	})
}

// TestAstroNestedTemplateBoundedStack pins C/src/scanner.c:165-310: nested
// template literals inside JS expressions must not grow the Go stack with
// the nesting depth. The deep case runs in a child process capped at a
// 256 KiB stack so a fatal stack overflow cannot take down this process.
// Shallow cases (closed, unclosed and malformed templates, quoted escapes,
// comments, curly counting, and nested interpolation inside frontmatter and
// permissible text) run in the child first under the same stack cap.
func TestAstroNestedTemplateBoundedStack(t *testing.T) {
	if os.Getenv("GOTREESITTER_ASTRO_BOUNDED_STACK_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAstroNestedTemplateBoundedStack$", "-test.count=1", "-test.timeout=60s", "-test.v")
		cmd.Env = append(os.Environ(), "GOTREESITTER_ASTRO_BOUNDED_STACK_CHILD=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("bounded-stack child: %v\n%s", err, out)
		}
		if !strings.Contains(string(out), "--- PASS: TestAstroNestedTemplateBoundedStack") {
			t.Fatalf("bounded-stack child did not pass:\n%s", out)
		}
		return
	}
	debug.SetMaxStack(256 << 10)

	sc := astroExternalScanner{}
	type astroBoundedCase struct {
		name    string
		input   string
		wantOK  bool
		wantSym gotreesitter.Symbol
		wantEnd uint32
		wantPos int
	}
	runCases := func(group string, valid []bool, cases []astroBoundedCase) {
		t.Helper()
		for _, tc := range cases {
			got := portScan(sc, sc.Create(), tc.input, valid)
			if got.ok != tc.wantOK || got.pos != tc.wantPos {
				t.Fatalf("%s/%s: got ok=%v pos=%d, want ok=%v pos=%d", group, tc.name, got.ok, got.pos, tc.wantOK, tc.wantPos)
			}
			if tc.wantOK && (!got.hasTok || got.sym != tc.wantSym || got.start != 0 || got.end != tc.wantEnd) {
				t.Fatalf("%s/%s: got hasTok=%v sym=%d [%d,%d), want sym=%d [0,%d)", group, tc.name, got.hasTok, got.sym, got.start, got.end, tc.wantSym, tc.wantEnd)
			}
		}
	}

	attrSym := astroSymOf(astroTokAttributeJSExpr)
	runCases("attribute_js_expr", astroValidMask(astroTokAttributeJSExpr), []astroBoundedCase{
		{"empty_input", "", true, attrSym, 0, 0},
		{"plain_no_final_newline", "a+b", true, attrSym, 2, 3},
		{"closes_at_curly", "x}", true, attrSym, 1, 1},
		{"closed_template", "`${a}`", true, attrSym, 4, 6},
		{"closed_template_then_expr_end", "`${a}`b}", true, attrSym, 7, 7},
		{"nested_closed_template", "`${`x`}`", true, attrSym, 6, 8},
		{"unclosed_template", "`${a", true, attrSym, 3, 4},
		{"dollar_not_brace", "`$x`}", true, attrSym, 4, 4},
		{"quoted_escape", "\"x\\\"y\"}", true, attrSym, 6, 6},
		{"multiline_comment_hides_backtick", "/*`*/a}", true, attrSym, 6, 6},
		{"singleline_comment_hides_backtick", "//`\na}", true, attrSym, 5, 5},
		{"curly_count_around_template", "{`${a}`}", true, attrSym, 7, 8},
		{"braces_only", "{a}}", true, attrSym, 3, 3},
		{"backslash_in_template_is_no_escape", "`\\`x}", true, attrSym, 4, 4},
	})

	frontSym := astroSymOf(astroTokFrontmatterJSBlock)
	runCases("frontmatter", astroValidMask(astroTokFrontmatterJSBlock), []astroBoundedCase{
		{"empty_input", "", true, frontSym, 0, 0},
		{"plain_no_final_newline", "const x = 1", true, frontSym, 10, 11},
		{"nested_template_then_delimiter", "`${x}`\n---rest", true, frontSym, 6, 9},
		{"delimiter_inside_template_ignored", "`\n---${x}`\n---y", true, frontSym, 10, 13},
		{"unclosed_template_no_newline", "x=`${y}`", true, frontSym, 6, 8},
		{"delimiter_after_newline", "a\n---", true, frontSym, 1, 4},
	})

	permSym := astroSymOf(astroTokPermissibleText)
	runCases("permissible_text", astroValidMask(astroTokPermissibleText), []astroBoundedCase{
		{"empty_input", "", false, 0, 0, 0},
		{"plain_no_final_newline", "abc", true, permSym, 3, 3},
		{"nested_closed_template", "x`${y}z`w<", true, permSym, 10, 10},
		{"nested_unclosed_template", "x`${y", true, permSym, 5, 5},
		{"stops_at_brace", "a{b", true, permSym, 1, 1},
	})

	tickSym := astroSymOf(astroTokAttributeBacktickStr)
	runCases("attribute_backtick_string", astroValidMask(astroTokAttributeBacktickStr), []astroBoundedCase{
		{"empty_input", "", false, 0, 0, 0},
		{"closed_template", "`${x}`tail", true, tickSym, 6, 6},
		{"unclosed_template", "`${x", true, tickSym, 4, 4},
		{"dollar_not_brace", "`$x`y", true, tickSym, 4, 4},
	})

	deep := strings.Repeat("\x60${", 32768)
	got := portScan(sc, sc.Create(), deep, astroValidMask(astroTokAttributeJSExpr))
	if !got.ok || !got.hasTok || got.sym != attrSym || got.start != 0 || got.end != uint32(len(deep)) || got.pos != len(deep) {
		t.Fatalf("deep nested template: got ok=%v hasTok=%v sym=%d [%d,%d) pos=%d, want ok=true sym=%d [0,%d) pos=%d", got.ok, got.hasTok, got.sym, got.start, got.end, got.pos, attrSym, len(deep), len(deep))
	}
}

// TestAstroTemplateLiteralScanDoesNotAllocatePerLevel pins the fixed inline
// frame buffer in runJSFrames: template scans must not allocate more per
// level, nor more than a scan that never enters the template code. It
// compares relative allocations only, because portScan (and the lexer it
// builds) allocates per call regardless of nesting depth.
func TestAstroTemplateLiteralScanDoesNotAllocatePerLevel(t *testing.T) {
	sc := astroExternalScanner{}
	valid := astroValidMask(astroTokAttributeJSExpr)
	attrSym := astroSymOf(astroTokAttributeJSExpr)

	// One template literal, followed by the "}" that ends the attribute
	// expression.
	shallow := "`${a}`}"
	// Four nested levels of interpolation, built by wrapping "`${a}`"
	// in "`${...}`" three more times, likewise followed by "}".
	deep := "`${a}`"
	for i := 0; i < 3; i++ {
		deep = "`${" + deep + "}`"
	}
	deep += "}"

	// scanJSExprWithDelimiter (runJSFrames) marks the token end at the
	// current byte before examining it. At the final "}", with
	// curlyCount == 0, it marks and pops without advancing, so for both
	// sources end == pos == index of that final "}": the token ends
	// before the closing brace, and the cursor reaches it only after
	// the outermost closing backtick (at len(src)-2) has been consumed.
	// The expected offsets are therefore len(src)-1: 6 for the
	// one-level source (len 7) and 21 for the four-level source (len 22).
	for _, tc := range []struct {
		name    string
		src     string
		wantEnd uint32
		wantPos int
	}{
		{"one-level", shallow, 6, 6},
		{"four-level", deep, 21, 21},
	} {
		got := portScan(sc, sc.Create(), tc.src, valid)
		if !got.ok || !got.hasTok || got.sym != attrSym || got.start != 0 || got.end != tc.wantEnd || got.pos != tc.wantPos {
			t.Fatalf("%s: scan(%q) = ok=%v hasTok=%v sym=%d [%d,%d) pos=%d, want ok=true sym=%d [0,%d) pos=%d", tc.name, tc.src, got.ok, got.hasTok, got.sym, got.start, got.end, got.pos, attrSym, tc.wantEnd, tc.wantPos)
		}
	}

	payload := sc.Create()
	allocs := func(src string, valid []bool) float64 {
		return testing.AllocsPerRun(100, func() {
			_ = portScan(sc, payload, src, valid)
		})
	}
	// Baseline: "x" with no valid symbol never enters the template
	// code, so a heap frame buffer would show up here as one extra
	// allocation per template scan even at the shallow depth.
	baselineAllocs := allocs("x", astroValidMask())
	shallowAllocs := allocs(shallow, valid)
	deepAllocs := allocs(deep, valid)
	if shallowAllocs > baselineAllocs {
		t.Fatalf("one-level template allocated %g per run, baseline scan allocated %g per run; want shallow <= baseline", shallowAllocs, baselineAllocs)
	}
	if deepAllocs > baselineAllocs {
		t.Fatalf("four-level template allocated %g per run, baseline scan allocated %g per run; want deep <= baseline", deepAllocs, baselineAllocs)
	}
	if deepAllocs > shallowAllocs {
		t.Fatalf("four-level template allocated %g per run, shallow template allocated %g per run; want deep <= shallow", deepAllocs, shallowAllocs)
	}
}
