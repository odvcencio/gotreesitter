package grammargen

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/odvcencio/gotreesitter"
)

func TestImportGrammarJSON_CaseInsensitiveMixedRangeBeforeHyphen(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		match   []rune
	}{
		{`[Z-a-0]`, []rune{'-', '0', 'z', 'Z', 'a', 'A', '_'}},
		{`[-Z-a]`, []rune{'-', 'z', 'Z', 'a', 'A', '_'}},
		{`[Z-a-]`, []rune{'-', 'z', 'Z', 'a', 'A', '_'}},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			src := fmt.Sprintf(`{"name":"ci_hyphen_test","rules":{"source_file":{"type":"PATTERN","value":%q,"flags":"i"}}}`, tc.pattern)
			g, err := ImportGrammarJSON([]byte(src))
			if err != nil {
				t.Fatalf("ImportGrammarJSON: %v", err)
			}
			rule := g.Rules["source_file"]
			if rule == nil || rule.Kind != RulePattern {
				t.Fatalf("source_file = %#v, want a pattern", rule)
			}
			// Import keeps the pattern and its flags; the legacy fold is
			// applied explicitly here (the legacy builder does it on a copy).
			if rule.Value != tc.pattern || rule.Flags != "i" {
				t.Fatalf("source_file = %#v, want PatFlags(%q, \"i\")", rule, tc.pattern)
			}
			folded := makeCaseInsensitivePattern(rule.Value)
			node, err := parseRegex(folded)
			if err != nil {
				t.Fatalf("parseRegex(%q): %v", folded, err)
			}
			for _, r := range tc.match {
				if !classContainsRune(t, node, r) {
					t.Errorf("pattern %q must match %q, but it did not", folded, string(r))
				}
			}
			for _, r := range []rune{'B', 'b', '1'} {
				if classContainsRune(t, node, r) {
					t.Errorf("pattern %q must not match %q, but it did", folded, string(r))
				}
			}
			if _, err := GenerateLanguage(g); err != nil {
				t.Fatalf("GenerateLanguage with pattern %q: %v", rule.Value, err)
			}
		})
	}
}

func TestImportGrammarJS_TemplateStringEscapes(t *testing.T) {
	for _, tc := range []struct {
		template string
		want     string
	}{
		{"`a\\nb`", "a\nb"},
		{"`a\\${x}`", "a${x}"},
		{"`\\t\\\\\\`\\'\\\"\\0`", "\t\\`'\"\x00"},
		{"`\\x41\\u0042\\u{43}\\q`", "ABCq"},
	} {
		t.Run(tc.template, func(t *testing.T) {
			source := []byte("module.exports = grammar({\n  name: 'template_escape_test',\n  rules: {\n    source_file: $ => " + tc.template + ",\n  },\n});\n")
			g, err := ImportGrammarJS(source)
			if err != nil {
				t.Fatalf("ImportGrammarJS: %v", err)
			}
			rule := g.Rules["source_file"]
			if rule == nil || rule.Kind != RuleString || rule.Value != tc.want {
				t.Fatalf("source_file = %#v, want Str(%q)", rule, tc.want)
			}
		})
	}

	source := []byte("module.exports = grammar({\n  name: 'template_subst_test',\n  rules: {\n    source_file: $ => `a${x}`,\n  },\n});\n")
	if _, err := ImportGrammarJS(source); err == nil {
		t.Fatal("ImportGrammarJS with a real template substitution = nil error, want an error")
	}
}

func TestImportGrammarJS_SkippedMethodDoesNotLeakLocalConsts(t *testing.T) {
	source := []byte(`module.exports = grammar({
  name: 'skipped_method_test',
  rules: {
    source_file: $ => $.item,
    ignored($) { const op = '-'; return; },
    item: $ => seq('x', op),
  },
});
`)
	g, err := ImportGrammarJS(source)
	if err != nil {
		t.Fatalf("ImportGrammarJS: %v", err)
	}
	if _, ok := g.Rules["ignored"]; ok {
		t.Fatalf("rule %q was defined, want it skipped", "ignored")
	}
	item := g.Rules["item"]
	if item == nil || item.Kind != RuleSeq || len(item.Children) != 2 {
		t.Fatalf("item = %#v, want seq of 2 children", item)
	}
	if op := item.Children[1]; op.Kind != RuleSymbol || op.Value != "op" {
		t.Fatalf("item op = %#v, want Sym(%q), not the skipped method's local const", op, "op")
	}
}

