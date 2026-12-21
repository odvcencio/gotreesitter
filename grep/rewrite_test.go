package grep

import (
	"bytes"
	"strings"
	"testing"

	"github.com/odvcencio/gotreesitter/grammars"
)

// --------------------------------------------------------------------------
// ApplyEdits tests
// --------------------------------------------------------------------------

func TestApplyEdits_EmptyEdits(t *testing.T) {
	source := []byte("hello world")
	result := ApplyEdits(source, nil)
	if !bytes.Equal(result, source) {
		t.Errorf("expected %q, got %q", source, result)
	}
	// Ensure result is a copy, not aliased.
	source[0] = 'H'
	if result[0] == 'H' {
		t.Error("ApplyEdits should return a copy, not alias the original")
	}
}

func TestApplyEdits_SingleEdit(t *testing.T) {
	source := []byte("hello world")
	edits := []Edit{
		{StartByte: 0, EndByte: 5, Replacement: []byte("goodbye")},
	}
	result := ApplyEdits(source, edits)
	want := "goodbye world"
	if string(result) != want {
		t.Errorf("expected %q, got %q", want, string(result))
	}
}

func TestApplyEdits_MultipleNonOverlapping(t *testing.T) {
	source := []byte("aaa bbb ccc")
	edits := []Edit{
		{StartByte: 0, EndByte: 3, Replacement: []byte("AAA")},
		{StartByte: 8, EndByte: 11, Replacement: []byte("CCC")},
	}
	result := ApplyEdits(source, edits)
	want := "AAA bbb CCC"
	if string(result) != want {
		t.Errorf("expected %q, got %q", want, string(result))
	}
}

func TestApplyEdits_DifferentSizeReplacements(t *testing.T) {
	source := []byte("ab cd ef")
	edits := []Edit{
		{StartByte: 0, EndByte: 2, Replacement: []byte("ABCDE")}, // grow
		{StartByte: 6, EndByte: 8, Replacement: []byte("F")},     // shrink
	}
	result := ApplyEdits(source, edits)
	want := "ABCDE cd F"
	if string(result) != want {
		t.Errorf("expected %q, got %q", want, string(result))
	}
}

func TestApplyEdits_PreservesUneditedSource(t *testing.T) {
	source := []byte("the quick brown fox jumps over the lazy dog")
	edits := []Edit{
		{StartByte: 10, EndByte: 15, Replacement: []byte("red")},
	}
	result := ApplyEdits(source, edits)
	want := "the quick red fox jumps over the lazy dog"
	if string(result) != want {
		t.Errorf("expected %q, got %q", want, string(result))
	}
}

func TestApplyEdits_InsertionAtSamePoint(t *testing.T) {
	source := []byte("hello")
	edits := []Edit{
		{StartByte: 5, EndByte: 5, Replacement: []byte(" world")},
	}
	result := ApplyEdits(source, edits)
	want := "hello world"
	if string(result) != want {
		t.Errorf("expected %q, got %q", want, string(result))
	}
}

// --------------------------------------------------------------------------
// substituteTemplate tests
// --------------------------------------------------------------------------

func TestSubstituteTemplate_BasicCaptures(t *testing.T) {
	captures := map[string]string{
		"FN":   "console.info",
		"ARGS": `"hello"`,
	}
	result := substituteTemplate("$FN($ARGS)", captures, true)
	want := `console.info("hello")`
	if result != want {
		t.Errorf("expected %q, got %q", want, result)
	}
}

func TestSubstituteTemplate_VariadicCapture(t *testing.T) {
	captures := map[string]string{
		"ITEMS": "a, b, c",
	}
	result := substituteTemplate("[$$$ITEMS]", captures, true)
	want := "[a, b, c]"
	if result != want {
		t.Errorf("expected %q, got %q", want, result)
	}
}

func TestSubstituteTemplate_LongerNameFirst(t *testing.T) {
	// $NAMES should not be partially replaced by $NAME.
	captures := map[string]string{
		"NAME":  "foo",
		"NAMES": "bar",
	}
	result := substituteTemplate("$NAMES and $NAME", captures, true)
	want := "bar and foo"
	if result != want {
		t.Errorf("expected %q, got %q", want, result)
	}
}

