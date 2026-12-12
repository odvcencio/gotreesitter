package grep

import (
	"testing"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars"
)

// sequenceTargetLang fails, and never skips, when the grammar is missing:
// these tests decide a gate. Do not use testLang here: it skips Go.
func sequenceTargetLang(t *testing.T, name string) *gotreesitter.Language {
	t.Helper()
	entry := grammars.DetectLanguageByName(name)
	if entry == nil {
		t.Fatalf("%s grammar is not registered", name)
	}
	lang := entry.Language()
	if lang == nil {
		t.Fatalf("%s grammar has no language", name)
	}
	return lang
}

type sequenceTargetCase struct {
	name, lang, pattern, replacement, source, want string
	wantEdits                                      int
}

func runSequenceTargetReplace(t *testing.T, c sequenceTargetCase) (string, int) {
	t.Helper()
	rr, err := Replace(sequenceTargetLang(t, c.lang), c.pattern, c.replacement, []byte(c.source))
	if err != nil {
		t.Fatalf("Replace error: %v", err)
	}
	return string(ApplyEdits([]byte(c.source), rr.Edits)), len(rr.Edits)
}

func runSequenceTargetQuery(t *testing.T, c sequenceTargetCase) (string, int) {
	t.Helper()
	sequenceTargetLang(t, c.lang)
	qr, err := RunQuery("find "+c.lang+"::"+c.pattern+" replace { "+c.replacement+" }", []byte(c.source), defaultResolver)
	if err != nil {
		t.Fatalf("RunQuery error: %v", err)
	}
	defer qr.Release()
	var edits []Edit
	if qr.ReplaceResult != nil {
		edits = qr.ReplaceResult.Edits
	}
	return string(ApplyEdits([]byte(c.source), edits)), len(edits)
}

func checkSequenceTargetCases(t *testing.T, cases []sequenceTargetCase, run func(*testing.T, sequenceTargetCase) (string, int)) {
	t.Helper()
	if len(cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, edits := run(t, c)
			if edits != c.wantEdits {
				t.Fatalf("edits = %d, want %d; rewritten = %q", edits, c.wantEdits, got)
			}
			if got != c.want {
				t.Errorf("rewritten source = %q, want %q", got, c.want)
			}
		})
	}
}

var sequenceTargetCompleteCases = []sequenceTargetCase{
	{
		name:        "js leading statement rejects match",
		lang:        "javascript",
		pattern:     `foo(); bar();`,
		replacement: `baz();`,
		source:      "a();\nfoo();\nbar();\n",
		want:        "a();\nfoo();\nbar();\n",
		wantEdits:   0,
	},
	{
		name:        "js intervening statement rejects match",
		lang:        "javascript",
		pattern:     `foo(); bar();`,
		replacement: `baz();`,
		source:      "foo();\nx();\nbar();\n",
		want:        "foo();\nx();\nbar();\n",
		wantEdits:   0,
	},
	{
		name:        "go type parameters reject complete declaration",
		lang:        "go",
		pattern:     `func $NAME() { verifyAddition() }`,
		replacement: `func $NAME() {}`,
		source:      "package p\n\nfunc Map[T any]() { verifyAddition() }\n",
		want:        "package p\n\nfunc Map[T any]() { verifyAddition() }\n",
		wantEdits:   0,
	},
	{
		name:        "json nested leading element rejects match",
		lang:        "json",
		pattern:     `[[1]]`,
		replacement: `[[2]]`,
		source:      `[[true,1]]`,
		want:        `[[true,1]]`,
		wantEdits:   0,
	},
	{
		name:        "js nested leading argument rejects match",
		lang:        "javascript",
		pattern:     `foo(1)`,
		replacement: `bar(1)`,
		source:      `foo(0, 1)`,
		want:        `foo(0, 1)`,
		wantEdits:   0,
	},
	{
		name:        "go nested leading statement rejects complete declaration",
		lang:        "go",
		pattern:     `func $NAME() { verifyAddition() }`,
		replacement: `func $NAME() {}`,
		source:      "package p\n\nfunc TestAdd() { setup(); verifyAddition() }\n",
		want:        "package p\n\nfunc TestAdd() { setup(); verifyAddition() }\n",
		wantEdits:   0,
	},
	{
		name:        "go nested extra argument rejects call",
		lang:        "go",
		pattern:     `add($A, $B)`,
		replacement: `sum($A, $B)`,
		source:      "package p\n\nfunc f() { add(1, 2, 3) }\n",
		want:        "package p\n\nfunc f() { add(1, 2, 3) }\n",
		wantEdits:   0,
	},
	{
		name:        "js exact statement sequence replaced",
		lang:        "javascript",
		pattern:     `foo(); bar();`,
		replacement: `baz();`,
		source:      "foo();\nbar();",
		want:        `baz();`,
		wantEdits:   1,
	},
	{
		name:        "go exact complete declaration replaced",
		lang:        "go",
		pattern:     `func $NAME() { verifyAddition() }`,
		replacement: `func $NAME() {}`,
		source:      "package p\n\nfunc TestAdd() { verifyAddition() }\n",
		want:        "package p\n\nfunc TestAdd() {}\n",
		wantEdits:   1,
	},
	{
		name:        "json nested exact match replaced",
		lang:        "json",
		pattern:     `[[1]]`,
		replacement: `[[2]]`,
		source:      `[[1]]`,
		want:        `[[2]]`,
		wantEdits:   1,
	},
	{
		name:        "js nested exact call replaced",
		lang:        "javascript",
		pattern:     `foo(1)`,
		replacement: `bar(1)`,
		source:      `foo(1)`,
		want:        `bar(1)`,
		wantEdits:   1,
	},
	{
		name:        "go exact call replaced",
		lang:        "go",
		pattern:     `add($A, $B)`,
		replacement: `sum($A, $B)`,
		source:      "package p\n\nfunc f() { add(1, 2) }\n",
		want:        "package p\n\nfunc f() { sum(1, 2) }\n",
		wantEdits:   1,
	},
}