func TestParseGrammarFile_UnmatchedInnerBracketInList(t *testing.T) {
	for _, src := range []string{
		"grammar supertypes_test\nsupertypes = [[node]\nrule source_file = \"x\"\n",
		"grammar extras_test\nextras = [[node]\nrule source_file = \"x\"\n",
	} {
		if _, err := ParseGrammarFile(src); err == nil {
			t.Fatalf("ParseGrammarFile(%q) = nil error, want an error for an unmatched inner bracket", src)
		}
	}

	g, err := ParseGrammarFile("grammar supertypes_ok_test\nsupertypes = [node]\nrule source_file = \"x\"\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(supertypes = [node]): %v", err)
	}
	if len(g.Supertypes) != 1 || g.Supertypes[0] != "node" {
		t.Fatalf("Supertypes = %q, want [node]", g.Supertypes)
	}

	// A bracket inside a regex literal is not a list bracket.
	g, err = ParseGrammarFile("grammar extras_ok_test\nextras = [/[ \\t]/]\nrule source_file = \"x\"\n")
	if err != nil {
		t.Fatalf("ParseGrammarFile(extras with a bracketed regex): %v", err)
	}
	if len(g.Extras) != 1 || g.Extras[0].Kind != RulePattern {
		t.Fatalf("Extras = %#v, want one pattern", g.Extras)
	}
}

// --- A7-26: mixed character ranges keep their original endpoints ---

func TestCaseInsensitiveRangeWithNonLetterEndpoint(t *testing.T) {
	cases := []struct {
		pattern string
		ranges  [][2]rune
		singles []rune
		negate  bool
	}{
		{pattern: `[a-~]`, ranges: [][2]rune{{'a', '~'}}},
		{pattern: `[^a-~]`, ranges: [][2]rune{{'a', '~'}}, negate: true},
		{pattern: `[0-Z]`, ranges: [][2]rune{{'0', 'Z'}}},
		{pattern: `[^0-Z]`, ranges: [][2]rune{{'0', 'Z'}}, negate: true},
		{pattern: `[A-z]`, ranges: [][2]rune{{'A', 'z'}}},
		{pattern: `[^A-z]`, ranges: [][2]rune{{'A', 'z'}}, negate: true},
		{pattern: `[Z-a-0]`, ranges: [][2]rune{{'Z', 'a'}}, singles: []rune{'-', '0'}},
		{pattern: `[^Z-a-0]`, ranges: [][2]rune{{'Z', 'a'}}, singles: []rune{'-', '0'}, negate: true},
		{pattern: `[\x61-\x7e]`, ranges: [][2]rune{{'a', '~'}}},
		{pattern: `[\--Z]`, ranges: [][2]rune{{'-', 'Z'}}},
		{pattern: `[^\--Z]`, ranges: [][2]rune{{'-', 'Z'}}, negate: true},
		{pattern: `[\]-\x7e]`, ranges: [][2]rune{{']', '~'}}},
		{pattern: `[a\-z]`, singles: []rune{'a', '-', 'z'}},
	}
	for _, tc := range cases {
		t.Run(tc.pattern, func(t *testing.T) {
			inOriginal := func(r rune) bool {
				for _, rg := range tc.ranges {
					if r >= rg[0] && r <= rg[1] {
						return true
					}
				}
				for _, s := range tc.singles {
					if r == s {
						return true
					}
				}
				return false
			}
			// Import keeps the original pattern and its i flag untouched.
			src := fmt.Sprintf(`{"name":"ci_range_test","rules":{"source_file":{"type":"PATTERN","value":%q,"flags":"i"}}}`, tc.pattern)
			g, err := ImportGrammarJSON([]byte(src))
			if err != nil {
				t.Fatalf("ImportGrammarJSON: %v", err)
			}
			rule := g.Rules["source_file"]
			if rule == nil || rule.Value != tc.pattern || rule.Flags != "i" {
				t.Fatalf("source_file = %#v, want PatFlags(%q, \"i\")", rule, tc.pattern)
			}
			if _, err := GenerateLanguage(g); err != nil {
				t.Fatalf("GenerateLanguage with pattern %q: %v", tc.pattern, err)
			}

			folded := makeCaseInsensitivePattern(tc.pattern)
			node, err := parseRegex(folded)
			if err != nil {
				t.Fatalf("parseRegex(folded %q from %q): %v", folded, tc.pattern, err)
			}
			for r := rune(0); r < 128; r++ {
				want := inOriginal(r)
				if r >= 'A' && r <= 'Z' {
					want = want || inOriginal(r+32)
				} else if r >= 'a' && r <= 'z' {
					want = want || inOriginal(r-32)
				}
				if tc.negate {
					want = !want
				}
				if got := classContainsRune(t, node, r); got != want {
					t.Errorf("pattern %q folded to %q: membership of %q (%U) = %v, want %v", tc.pattern, folded, string(r), r, got, want)
				}
			}
		})
	}
}