func TestSubstituteTemplate_AtNames(t *testing.T) {
	captures := map[string]string{
		"func": "myFunc",
		"args": "x, y",
	}
	result := substituteTemplate("@func(@args)", captures, false)
	want := "myFunc(x, y)"
	if result != want {
		t.Errorf("expected %q, got %q", want, result)
	}
}

func TestSubstituteTemplate_NoCaptures(t *testing.T) {
	result := substituteTemplate("literal text", nil, true)
	if result != "literal text" {
		t.Errorf("expected literal text unchanged, got %q", result)
	}
}

// --------------------------------------------------------------------------
// Replace integration tests (JavaScript)
// --------------------------------------------------------------------------

func TestReplace_ConsoleLogToInfo(t *testing.T) {
	lang := testLang(t, "javascript")

	source := []byte(`console.log("hello")
console.log("world")
console.error("oops")
`)

	// The $X capture matches the entire arguments node (including parens),
	// so the replacement template uses $X without adding its own parens.
	rr, err := Replace(lang, `console.log($X)`, `console.info$X`, source)
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}

	t.Logf("edits: %d, diagnostics: %d", len(rr.Edits), len(rr.Diagnostics))
	for _, e := range rr.Edits {
		t.Logf("  edit [%d:%d] -> %q", e.StartByte, e.EndByte, e.Replacement)
	}
	for _, d := range rr.Diagnostics {
		t.Logf("  diag: %s [%d:%d]", d.Message, d.StartByte, d.EndByte)
	}

	if len(rr.Edits) < 2 {
		t.Fatalf("expected at least 2 edits, got %d", len(rr.Edits))
	}

	result := ApplyEdits(source, rr.Edits)
	t.Logf("result:\n%s", result)

	resultStr := string(result)
	if !strings.Contains(resultStr, `console.info("hello")`) {
		t.Error("expected console.info(\"hello\") in result")
	}
	if !strings.Contains(resultStr, `console.info("world")`) {
		t.Error("expected console.info(\"world\") in result")
	}
	// console.error should be unchanged.
	if !strings.Contains(resultStr, `console.error("oops")`) {
		t.Error("console.error should be unchanged")
	}
}

func TestReplace_NoMatches(t *testing.T) {
	lang := testLang(t, "javascript")

	source := []byte(`let x = 42;`)
	rr, err := Replace(lang, `console.log($X)`, `console.info($X)`, source)
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}

	if len(rr.Edits) != 0 {
		t.Errorf("expected 0 edits, got %d", len(rr.Edits))
	}
}

func TestReplace_EmptySource(t *testing.T) {
	lang := testLang(t, "javascript")

	rr, err := Replace(lang, `console.log($X)`, `console.info($X)`, []byte{})
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}

	if len(rr.Edits) != 0 {
		t.Errorf("expected 0 edits for empty source, got %d", len(rr.Edits))
	}
}

func TestReplace_InvalidPattern(t *testing.T) {
	lang := testLang(t, "javascript")

	_, err := Replace(lang, ``, `replacement`, []byte(`source`))
	if err == nil {
		t.Error("expected error for empty pattern")
	}
}

// --------------------------------------------------------------------------
// Replace with Go patterns
// --------------------------------------------------------------------------

func TestReplace_GoFunctionPattern(t *testing.T) {
	lang := testLang(t, "go")

	source := []byte(`package main

func foo() {}
func bar() {}
`)

	rr, err := Replace(lang, `func $NAME()`, `func $NAME(ctx context.Context)`, source)
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}

	t.Logf("edits: %d", len(rr.Edits))
	for _, e := range rr.Edits {
		t.Logf("  edit [%d:%d] -> %q", e.StartByte, e.EndByte, e.Replacement)
	}

	if len(rr.Edits) < 2 {
		t.Fatalf("expected at least 2 edits, got %d", len(rr.Edits))
	}

	result := ApplyEdits(source, rr.Edits)
	t.Logf("result:\n%s", result)

	resultStr := string(result)
	if !strings.Contains(resultStr, "func foo(ctx context.Context)") {
		t.Error("expected func foo(ctx context.Context) in result")
	}
	if !strings.Contains(resultStr, "func bar(ctx context.Context)") {
		t.Error("expected func bar(ctx context.Context) in result")
	}
}