var sequenceTargetPrefixCases = []sequenceTargetCase{
	{
		name:        "go type parameters reject signature prefix",
		lang:        "go",
		pattern:     `func $NAME()`,
		replacement: `func $NAME(t *testing.T)`,
		source:      "package p\n\nfunc Map[T any]() {}\n",
		want:        "package p\n\nfunc Map[T any]() {}\n",
		wantEdits:   0,
	},
	{
		name:        "js leading statement rejects sequence prefix",
		lang:        "javascript",
		pattern:     `foo(); bar();`,
		replacement: `baz();`,
		source:      "a();\nfoo();\nbar();\nqux();\n",
		want:        "a();\nfoo();\nbar();\nqux();\n",
		wantEdits:   0,
	},
	{
		name:        "js second declarator keeps both declarators",
		lang:        "javascript",
		pattern:     `const $X = $Y`,
		replacement: `let $X = $Y`,
		source:      `const a = 1, b = 2;`,
		want:        `let a = 1, b = 2;`,
		wantEdits:   1,
	},
	{
		name:        "go nested extra parameter rejects signature prefix",
		lang:        "go",
		pattern:     `func $NAME(x int)`,
		replacement: `func $NAME(ctx context.Context, x int)`,
		source:      "package p\n\nfunc F(x int, y int) {}\n",
		want:        "package p\n\nfunc F(x int, y int) {}\n",
		wantEdits:   0,
	},
	{
		name:        "go signature prefix replaced",
		lang:        "go",
		pattern:     `func $NAME()`,
		replacement: `func $NAME(t *testing.T)`,
		source:      "package p\n\nfunc TestAdd() { verifyAddition() }\n",
		want:        "package p\n\nfunc TestAdd(t *testing.T) { verifyAddition() }\n",
		wantEdits:   1,
	},
	{
		name:        "js statement sequence prefix replaced",
		lang:        "javascript",
		pattern:     `foo(); bar();`,
		replacement: `baz();`,
		source:      "foo();\nbar();\nqux();\n",
		want:        "baz();\nqux();\n",
		wantEdits:   1,
	},
	{
		name:        "js single declarator replaced",
		lang:        "javascript",
		pattern:     `const $X = $Y`,
		replacement: `let $X = $Y`,
		source:      `const a = 1`,
		want:        `let a = 1`,
		wantEdits:   1,
	},
	{
		name:        "js single declarator keeps semicolon before following statement",
		lang:        "javascript",
		pattern:     `const $X = $Y`,
		replacement: `let $X = $Y`,
		source:      `const a = 1; foo();`,
		want:        `let a = 1; foo();`,
		wantEdits:   1,
	},
	{
		name:        "js single declarator keeps semicolon before parenthesized expression",
		lang:        "javascript",
		pattern:     `const $X = $Y`,
		replacement: `let $X = $Y`,
		source:      "const a = 1;\n(foo)()",
		want:        "let a = 1;\n(foo)()",
		wantEdits:   1,
	},
	{
		name:        "js single declarator without semicolon replaced",
		lang:        "javascript",
		pattern:     `const $X = $Y`,
		replacement: `let $X = $Y`,
		source:      `const a = 1`,
		want:        `let a = 1`,
		wantEdits:   1,
	},
	{
		name:        "go nested exact parameter list replaced",
		lang:        "go",
		pattern:     `func $NAME(x int)`,
		replacement: `func $NAME(ctx context.Context, x int)`,
		source:      "package p\n\nfunc F(x int) {}\n",
		want:        "package p\n\nfunc F(ctx context.Context, x int) {}\n",
		wantEdits:   1,
	},
}

func TestReplace_CompletePatternRejectsUnmatchedChildren(t *testing.T) {
	checkSequenceTargetCases(t, sequenceTargetCompleteCases, runSequenceTargetReplace)
}

func TestRunQueryReplace_CompletePatternRejectsUnmatchedChildren(t *testing.T) {
	checkSequenceTargetCases(t, sequenceTargetCompleteCases, runSequenceTargetQuery)
}

func TestReplace_PrefixPatternRejectsUnmatchedChildren(t *testing.T) {
	checkSequenceTargetCases(t, sequenceTargetPrefixCases, runSequenceTargetReplace)
}

func TestRunQueryReplace_PrefixPatternRejectsUnmatchedChildren(t *testing.T) {
	checkSequenceTargetCases(t, sequenceTargetPrefixCases, runSequenceTargetQuery)
}