// --- A7-27: JavaScript string decoding and regex flags ---

func importJSSingleRule(t *testing.T, expr string) (*Grammar, error) {
	t.Helper()
	source := "module.exports = grammar({\n  name: 'literal_semantics_test',\n  rules: {\n    source_file: $ => " + expr + ",\n  },\n});\n"
	return ImportGrammarJS([]byte(source))
}

func TestImportGrammarJSLiteralSemantics(t *testing.T) {
	stringCases := []struct {
		expr string
		want string
	}{
		{`'a\nb'`, "a\nb"},
		{`'a\tb'`, "a\tb"},
		{`'a\bb'`, "a\bb"},
		{`'a\fb'`, "a\fb"},
		{`'a\vb'`, "a\vb"},
		{`'a\rb'`, "a\rb"},
		{`'a\0b'`, "a\x00b"},
		{`'\''`, "'"},
		{`'\"'`, "\""},
		{`'\\'`, "\\"},
		{`'\x41\x42'`, "AB"},
		{`'\uD83D\uDE00'`, "\U0001F600"},
		{"'a\\\nb'", "ab"},
		{`"a\nb"`, "a\nb"},
		{"`a\\tb`", "a\tb"},
	}
	for _, tc := range stringCases {
		t.Run("string/"+tc.expr, func(t *testing.T) {
			g, err := importJSSingleRule(t, tc.expr)
			if err != nil {
				t.Fatalf("ImportGrammarJS(%s): %v", tc.expr, err)
			}
			rule := g.Rules["source_file"]
			if rule == nil || rule.Kind != RuleString || rule.Value != tc.want {
				t.Fatalf("source_file = %#v, want Str(%q)", rule, tc.want)
			}
			// Equivalent resolved JSON must import to the identical rule.
			valJSON, err := json.Marshal(tc.want)
			if err != nil {
				t.Fatalf("marshal want: %v", err)
			}
			jsonSrc := fmt.Sprintf(`{"name":"literal_semantics_test","rules":{"source_file":{"type":"STRING","value":%s}}}`, valJSON)
			jg, err := ImportGrammarJSON([]byte(jsonSrc))
			if err != nil {
				t.Fatalf("ImportGrammarJSON: %v", err)
			}
			if !reflect.DeepEqual(rule, jg.Rules["source_file"]) {
				t.Fatalf("JS rule %#v != JSON rule %#v for %s", rule, jg.Rules["source_file"], tc.expr)
			}
		})
	}

	t.Run("unicode escapes", func(t *testing.T) {
		for _, tc := range []struct{ expr, want string }{
			{"'\\u0041\\u0042'", "AB"},
			{"'\\u{41}\\u{42}'", "AB"},
		} {
			g, err := importJSSingleRule(t, tc.expr)
			if err != nil {
				t.Fatalf("ImportGrammarJS(%s): %v", tc.expr, err)
			}
			if rule := g.Rules["source_file"]; rule == nil || rule.Value != tc.want {
				t.Fatalf("%s: source_file = %#v, want Str(%q)", tc.expr, rule, tc.want)
			}
		}
	})

	t.Run("regex i flag retained", func(t *testing.T) {
		g, err := importJSSingleRule(t, `/abc/i`)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		rule := g.Rules["source_file"]
		if !reflect.DeepEqual(rule, PatFlags("abc", "i")) {
			t.Fatalf("source_file = %#v, want PatFlags(%q, \"i\")", rule, "abc")
		}
		jg, err := ImportGrammarJSON([]byte(`{"name":"literal_semantics_test","rules":{"source_file":{"type":"PATTERN","value":"abc","flags":"i"}}}`))
		if err != nil {
			t.Fatalf("ImportGrammarJSON: %v", err)
		}
		if !reflect.DeepEqual(rule, jg.Rules["source_file"]) {
			t.Fatalf("JS rule %#v != JSON rule %#v", rule, jg.Rules["source_file"])
		}
		g.TableBuilder = TableBuilderTreeSitter
		lang, err := GenerateLanguage(g)
		if err != nil {
			t.Fatalf("GenerateLanguage: %v", err)
		}
		for _, input := range []string{"ABC", "abc", "AbC"} {
			tree, err := gotreesitter.NewParser(lang).Parse([]byte(input))
			if err != nil {
				t.Fatalf("Parse(%q): %v", input, err)
			}
			root := tree.RootNode()
			if root == nil || root.HasError() {
				sexp := ""
				if root != nil {
					sexp = root.SExpr(lang)
				}
				tree.Release()
				t.Fatalf("Parse(%q) has an error node: %s", input, sexp)
			}
			tree.Release()
		}
	})

	t.Run("regex escaped slashes", func(t *testing.T) {
		g, err := importJSSingleRule(t, `/a\/b/i`)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		if rule := g.Rules["source_file"]; !reflect.DeepEqual(rule, PatFlags(`a\/b`, "i")) {
			t.Fatalf("source_file = %#v, want PatFlags(%q, \"i\")", rule, `a\/b`)
		}
		g, err = importJSSingleRule(t, `/[a\/]x/`)
		if err != nil {
			t.Fatalf("ImportGrammarJS: %v", err)
		}
		if rule := g.Rules["source_file"]; !reflect.DeepEqual(rule, Pat(`[a\/]x`)) {
			t.Fatalf("source_file = %#v, want Pat(%q)", rule, `[a\/]x`)
		}
	})

	t.Run("regex flags passed through as written", func(t *testing.T) {
		for _, tc := range []struct {
			expr    string
			pattern string
			flags   string
		}{
			{`/\p{L}+/u`, `\p{L}+`, "u"},
			{`/abc/v`, "abc", "v"},
			{`/a.b/s`, "a.b", "s"},
			{`/abc/m`, "abc", "m"},
		} {
			g, err := importJSSingleRule(t, tc.expr)
			if err != nil {
				t.Fatalf("%s: ImportGrammarJS: %v", tc.expr, err)
			}
			rule := g.Rules["source_file"]
			if !reflect.DeepEqual(rule, PatFlags(tc.pattern, tc.flags)) {
				t.Fatalf("%s: source_file = %#v, want PatFlags(%q, %q)", tc.expr, rule, tc.pattern, tc.flags)
			}
			// The JSON importer keeps flags as written; the JS importer
			// must yield the identical rule for the same pattern/flags.
			patternJSON, err := json.Marshal(tc.pattern)
			if err != nil {
				t.Fatalf("marshal pattern: %v", err)
			}
			flagsJSON, err := json.Marshal(tc.flags)
			if err != nil {
				t.Fatalf("marshal flags: %v", err)
			}
			jsonSrc := fmt.Sprintf(`{"name":"literal_semantics_test","rules":{"source_file":{"type":"PATTERN","value":%s,"flags":%s}}}`, patternJSON, flagsJSON)
			jg, err := ImportGrammarJSON([]byte(jsonSrc))
			if err != nil {
				t.Fatalf("ImportGrammarJSON: %v", err)
			}
			if !reflect.DeepEqual(rule, jg.Rules["source_file"]) {
				t.Fatalf("%s: JS rule %#v != JSON rule %#v", tc.expr, rule, jg.Rules["source_file"])
			}
		}
	})
}