// TestReplace_ExactTargetPreservesFunctionBody is a regression test for
// RF-2024-1: replacing a signature pattern must use the validated exact
// target span, not the whole matched declaration, so the body survives.
func TestReplace_ExactTargetPreservesFunctionBody(t *testing.T) {
	entry := grammars.DetectLanguageByName("go")
	if entry == nil {
		t.Skip("go grammar not available")
	}
	lang := entry.Language()

	source := []byte("package p\n\nfunc TestAdd() { verifyAddition() }\n")
	want := "package p\n\nfunc TestAdd(t *testing.T) { verifyAddition() }\n"

	rr, err := Replace(lang, `func $NAME()`, `func $NAME(t *testing.T)`, source)
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}
	if len(rr.Edits) != 1 {
		t.Fatalf("expected 1 edit, got %d", len(rr.Edits))
	}

	if got := string(ApplyEdits(source, rr.Edits)); got != want {
		t.Errorf("rewritten source = %q, want %q", got, want)
	}
}

// TestReplace_CompleteDelimitedPatternRejectsExtraElements is a regression
// test for RF-2024b-1: the JSON pattern `[1]` is complete (its closing `]`
// follows the last named component), so matching `[1,true]` must not
// shorten the target to `[1` and produce a malformed replacement. The
// exact match `[1]` is still replaced.
func TestReplace_CompleteDelimitedPatternRejectsExtraElements(t *testing.T) {
	lang := testLang(t, "json")

	t.Run("extra element rejects match", func(t *testing.T) {
		source := []byte(`[1,true]`)
		rr, err := Replace(lang, `[1]`, `[2]`, source)
		if err != nil {
			t.Fatalf("Replace error: %v", err)
		}
		if len(rr.Edits) != 0 {
			t.Fatalf("expected no edits, got %v", rr.Edits)
		}
		if got := string(ApplyEdits(source, rr.Edits)); got != string(source) {
			t.Errorf("rewritten source = %q, want unchanged %q", got, source)
		}
	})

	t.Run("exact match replaced", func(t *testing.T) {
		source := []byte(`[1]`)
		rr, err := Replace(lang, `[1]`, `[2]`, source)
		if err != nil {
			t.Fatalf("Replace error: %v", err)
		}
		if len(rr.Edits) != 1 {
			t.Fatalf("expected 1 edit, got %d", len(rr.Edits))
		}
		if got := string(ApplyEdits(source, rr.Edits)); got != "[2]" {
			t.Errorf("rewritten source = %q, want %q", got, "[2]")
		}
	})
}

// --------------------------------------------------------------------------
// Overlap detection tests
// --------------------------------------------------------------------------

func TestReplace_OverlapDetection(t *testing.T) {
	lang := testLang(t, "javascript")

	// Nested call expressions: f(g(x)) contains both f(...) and g(x) as
	// potential matches. The outer match should win, inner should be
	// discarded with a diagnostic.
	source := []byte(`f(g(x))
`)

	rr, err := Replace(lang, `$FN($$$ARGS)`, `wrapped($FN, $$$ARGS)`, source)
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}

	if len(rr.Edits) != 1 {
		t.Fatalf("expected 1 edit, got %d: %+v", len(rr.Edits), rr.Edits)
	}
	edit := rr.Edits[0]
	if edit.StartByte != 0 || edit.EndByte != 7 {
		t.Errorf("edit span = [%d,%d), want [0,7)", edit.StartByte, edit.EndByte)
	}
	if got, want := string(edit.Replacement), "wrapped(f, (g(x)))"; got != want {
		t.Errorf("edit replacement = %q, want %q", got, want)
	}

	if len(rr.Diagnostics) != 1 {
		t.Fatalf("expected 1 diagnostic, got %d: %+v", len(rr.Diagnostics), rr.Diagnostics)
	}
	diag := rr.Diagnostics[0]
	if !strings.Contains(diag.Message, "overlapping") {
		t.Errorf("diagnostic message %q does not contain %q", diag.Message, "overlapping")
	}
	if diag.StartByte != 2 || diag.EndByte != 6 {
		t.Errorf("diagnostic span = [%d,%d), want [2,6)", diag.StartByte, diag.EndByte)
	}

	if got, want := string(ApplyEdits(source, rr.Edits)), "wrapped(f, (g(x)))\n"; got != want {
		t.Errorf("rewritten source = %q, want %q", got, want)
	}
}

// --------------------------------------------------------------------------
// countSourceErrors tests
// --------------------------------------------------------------------------

func TestCountSourceErrors_ValidSource(t *testing.T) {
	lang := testLang(t, "javascript")

	count, err := countSourceErrors(lang, []byte(`let x = 42;`))
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("expected 0 error nodes in valid source, got %d", count)
	}
}

func TestCountSourceErrors_InvalidSource(t *testing.T) {
	lang := testLang(t, "javascript")

	count, err := countSourceErrors(lang, []byte(`let = = = ;`))
	if err != nil {
		t.Fatal(err)
	}
	if count == 0 {
		t.Error("expected error nodes in invalid source, got 0")
	}
	t.Logf("error nodes in bad source: %d", count)
}

// --------------------------------------------------------------------------
// Output validation test (error detection in rewritten output)
// --------------------------------------------------------------------------

func TestReplace_DetectsNewParseErrors(t *testing.T) {
	lang := testLang(t, "javascript")

	// Create a replacement that will introduce a parse error.
	source := []byte(`let x = 42;`)
	rr, err := Replace(lang, `let $NAME = $VAL`, `let $NAME = = =`, source)
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}

	t.Logf("edits: %d, diagnostics: %d", len(rr.Edits), len(rr.Diagnostics))
	for _, d := range rr.Diagnostics {
		t.Logf("  diag: %s", d.Message)
	}

	// Should have a diagnostic about new parse errors.
	hasErrorDiag := false
	for _, d := range rr.Diagnostics {
		if strings.Contains(d.Message, "parse error") {
			hasErrorDiag = true
		}
	}
	if !hasErrorDiag {
		t.Error("expected diagnostic about new parse errors in rewritten output")
	}
}