// --- A7-02: the expansion work budget applies per top-level rule ---

func TestImportGrammarJSExpansionBudgetResetPerRule(t *testing.T) {
	var b strings.Builder
	b.WriteString(`
function sep1(sep, x) { return seq(x, repeat(seq(sep, x)), optional(sep)); }
function commaSep(x) { return sep1(',', x); }
module.exports = grammar({
  name: 'a702_per_rule_budget',
  rules: {
`)
	const ruleCount = 10000
	for i := 0; i < ruleCount; i++ {
		if i == 0 {
			b.WriteString("    source_file: $ => commaSep('x'),\n")
		} else {
			fmt.Fprintf(&b, "    rule_%d: $ => commaSep('x'),\n", i)
		}
	}
	b.WriteString("  },\n});\n")
	source := []byte(b.String())

	// Each rule expands commaSep -> sep1 (a handful of charged visits), so a
	// per-import budget trips partway through a large legitimate grammar
	// while a per-rule budget does not. Run with a deadline so a hang fails
	// the test instead of blocking it.
	type outcome struct {
		g   *Grammar
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		g, err := ImportGrammarJS(source)
		ch <- outcome{g, err}
	}()
	var out outcome
	select {
	case out = <-ch:
	case <-time.After(60 * time.Second):
		t.Fatal("ImportGrammarJS with 10000 helper-expanding rules timed out")
	}
	if out.err != nil {
		t.Fatalf("ImportGrammarJS: %v", out.err)
	}
	if len(out.g.Rules) != ruleCount {
		t.Fatalf("len(Rules) = %d, want %d", len(out.g.Rules), ruleCount)
	}
	want := Seq(Str("x"), Repeat(Seq(Str(","), Str("x"))), Optional(Str(",")))
	for _, name := range []string{"source_file", "rule_9999"} {
		if got := out.g.Rules[name]; !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %#v, want %#v", name, got, want)
		}
	}
}