func TestSubstituteTemplate_SingleScan(t *testing.T) {
	cases := []struct {
		name     string
		template string
		caps     map[string]string
		want     string
	}{
		{"capture text with dollar name", "f($A, $B)", map[string]string{"A": "$B", "B": "x"}, "f($B, x)"},
		{"prefix names", "$NAME $NAMES", map[string]string{"NAME": "n", "NAMES": "ns"}, "n ns"},
		{"missing name", "$A $Z", map[string]string{"A": "a"}, "a $Z"},
		{"variadic", "g($$$ARGS)", map[string]string{"ARGS": "1, 2"}, "g(1, 2)"},
		{"variadic capture holds dollar", "g($$$A) $B", map[string]string{"A": "$B", "B": "b"}, "g($B) b"},
		{"trailing dollar", "x$", map[string]string{"A": "a"}, "x$"},
		{"empty template", "", map[string]string{"A": "a"}, ""},
	}
	for _, tc := range cases {
		if got := substituteTemplate(tc.template, tc.caps, true); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSubstituteTemplate_AtNamesSingleScan(t *testing.T) {
	captures := map[string]string{
		"long": "u@x.c",
		"x":    "B",
	}
	if got, want := substituteTemplate("f(@long, @x)", captures, false), "f(u@x.c, B)"; got != want {
		t.Errorf("substituteTemplate = %q, want %q", got, want)
	}
}

func TestSubstituteTemplate_AtNamesEqualLengthDeterministic(t *testing.T) {
	captures := map[string]string{
		"aa": "@ab",
		"ab": "Z",
	}
	want := "@ab Z"
	for i := 0; i < 50; i++ {
		if got := substituteTemplate("@aa @ab", captures, false); got != want {
			t.Fatalf("run %d: substituteTemplate = %q, want %q", i, got, want)
		}
	}
}

func TestSubstituteTemplate_AtNameNeedsBoundary(t *testing.T) {
	cases := []struct {
		name     string
		template string
		caps     map[string]string
		want     string
	}{
		{"prefix capture does not rewrite literal word", "@if_@i", map[string]string{"i": "x"}, "@if_x"},
		{"absent capture leaves at-word unchanged", "@media", map[string]string{"m": "M"}, "@media"},
		{"trailing dot kept after substitution", "@id.", map[string]string{"id": "X"}, "X."},
		{"trailing hyphen kept after substitution", "@id-", map[string]string{"id": "X"}, "X-"},
		{"repeated trailing dots stripped one at a time", "@id..", map[string]string{"id": "X"}, "X.."},
		{"longest whole name wins", "@ab", map[string]string{"a": "A", "ab": "AB"}, "AB"},
		{"run longer than any capture unchanged", "@abc", map[string]string{"a": "A", "ab": "AB"}, "@abc"},
		{"double at substitutes second", "@@id", map[string]string{"id": "X"}, "@X"},
		{"trailing at unchanged", "x@", map[string]string{"id": "X"}, "x@"},
		{"lone at unchanged", "@", map[string]string{"id": "X"}, "@"},
		{"dotted capture is whole run", "@a.b", map[string]string{"a": "A", "a.b": "AB"}, "AB"},
		{"strip to dotted capture", "@a.b.", map[string]string{"a": "A", "a.b": "AB"}, "AB."},
		// Prefix before a '.' or '-' boundary (new rule):
		{"capture before member access substitutes", "@recv.close()", map[string]string{"recv": "f"}, "f.close()"},
		{"prefix before dot substitutes when dotted capture absent", "@a.b", map[string]string{"a": "A"}, "A.b"},
		{"prefix before hyphen substitutes", "@a-b", map[string]string{"a": "A"}, "A-b"},
		{"underscore is not a boundary", "@id_suffix", map[string]string{"id": "X"}, "@id_suffix"},
		{"longest prefix before dot or hyphen wins", "@a.b-c", map[string]string{"a": "A", "a.b": "AB"}, "AB-c"},
		{"prefix before first of repeated dots substitutes", "@id..x", map[string]string{"id": "X"}, "X..x"},
	}
	for _, tc := range cases {
		if got := substituteTemplate(tc.template, tc.caps, false); got != tc.want {
			t.Errorf("%s: substituteTemplate(%q) = %q, want %q", tc.name, tc.template, got, tc.want)
		}
	}
}

// TestReplace_SexpAtCaptureBeforeMemberAccess is the reviewer's
// JavaScript case: "@recv.close()" must substitute the "recv" capture
// (the longest prefix ending just before '.') and keep ".close()" as
// literal text, instead of leaving the whole "@recv.close()" unchanged.
func TestReplace_SexpAtCaptureBeforeMemberAccess(t *testing.T) {
	lang := testLang(t, "javascript")
	source := []byte("f.open();")
	qr, err := RunQueryWithLang(`find sexp::(call_expression function: (member_expression object: (identifier) @recv)) replace { @recv.close() }`, source, lang)
	if err != nil {
		t.Fatalf("RunQueryWithLang error: %v", err)
	}
	defer qr.Release()
	if qr.ReplaceResult == nil {
		t.Fatal("expected non-nil ReplaceResult")
	}
	if len(qr.ReplaceResult.Diagnostics) != 0 {
		t.Errorf("expected no diagnostics, got %v", qr.ReplaceResult.Diagnostics)
	}
	if got, want := string(ApplyEdits(source, qr.ReplaceResult.Edits)), "f.close().open();"; got != want {
		t.Errorf("rewritten source = %q, want %q", got, want)
	}
}
